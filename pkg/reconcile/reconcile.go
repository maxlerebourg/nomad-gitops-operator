package reconcile

import (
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
	Context context.Context
	Path    string
	VarPath string
	Watch   bool
	Delete  bool
	Fs      func() (billy.Filesystem, error)
}

func Run(opts ReconcileOptions) error {
	ctx := opts.Context
	if ctx == nil {
		ctx = context.Background()
	}

	// Create Nomad client
	client, err := nomad.NewClient(ctx)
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

		desiredStateVariables := make(map[string]interface{})

		for _, varPath := range varFiles {
			f, err := fs.Open(varPath)
			if err != nil {
				return err
			}

			b, err := io.ReadAll(f)
			if err != nil {
				return err
			}

			var newVariable nc.Variable
			err = yaml.Unmarshal(b, &newVariable)
			if err != nil {
				return err
			}

			_, ok := desiredStateVariables[newVariable.Path]
			if ok {
				fmt.Printf("Skipping duplicate variable [%s][%s]\n", newVariable.Path, varPath)
				continue
			}

			if newVariable.Items == nil {
				newVariable.Items = make(nc.VariableItems)
			}

			// Only keys declared in the file are managed; bookkeeping and
			// preserved keys added below must not be part of this list.
			managedKeys := strings.Join(keys(newVariable.Items), ",")

			oldVariableItems, err := client.GetVariableItems(newVariable.Path)
			if errors.Is(err, nc.ErrVariablePathNotFound) {
				newVariable.Items["nomoporator"] = managedKeys
			} else if err != nil {
				return err
			} else {
				newVariable.Items["nomoporatorOldKeys"] = oldVariableItems["nomoporator"]
				// copy old items to new item if it doesn't exist in new variable
				for key := range oldVariableItems {
					if _, ok := newVariable.Items[key]; !ok {
						newVariable.Items[key] = oldVariableItems[key]
					}
				}
				newVariable.Items["nomoporator"] = managedKeys
			}

			desiredStateVariables[newVariable.Path] = newVariable

			// Update variable
			fmt.Printf("Updating vars [%s]\n", newVariable.Path)
			err = client.UpdateVariable(&newVariable)
			if err != nil {
				return err
			}
		}

		nomadJobFiles, err := util.Glob(fs, opts.Path)
		if err != nil {
			return err
		}

		desiredStateJobs := make(map[string]interface{})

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

			if _, isManaged := job.Meta["nomoporater"]; isManaged {
				// If the job is managed by Nomoporator and is part of the desired state
				if _, inDesiredState := desiredStateJobs[key]; inDesiredState {

				} else {
					if opts.Delete {
						fmt.Printf("Deleting job [%s]\n", key)
						err = client.DeleteJob(job.Name, job.Namespace)
						if err != nil {
							fmt.Println(err)
						}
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
		for _, variable := range currentStateVariables {
			if _, isManaged := variable.Items["nomoporator"]; isManaged {
				// If the variable is managed by Nomoporator and is part of the desired state
				if _, inDesiredState := desiredStateVariables[variable.Path]; inDesiredState {
					if _, hasOldManagedKeys := variable.Items["nomoporatorOldKeys"]; hasOldManagedKeys {
						newKeys := make(map[string]bool)
						for _, key := range strings.Split(variable.Items["nomoporator"], ",") {
							newKeys[key] = true
						}
						deleted := false
						for _, key := range strings.Split(variable.Items["nomoporatorOldKeys"], ",") {
							if _, existsInNew := newKeys[key]; !existsInNew {
								deleted = true
								delete(variable.Items, key)
							}
						}
						delete(variable.Items, "nomoporatorOldKeys")
						if opts.Delete {
							if deleted {
								fmt.Printf("Deleted managed variable items [%s]\n", variable.Path)
							} else {
								fmt.Printf("Removing nomoporatorOldKeys variable items [%s]\n", variable.Path)
							}
							err = client.UpdateVariable(variable)
							if err != nil {
								return err
							}
						}
					}
				} else {
					if opts.Delete {
						// remove all managed items and nomoporator key
						for _, key := range strings.Split(variable.Items["nomoporator"], ",") {
							delete(variable.Items, key)
						}
						delete(variable.Items, "nomoporator")
						delete(variable.Items, "nomoporatorOldKeys")

						if len(variable.Items) == 0 {
							// if no items exist, delete variable
							fmt.Printf("Deleting variable [%s]\n", variable.Path)
							err = client.DeleteVariable(variable.Path)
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
