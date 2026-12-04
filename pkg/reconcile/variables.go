package reconcile

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/go-git/go-billy/v5"
	"github.com/go-git/go-billy/v5/util"
	nc "github.com/hashicorp/nomad/api"
	"gopkg.in/yaml.v3"

	"nomad-gitops-operator/pkg/nomad"
)

// applyVariables parses the variable manifests and upserts them. It returns the
// desired state keyed by namespace/path.
func applyVariables(client *nomad.Client, fs billy.Filesystem, pattern, operatorID string, deleteUnmanaged bool) (map[string]struct{}, error) {
	desired := make(map[string]struct{})
	staleOldKeysKey := operatorID + "OldKeys"

	files, err := util.Glob(fs, pattern)
	if err != nil {
		return nil, err
	}

	for _, varPath := range files {
		f, err := fs.Open(varPath)
		if err != nil {
			return nil, err
		}

		b, err := io.ReadAll(f)
		if err != nil {
			return nil, err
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
				return nil, fmt.Errorf("failed to parse variables file [%s]: %w", varPath, err)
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

			if _, ok := desired[varKey]; ok {
				fmt.Printf("Skipping duplicate variable [%s][%s]\n", varKey, varPath)
				continue
			}

			if newVariable.Items == nil {
				newVariable.Items = make(nc.VariableItems)
			}

			// Only keys declared in the file are managed; bookkeeping and
			// preserved keys added below must not be part of this list. Sorted
			// so the marker is stable across cycles.
			declared := keys(newVariable.Items)
			slices.Sort(declared)
			declaredKeys := strings.Join(declared, ",")

			oldVariableItems, err := client.GetVariableItems(newVariable.Path, namespace)
			missing := errors.Is(err, nc.ErrVariablePathNotFound)
			if missing {
				newVariable.Items[operatorID] = declaredKeys
			} else if err != nil {
				return nil, err
			} else {
				previouslyManaged := make(map[string]struct{})
				for key := range strings.SplitSeq(oldVariableItems[operatorID], ",") {
					previouslyManaged[key] = struct{}{}
				}

				for key, value := range oldVariableItems {
					if key == operatorID || key == staleOldKeysKey {
						continue
					}

					// Keys managed by this operator that were removed from the
					// file are always pruned; --delete also prunes unmanaged ones.
					if _, stillDeclared := newVariable.Items[key]; !stillDeclared {
						if _, wasManaged := previouslyManaged[key]; wasManaged || deleteUnmanaged {
							continue
						}
					}

					if _, ok := newVariable.Items[key]; !ok {
						newVariable.Items[key] = value
					}
				}
				newVariable.Items[operatorID] = declaredKeys
			}

			desired[varKey] = struct{}{}

			if !missing && maps.Equal(newVariable.Items, oldVariableItems) {
				continue
			}

			fmt.Printf("Updating vars [%s]\n", varKey)
			if err := client.UpdateVariable(&newVariable); err != nil {
				return nil, err
			}
		}
	}

	return desired, nil
}

// pruneVariables removes variables (or their managed items) that are no longer
// in the desired state. Unmanaged variables are removed only with --delete.
func pruneVariables(client *nomad.Client, desired map[string]struct{}, operatorID string, deleteUnmanaged bool) error {
	staleOldKeysKey := operatorID + "OldKeys"

	current, err := client.ListVariables()
	if err != nil {
		fmt.Printf("Error %s\n", err)

		return nil
	}

	for varKey, variable := range current {
		if _, inDesiredState := desired[varKey]; inDesiredState {
			continue
		}

		if _, isManaged := variable.Items[operatorID]; !isManaged {
			if !deleteUnmanaged {
				continue
			}

			// --delete also removes variables this operator does not manage.
			fmt.Printf("Deleting unmanaged variable [%s]\n", variable.Path)
			if err := client.DeleteVariable(variable.Path, variable.Namespace); err != nil {
				fmt.Println(err)
			}
			continue
		}

		// Variables carrying the operator marker and absent from the
		// desired state are pruned.
		for key := range strings.SplitSeq(variable.Items[operatorID], ",") {
			delete(variable.Items, key)
		}
		delete(variable.Items, operatorID)
		delete(variable.Items, staleOldKeysKey)

		if len(variable.Items) == 0 {
			// if no items exist, delete variable
			fmt.Printf("Deleting variable [%s]\n", variable.Path)
			if err := client.DeleteVariable(variable.Path, variable.Namespace); err != nil {
				fmt.Println(err)
			}
		} else {
			// if items existing, keep unmanaged variables
			fmt.Printf("Deleting managed variable items [%s]\n", variable.Path)
			if err := client.UpdateVariable(variable); err != nil {
				return err
			}
		}
	}

	return nil
}

func keys[K comparable, V any](m map[K]V) []K {
	keys := make([]K, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}
