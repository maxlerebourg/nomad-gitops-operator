package reconcile

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/go-git/go-billy/v5"
	"github.com/go-git/go-billy/v5/util"
	nc "github.com/hashicorp/nomad/api"
	"gopkg.in/yaml.v3"

	"nomad-gitops-operator/pkg/nomad"
)

type volumeSpec struct {
	ID                   string              `yaml:"id"`
	Name                 string              `yaml:"name,omitempty"`
	ExternalID           string              `yaml:"external_id,omitempty"`
	Namespace            string              `yaml:"namespace,omitempty"`
	PluginID             string              `yaml:"plugin_id"`
	RequestedCapacityMin int64               `yaml:"capacity_min,omitempty"`
	RequestedCapacityMax int64               `yaml:"capacity_max,omitempty"`
	Capabilities         []volumeCapability  `yaml:"capabilities"`
	MountOptions         *volumeMountOptions `yaml:"mount_options,omitempty"`
	Parameters           map[string]string   `yaml:"parameters,omitempty"`
	Context              map[string]string   `yaml:"context,omitempty"`
}

type volumeCapability struct {
	AccessMode     string `yaml:"access_mode"`
	AttachmentMode string `yaml:"attachment_mode"`
}

type volumeMountOptions struct {
	FSType     string   `yaml:"fs_type,omitempty"`
	MountFlags []string `yaml:"mount_flags,omitempty"`
}

func (s *volumeSpec) empty() bool {
	return s.ID == "" && s.Name == "" && s.ExternalID == "" && s.Namespace == "" &&
		s.PluginID == "" && s.RequestedCapacityMin == 0 && s.RequestedCapacityMax == 0 &&
		len(s.Capabilities) == 0 && s.MountOptions == nil &&
		len(s.Parameters) == 0 && len(s.Context) == 0
}

func (s *volumeSpec) toNomadVolume() *nc.CSIVolume {
	namespace := s.Namespace
	if namespace == "" {
		namespace = "default"
	}

	vol := &nc.CSIVolume{
		ID:                   s.ID,
		Name:                 s.Name,
		ExternalID:           s.ExternalID,
		Namespace:            namespace,
		PluginID:             s.PluginID,
		RequestedCapacityMin: s.RequestedCapacityMin,
		RequestedCapacityMax: s.RequestedCapacityMax,
		Parameters:           s.Parameters,
		Context:              s.Context,
	}

	for _, c := range s.Capabilities {
		vol.RequestedCapabilities = append(vol.RequestedCapabilities, &nc.CSIVolumeCapability{
			AccessMode:     nc.CSIVolumeAccessMode(c.AccessMode),
			AttachmentMode: nc.CSIVolumeAttachmentMode(c.AttachmentMode),
		})
	}

	if s.MountOptions != nil {
		vol.MountOptions = &nc.CSIMountOptions{
			FSType:     s.MountOptions.FSType,
			MountFlags: s.MountOptions.MountFlags,
		}
	}

	return vol
}

// loadVolumes parses the CSI volume manifests and enforces the ownership
// prefix. It returns the desired volumes and the number of matched files.
func loadVolumes(fs billy.Filesystem, pattern, prefix string) (map[string]*nc.CSIVolume, int, error) {
	prefix = strings.Trim(prefix, "'\"")
	desired := make(map[string]*nc.CSIVolume)
	if pattern == "" {
		return desired, 0, nil
	}

	files, err := util.Glob(fs, pattern)
	if err != nil {
		return nil, 0, err
	}

	for _, path := range files {
		f, err := fs.Open(path)
		if err != nil {
			return nil, 0, err
		}

		b, err := io.ReadAll(f)
		if err != nil {
			return nil, 0, err
		}
		_ = f.Close()

		decoder := yaml.NewDecoder(bytes.NewReader(b))
		decoder.KnownFields(true)
		for {
			var spec volumeSpec
			err := decoder.Decode(&spec)
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return nil, 0, fmt.Errorf("failed to parse volumes file [%s]: %w", path, err)
			}

			if spec.ID == "" {
				if !spec.empty() {
					return nil, 0, fmt.Errorf("volume without id in file [%s]", path)
				}
				continue
			}

			if prefix != "" && !strings.HasPrefix(spec.ID, prefix) {
				return nil, 0, fmt.Errorf("volume [%s] does not match the ownership prefix [%s]", spec.ID, prefix)
			}

			vol := spec.toNomadVolume()
			key := nomad.CSIVolumeKey(vol.Namespace, vol.ID)
			if _, ok := desired[key]; ok {
				fmt.Printf("Skipping duplicate volume [%s][%s]\n", key, path)
				continue
			}

			desired[key] = vol
		}
	}

	return desired, len(files), nil
}

// applyVolumes creates missing volumes, falling back to registration when the
// plugin cannot provision them, and registers changed volumes.
func applyVolumes(client *nomad.Client, desired map[string]*nc.CSIVolume) error {
	for key, vol := range desired {
		current, err := client.GetCSIVolume(vol.ID, vol.Namespace)
		if err != nil {
			return fmt.Errorf("failed to read volume [%s]: %w", key, err)
		}

		if current == nil {
			fmt.Printf("Creating volume [%s]\n", key)
			if err := client.CreateCSIVolume(vol); err == nil {
				continue
			} else {
				fmt.Printf("Warning: failed to create volume [%s]: %v; trying to register it\n", key, err)
			}
		} else {
			if client.CSIVolumeMatches(current, vol) {
				continue
			}
			fmt.Printf("Applying volume [%s] %v\n", key, client.CSIVolumeDifferences(current, vol))
		}

		if err := client.RegisterCSIVolume(vol); err != nil {
			return fmt.Errorf("failed to register volume [%s]: %w", key, err)
		}
	}

	return nil
}

// pruneVolumes deregisters volumes owned by this operator that are no longer
// desired. It never deletes the volume from the storage provider.
func pruneVolumes(client *nomad.Client, desired map[string]*nc.CSIVolume, prefix string) {
	prefix = strings.Trim(prefix, "'\"")
	current, err := client.ListCSIVolumes()
	if err != nil {
		fmt.Printf("Warning: failed to list volumes: %v\n", err)
		return
	}

	for key, vol := range current {
		if prefix != "" && !strings.HasPrefix(vol.ID, prefix) {
			continue
		}
		if _, ok := desired[key]; ok {
			continue
		}

		fmt.Printf("Deregistering volume [%s]\n", key)
		if err := client.DeregisterCSIVolume(vol.ID, vol.Namespace); err != nil {
			fmt.Printf("Warning: failed to deregister volume [%s]: %v (will retry next reconcile)\n", key, err)
		}
	}
}
