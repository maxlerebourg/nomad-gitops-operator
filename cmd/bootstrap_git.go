package cmd

import (
	"context"
	"net/url"
	"time"

	"github.com/go-git/go-billy/v5"
	"github.com/spf13/cobra"

	"nomad-gitops-operator/pkg/reconcile"
	"nomad-gitops-operator/pkg/repository"
)

type gitFlags struct {
	url                string
	branch             string
	path               string
	var_path           string
	namespace_path     string
	volume_path        string
	volume_prefix      string
	deregister_volumes bool
	username           string
	password           string
	sshkey             string
	sshinsecure        bool
	watch              bool
	delete             bool
}

var gitArgs gitFlags

func init() {
	bootstrapCmd.AddCommand(bootstrapGitCmd)
	bootstrapGitCmd.Flags().StringVar(&gitArgs.url, "url", "", "git repository URL")
	bootstrapGitCmd.Flags().StringVar(&gitArgs.branch, "branch", "main", "git branch")
	bootstrapGitCmd.Flags().StringVar(&gitArgs.path, "path", "**/*.hcl", "glob pattern relative to the repository root")
	bootstrapGitCmd.Flags().StringVar(&gitArgs.var_path, "var-path", "**/*.variable.yml", "var glob pattern relative to the repository root")
	bootstrapGitCmd.Flags().StringVar(&gitArgs.namespace_path, "namespace-path", "", "namespace glob pattern relative to the repository root (empty disables namespace management)")
	bootstrapGitCmd.Flags().StringVar(&gitArgs.volume_path, "volume-path", "", "CSI volume glob pattern relative to the repository root (empty disables volume management)")
	bootstrapGitCmd.Flags().StringVar(&gitArgs.volume_prefix, "volume-prefix", "", "ownership prefix for managed CSI volumes (default: <operator-id>-; empty disables the check)")
	bootstrapGitCmd.Flags().BoolVar(&gitArgs.deregister_volumes, "deregister-volumes", false, "deregister managed CSI volumes absent from the desired state (never deletes storage)")
	bootstrapGitCmd.Flags().StringVar(&gitArgs.username, "username", "git", "SSH username")
	bootstrapGitCmd.Flags().StringVar(&gitArgs.password, "password", "", "SSH private key password")
	bootstrapGitCmd.Flags().StringVar(&gitArgs.sshkey, "ssh-key", "", "SSH private key")
	bootstrapGitCmd.Flags().BoolVar(&gitArgs.sshinsecure, "ssh-insecure-ignore-host-key", false, "Ignore insecure SSH host key")
	bootstrapGitCmd.Flags().BoolVar(&gitArgs.watch, "watch", true, "Enable watch mode")
	bootstrapGitCmd.Flags().BoolVar(&gitArgs.delete, "delete", false, "Enable deletion of unmanaged variables and items")
}

var bootstrapGitCmd = &cobra.Command{
	Use:   "git [git repo]",
	Short: "Bootstrap Nomad using a git repository",
	Long:  ``,
	// Args:  cobra.MinimumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		repositoryURL, err := url.Parse(gitArgs.url)
		if err != nil {
			return err
		}

		volumePrefix := operatorID + "-"
		if cmd.Flags().Changed("volume-prefix") {
			volumePrefix = gitArgs.volume_prefix
		}

		repo := repository.New(repositoryURL, gitArgs.branch, gitArgs.username, gitArgs.sshkey, gitArgs.password, gitArgs.sshinsecure)

		return reconcile.Run(reconcile.ReconcileOptions{
			Context:           cmd.Context(),
			OperatorID:        operatorID,
			Path:              gitArgs.path,
			VarPath:           gitArgs.var_path,
			NamespacePath:     gitArgs.namespace_path,
			VolumePath:        gitArgs.volume_path,
			VolumePrefix:      volumePrefix,
			DeregisterVolumes: gitArgs.deregister_volumes,
			Watch:             gitArgs.watch,
			Delete:            gitArgs.delete,
			Fs: func() (billy.Filesystem, error) {
				ctx, cancel := context.WithTimeout(cmd.Context(), 5*time.Minute)
				defer cancel()

				return repo.Sync(ctx)
			}})
	},
}
