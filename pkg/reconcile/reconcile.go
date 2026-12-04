package reconcile

import (
	"context"
	"fmt"
	"time"

	nc "github.com/hashicorp/nomad/api"

	"nomad-gitops-operator/pkg/nomad"

	"github.com/go-git/go-billy/v5"
)

type ReconcileOptions struct {
	Context           context.Context
	OperatorID        string
	Path              string
	VarPath           string
	NamespacePath     string
	VolumePath        string
	VolumePrefix      string
	DeregisterVolumes bool
	Watch             bool
	Delete            bool
	Fs                func() (billy.Filesystem, error)
}

func Run(opts ReconcileOptions) error {
	ctx := opts.Context
	if ctx == nil {
		ctx = context.Background()
	}

	operatorID := opts.OperatorID
	if operatorID == "" {
		operatorID = nomad.DefaultOperatorID
	}
	// An empty prefix disables the ownership check; the CLI computes the
	// <operator-id>- default before calling Run.
	volumePrefix := opts.VolumePrefix

	// Create Nomad client
	client, err := nomad.NewClient(ctx, operatorID)
	if err != nil {
		fmt.Printf("Error %s\n", err)
	}

	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()

	// Reconcile
	for {
		fs, err := opts.Fs()

		if err != nil {
			return err
		}

		var desiredStateNamespaces map[string]*nc.Namespace
		var currentStateNamespaces map[string]*nc.Namespace
		namespaceFilesMatched := 0

		if opts.NamespacePath != "" {
			desiredStateNamespaces, namespaceFilesMatched, err = loadNamespaces(fs, opts.NamespacePath)
			if err != nil {
				return err
			}

			currentStateNamespaces, err = client.ListNamespaces()
			if err != nil {
				fmt.Printf("Warning: failed to list namespaces: %v\n", err)
			}

			if err := applyNamespaces(client, desiredStateNamespaces, currentStateNamespaces); err != nil {
				return err
			}
		}

		var desiredStateVolumes map[string]*nc.CSIVolume

		if opts.VolumePath != "" {
			desiredStateVolumes, _, err = loadVolumes(fs, opts.VolumePath, volumePrefix)
			if err != nil {
				return err
			}

			if err := applyVolumes(client, desiredStateVolumes); err != nil {
				return err
			}
		}

		desiredStateVariables, err := applyVariables(client, fs, opts.VarPath, operatorID, opts.Delete)
		if err != nil {
			return err
		}

		desiredStateJobs, err := applyJobs(client, fs, opts.Path)
		if err != nil {
			return err
		}

		pruneJobs(client, desiredStateJobs)

		if err := pruneVariables(client, desiredStateVariables, operatorID, opts.Delete); err != nil {
			return err
		}

		if opts.VolumePath != "" && opts.DeregisterVolumes {
			pruneVolumes(client, desiredStateVolumes, volumePrefix)
		}

		if opts.NamespacePath != "" {
			pruneNamespaces(client, desiredStateNamespaces, currentStateNamespaces, namespaceFilesMatched)
		}

		if !opts.Watch {
			return nil
		}

		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}
