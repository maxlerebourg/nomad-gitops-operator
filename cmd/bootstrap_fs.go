package cmd

import (
	"github.com/go-git/go-billy/v5"
	"github.com/go-git/go-billy/v5/osfs"
	"github.com/spf13/cobra"

	"nomad-gitops-operator/pkg/reconcile"
)

type fsFlags struct {
	base_dir           string
	path               string
	var_path           string
	namespace_path     string
	volume_path        string
	volume_prefix      string
	deregister_volumes bool
	watch              bool
	delete             bool
}

var fsArgs fsFlags

func init() {
	bootstrapCmd.AddCommand(bootstrapFsCmd)
	bootstrapFsCmd.Flags().StringVar(&fsArgs.base_dir, "base-dir", "./", "Path to the base directory")
	bootstrapFsCmd.Flags().StringVar(&fsArgs.path, "path", "**/*.hcl", "glob pattern relative to the base-dir")
	bootstrapFsCmd.Flags().StringVar(&fsArgs.var_path, "var-path", "**/*.vars.yml", "var glob pattern relative to the base-dir")
	bootstrapFsCmd.Flags().StringVar(&fsArgs.namespace_path, "namespace-path", "", "namespace glob pattern relative to the base-dir (empty disables namespace management)")
	bootstrapFsCmd.Flags().StringVar(&fsArgs.volume_path, "volume-path", "", "CSI volume glob pattern relative to the base-dir (empty disables volume management)")
	bootstrapFsCmd.Flags().StringVar(&fsArgs.volume_prefix, "volume-prefix", "", "ownership prefix for managed CSI volumes (default: <operator-id>-; empty disables the check)")
	bootstrapFsCmd.Flags().BoolVar(&fsArgs.deregister_volumes, "deregister-volumes", false, "deregister managed CSI volumes absent from the desired state (never deletes storage)")
	bootstrapFsCmd.Flags().BoolVar(&fsArgs.watch, "watch", true, "Enable watch mode")
	bootstrapFsCmd.Flags().BoolVar(&fsArgs.delete, "delete", false, "Enable deletion of unmanaged variables and items")
}

var bootstrapFsCmd = &cobra.Command{
	Use:   "fs [path]",
	Short: "Bootstrap Nomad using a local path",
	Long:  ``,
	RunE: func(cmd *cobra.Command, args []string) error {
		volumePrefix := operatorID + "-"
		if cmd.Flags().Changed("volume-prefix") {
			volumePrefix = fsArgs.volume_prefix
		}

		return reconcile.Run(reconcile.ReconcileOptions{
			Context:           cmd.Context(),
			OperatorID:        operatorID,
			Path:              fsArgs.path,
			VarPath:           fsArgs.var_path,
			NamespacePath:     fsArgs.namespace_path,
			VolumePath:        fsArgs.volume_path,
			VolumePrefix:      volumePrefix,
			DeregisterVolumes: fsArgs.deregister_volumes,
			Watch:             fsArgs.watch,
			Delete:            fsArgs.delete,
			Fs: func() (billy.Filesystem, error) {
				fs := osfs.New(fsArgs.base_dir)
				return fs, nil
			}})
	},
}
