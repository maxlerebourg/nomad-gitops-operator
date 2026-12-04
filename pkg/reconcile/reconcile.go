package reconcile

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	nc "github.com/hashicorp/nomad/api"

	"nomad-gitops-operator/pkg/nomad"

	"github.com/go-git/go-billy/v5"
	"github.com/go-git/go-billy/v5/util"

	"gopkg.in/yaml.v3"
)

type ReconcileOptions struct {
	Context    context.Context
	OperatorID string
	Path       string
	VarPath    string
	Watch      bool
	Delete     bool
	Fs         func() (billy.Filesystem, error)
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
	oldKeysKey := operatorID + "OldKeys"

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

		varFiles, err := util.Glob(fs, opts.VarPath)
		if err != nil {
			return err
		}

		desiredStateVariables := make(map[string]any)

		for _, varPath := range varFiles {
			f, err := fs.Open(varPath)
			if err != nil {
				return err
			}

			b, err := io.ReadAll(f)
			if err != nil {
				return err
			}
			_ = f.Close()

			decoder := yaml.NewDecoder(bytes.NewReader(b))
			for {
				var newVariable nc.Variable
				err := decoder.Decode(&newVariable)
				if errors.Is(err, io.EOF) {
					break
				}
				if err != nil {
					return fmt.Errorf("failed to parse variables file [%s]: %w", varPath, err)
				}
				if newVariable.Path == "" {
					if newVariable.Namespace != "" || len(newVariable.Items) > 0 {
						fmt.Printf("Skipping variable without path [%s]\n", varPath)
					}
					continue
				}

				namespace := newVariable.Namespace
				if namespace == "" {
					namespace = "default"
				}
				newVariable.Namespace = namespace
				varKey := nomad.VariableKey(namespace, newVariable.Path)

				_, ok := desiredStateVariables[varKey]
				if ok {
					fmt.Printf("Skipping duplicate variable [%s][%s]\n", varKey, varPath)
					continue
				}

				if newVariable.Items == nil {
					newVariable.Items = make(nc.VariableItems)
				}

				// Only keys declared in the file are managed; bookkeeping and
				// preserved keys added below must not be part of this list.
				declaredKeys := strings.Join(keys(newVariable.Items), ",")

				oldVariableItems, err := client.GetVariableItems(newVariable.Path, namespace)
				if errors.Is(err, nc.ErrVariablePathNotFound) {
					newVariable.Items[operatorID] = declaredKeys
				} else if err != nil {
					return err
				} else {
					newVariable.Items[oldKeysKey] = oldVariableItems[operatorID]
					// copy old items to new item if it doesn't exist in new variable
					for key := range oldVariableItems {
						if _, ok := newVariable.Items[key]; !ok {
							newVariable.Items[key] = oldVariableItems[key]
						}
					}
					newVariable.Items[operatorID] = declaredKeys
				}

				desiredStateVariables[varKey] = newVariable

				// Update variable
				fmt.Printf("Updating vars [%s]\n", varKey)
				err = client.UpdateVariable(&newVariable)
				if err != nil {
					return err
				}
			}
		}

		nomadJobFiles, err := util.Glob(fs, opts.Path)
		if err != nil {
			return err
		}

		desiredStateJobs := make(map[string]any)

		// Parse and apply all jobs from within the git repo
		for _, filePath := range nomadJobFiles {
			f, err := fs.Open(filePath)
			if err != nil {
				return err
			}

			b, err := io.ReadAll(f)
			if err != nil {
				return err
			}

			// Parse job
			hcl := string(b)
			job, err := client.ParseJob(hcl)
			if err != nil {
				// If a parse error occurs we skip the job an continue with the next job
				fmt.Printf("Failed to parse file [%s]: %s\n", filePath, err)
				continue
			}

			namespace := "default"
			if job.Namespace != nil && *job.Namespace != "" {
				namespace = *job.Namespace
			}
			key := nomad.JobKey(namespace, *job.Name)

			_, ok := desiredStateJobs[key]
			if ok {
				fmt.Printf("Skipping duplicate job [%s][%s]\n", key, filePath)
				continue
			}

			desiredStateJobs[key] = job

			// Apply job
			fmt.Printf("Applying job [%s][%s]\n", key, filePath)
			_, err = client.ApplyJob(job, hcl)
			if err != nil {
				return err
			}
		}

		// List all jobs managed by Nomoporator
		currentStateJobs, err := client.ListJobs()
		if err != nil {
			fmt.Printf("Error %s\n", err)
		}

		// Check if job has the required metadata
		// Check if job is one of the parsed jobs
		for _, job := range currentStateJobs {
			key := nomad.JobKey(job.Namespace, job.Name)

			// Jobs carrying the managed key are owned by this operator: they are
			// pruned when absent from the desired state, without requiring --delete.
			if client.IsManaged(job.Meta) {
				if _, inDesiredState := desiredStateJobs[key]; !inDesiredState {
					fmt.Printf("Deleting job [%s]\n", key)
					err = client.DeleteJob(job.Name, job.Namespace)
					if err != nil {
						fmt.Println(err)
					}
				}
			}
		}

		// List all variables managed by Nomoporator
		currentStateVariables, err := client.ListVariables()
		if err != nil {
			fmt.Printf("Error %s\n", err)
		}

		// Check if variable has the required metadata
		// Check if variable is one of the parsed jobs
		for varKey, variable := range currentStateVariables {
			if _, isManaged := variable.Items[operatorID]; isManaged {
				// If the variable is managed by Nomoporator and is part of the desired state
				if _, inDesiredState := desiredStateVariables[varKey]; inDesiredState {
					if _, hasOldOperatorIDs := variable.Items[oldKeysKey]; hasOldOperatorIDs {
						newKeys := make(map[string]bool)
						for key := range strings.SplitSeq(variable.Items[operatorID], ",") {
							newKeys[key] = true
						}
						deleted := false
						for key := range strings.SplitSeq(variable.Items[oldKeysKey], ",") {
							if _, existsInNew := newKeys[key]; !existsInNew {
								deleted = true
								delete(variable.Items, key)
							}
						}
						delete(variable.Items, oldKeysKey)
						if opts.Delete {
							if deleted {
								fmt.Printf("Deleted managed variable items [%s]\n", variable.Path)
							} else {
								fmt.Printf("Removing %s variable items [%s]\n", oldKeysKey, variable.Path)
							}
							err = client.UpdateVariable(variable)
							if err != nil {
								return err
							}
						}
					}
				} else {
					// Variables carrying the operator marker and absent from
					// the desired state are pruned without requiring --delete.
					for key := range strings.SplitSeq(variable.Items[operatorID], ",") {
						delete(variable.Items, key)
					}
					delete(variable.Items, operatorID)
					delete(variable.Items, oldKeysKey)

					if len(variable.Items) == 0 {
						// if no items exist, delete variable
						fmt.Printf("Deleting variable [%s]\n", variable.Path)
						err = client.DeleteVariable(variable.Path, variable.Namespace)
						if err != nil {
							fmt.Println(err)
						}
					} else {
						// if items existing, keep unmanaged variables
						fmt.Printf("Deleting managed variable items [%s]\n", variable.Path)
						err = client.UpdateVariable(variable)
						if err != nil {
							return err
						}
					}
				}
			}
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

func keys[K comparable, V any](m map[K]V) []K {
	keys := make([]K, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}
