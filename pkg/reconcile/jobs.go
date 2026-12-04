package reconcile

import (
	"fmt"
	"io"

	"github.com/go-git/go-billy/v5"
	"github.com/go-git/go-billy/v5/util"

	"nomad-gitops-operator/pkg/nomad"
)

// applyJobs parses and applies the job files. It returns the desired state
// keyed by namespace/name.
func applyJobs(client *nomad.Client, fs billy.Filesystem, pattern string) (map[string]struct{}, error) {
	desired := make(map[string]struct{})

	files, err := util.Glob(fs, pattern)
	if err != nil {
		return nil, err
	}

	for _, filePath := range files {
		f, err := fs.Open(filePath)
		if err != nil {
			return nil, err
		}

		b, err := io.ReadAll(f)
		if err != nil {
			return nil, err
		}
		_ = f.Close()

		hcl := string(b)
		job, err := client.ParseJob(hcl)
		if err != nil {
			// If a parse error occurs we skip the job and continue with the next job
			fmt.Printf("Failed to parse file [%s]: %s\n", filePath, err)
			continue
		}

		namespace := "default"
		if job.Namespace != nil && *job.Namespace != "" {
			namespace = *job.Namespace
		}
		key := nomad.JobKey(namespace, *job.Name)

		if _, ok := desired[key]; ok {
			fmt.Printf("Skipping duplicate job [%s][%s]\n", key, filePath)
			continue
		}

		desired[key] = struct{}{}

		fmt.Printf("Applying job [%s][%s]\n", key, filePath)
		if _, err := client.ApplyJob(job, hcl); err != nil {
			return nil, err
		}
	}

	return desired, nil
}

// pruneJobs deletes jobs owned by this operator that are absent from the
// desired state.
func pruneJobs(client *nomad.Client, desired map[string]struct{}) {
	current, err := client.ListJobs()
	if err != nil {
		fmt.Printf("Error %s\n", err)
		return
	}

	for _, job := range current {
		key := nomad.JobKey(job.Namespace, job.Name)

		if !client.IsManaged(job.Meta) {
			continue
		}
		if _, ok := desired[key]; ok {
			continue
		}

		fmt.Printf("Deleting job [%s]\n", key)
		if err := client.DeleteJob(job.Name, job.Namespace); err != nil {
			fmt.Println(err)
		}
	}
}
