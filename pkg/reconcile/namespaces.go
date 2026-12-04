package reconcile

import (
	"bytes"
	"errors"
	"fmt"
	"io"

	"github.com/go-git/go-billy/v5"
	"github.com/go-git/go-billy/v5/util"
	nc "github.com/hashicorp/nomad/api"
	"gopkg.in/yaml.v3"

	"nomad-gitops-operator/pkg/nomad"
)

type namespaceSpec struct {
	Name                  string                     `yaml:"name"`
	Description           string                     `yaml:"description,omitempty"`
	Quota                 string                     `yaml:"quota,omitempty"`
	Meta                  map[string]string          `yaml:"meta,omitempty"`
	Capabilities          *namespaceCapabilitiesSpec `yaml:"capabilities,omitempty"`
	NodePoolConfiguration *namespacePoolSpec         `yaml:"node_pool_config,omitempty"`
	VaultConfiguration    *namespacePoolSpec         `yaml:"vault,omitempty"`
	ConsulConfiguration   *namespacePoolSpec         `yaml:"consul,omitempty"`
}

type namespaceCapabilitiesSpec struct {
	EnabledTaskDrivers   []string `yaml:"enabled_task_drivers,omitempty"`
	DisabledTaskDrivers  []string `yaml:"disabled_task_drivers,omitempty"`
	EnabledNetworkModes  []string `yaml:"enabled_network_modes,omitempty"`
	DisabledNetworkModes []string `yaml:"disabled_network_modes,omitempty"`
}

type namespacePoolSpec struct {
	Default string   `yaml:"default,omitempty"`
	Allowed []string `yaml:"allowed,omitempty"`
	Denied  []string `yaml:"denied,omitempty"`
}

func (s *namespaceSpec) empty() bool {
	return s.Name == "" && s.Description == "" && s.Quota == "" &&
		len(s.Meta) == 0 && s.Capabilities == nil &&
		s.NodePoolConfiguration == nil && s.VaultConfiguration == nil &&
		s.ConsulConfiguration == nil
}

func (s *namespaceSpec) toNomadNamespace() *nc.Namespace {
	ns := &nc.Namespace{
		Name:        s.Name,
		Description: s.Description,
		Quota:       s.Quota,
		Meta:        s.Meta,
	}

	if s.Capabilities != nil {
		ns.Capabilities = &nc.NamespaceCapabilities{
			EnabledTaskDrivers:   s.Capabilities.EnabledTaskDrivers,
			DisabledTaskDrivers:  s.Capabilities.DisabledTaskDrivers,
			EnabledNetworkModes:  s.Capabilities.EnabledNetworkModes,
			DisabledNetworkModes: s.Capabilities.DisabledNetworkModes,
		}
	}

	if s.NodePoolConfiguration != nil {
		ns.NodePoolConfiguration = &nc.NamespaceNodePoolConfiguration{
			Default: s.NodePoolConfiguration.Default,
			Allowed: s.NodePoolConfiguration.Allowed,
			Denied:  s.NodePoolConfiguration.Denied,
		}
	}

	if s.VaultConfiguration != nil {
		ns.VaultConfiguration = &nc.NamespaceVaultConfiguration{
			Default: s.VaultConfiguration.Default,
			Allowed: s.VaultConfiguration.Allowed,
			Denied:  s.VaultConfiguration.Denied,
		}
	}

	if s.ConsulConfiguration != nil {
		ns.ConsulConfiguration = &nc.NamespaceConsulConfiguration{
			Default: s.ConsulConfiguration.Default,
			Allowed: s.ConsulConfiguration.Allowed,
			Denied:  s.ConsulConfiguration.Denied,
		}
	}

	return ns
}

// loadNamespaces parses the namespace manifests. It returns the desired
// namespaces and the number of matched files so that pruning can be skipped
// when a glob matches nothing.
func loadNamespaces(fs billy.Filesystem, pattern string) (map[string]*nc.Namespace, int, error) {
	desired := make(map[string]*nc.Namespace)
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
			var spec namespaceSpec
			err := decoder.Decode(&spec)
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return nil, 0, fmt.Errorf("failed to parse namespaces file [%s]: %w", path, err)
			}

			if spec.Name == "" {
				if !spec.empty() {
					fmt.Printf("Skipping namespace without name [%s]\n", path)
				}
				continue
			}

			if _, ok := desired[spec.Name]; ok {
				fmt.Printf("Skipping duplicate namespace [%s][%s]\n", spec.Name, path)
				continue
			}

			desired[spec.Name] = spec.toNomadNamespace()
		}
	}

	return desired, len(files), nil
}

// applyNamespaces registers only the namespaces whose spec or ownership marker
// differs from the current state.
func applyNamespaces(client *nomad.Client, desired, current map[string]*nc.Namespace) error {
	for name, ns := range desired {
		if cur, ok := current[name]; ok && client.NamespaceMatches(cur, ns) {
			continue
		}

		fmt.Printf("Applying namespace [%s]\n", name)
		if err := client.ApplyNamespace(ns); err != nil {
			return fmt.Errorf("failed to apply namespace [%s]: %w", name, err)
		}
	}

	return nil
}

// pruneNamespaces removes namespaces owned by this operator that are absent
// from the desired state. Failures are warnings and are retried next cycle.
func pruneNamespaces(client *nomad.Client, desired, current map[string]*nc.Namespace, filesMatched int) {
	if filesMatched == 0 {
		fmt.Println("Warning: no namespace files matched; skipping namespace pruning")
		return
	}
	if current == nil {
		fmt.Println("Warning: namespace list unavailable; skipping namespace pruning")
		return
	}

	for name, ns := range current {
		if name == nc.DefaultNamespace || !client.IsManaged(ns.Meta) {
			continue
		}
		if _, ok := desired[name]; ok {
			continue
		}

		fmt.Printf("Deleting namespace [%s]\n", name)
		if err := client.DeleteNamespace(name); err != nil {
			fmt.Printf("Warning: failed to delete namespace [%s]: %v (will retry next reconcile)\n", name, err)
		}
	}
}
