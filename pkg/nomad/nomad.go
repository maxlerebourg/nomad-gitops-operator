package nomad

import (
	"context"
	"fmt"
	"time"

	nc "github.com/hashicorp/nomad/api"
)

const (
	requestTimeout = 60 * time.Second

	DefaultOperatorID = "nomoporator"
	managedMetaName   = "nomoperator"
)

type Client struct {
	nc         *nc.Client
	ctx        context.Context
	operatorID string
}

func NewClient(ctx context.Context, operatorID string) (*Client, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if operatorID == "" {
		operatorID = DefaultOperatorID
	}

	config := nc.DefaultConfig()
	ncClient, err := nc.NewClient(config)
	if err != nil {
		return nil, err
	}

	return &Client{nc: ncClient, ctx: ctx, operatorID: operatorID}, nil
}

// IsManaged reports whether a job belongs to this operator.
func (client *Client) IsManaged(meta map[string]string) bool {
	value, ok := meta[managedMetaName]
	return ok && value == client.operatorID
}

func (client *Client) queryOptions() (*nc.QueryOptions, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(client.ctx, requestTimeout)
	return (&nc.QueryOptions{}).WithContext(ctx), cancel
}

func (client *Client) writeOptions() (*nc.WriteOptions, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(client.ctx, requestTimeout)
	return (&nc.WriteOptions{}).WithContext(ctx), cancel
}

func JobKey(namespace, name string) string {
	if namespace == "" {
		namespace = "default"
	}
	return namespace + "/" + name
}

func VariableKey(namespace, path string) string {
	if namespace == "" {
		namespace = "default"
	}
	return namespace + "/" + path
}

func (client *Client) ListJobs() (map[string]*nc.JobListStub, error) {
	opts, cancel := client.queryOptions()
	defer cancel()
	opts.Namespace = "*"

	joblist, _, err := client.nc.Jobs().ListOptions(&nc.JobListOptions{
		Fields: &nc.JobListFields{Meta: true},
	}, opts)
	if err != nil {
		return nil, err
	}

	jobs := make(map[string]*nc.JobListStub)

	for _, job := range joblist {
		jobs[JobKey(job.Namespace, job.Name)] = job
	}

	return jobs, nil
}

func (client *Client) ParseJob(job string) (*nc.Job, error) {
	parsedJob, err := client.nc.Jobs().ParseHCL(job, false)
	if err != nil {
		return nil, err
	}

	return parsedJob, nil
}

func (client *Client) ApplyJob(job *nc.Job, hcl string) (string, error) {
	// Adding metadata to identify the jobs managed by the Nomoporator
	job.SetMeta(managedMetaName, client.operatorID)

	// fmt.Printf("JobName: %s \n", job.GetName())

	opts, cancel := client.writeOptions()
	defer cancel()
	if job.Namespace != nil && *job.Namespace != "" {
		opts.Namespace = *job.Namespace
	}

	_, _, err := client.nc.Jobs().Plan(job, false, opts)
	if err != nil {
		return "", fmt.Errorf("error while running nomad plan: %s", err)
	}

	res, _, err := client.nc.Jobs().RegisterOpts(job, &nc.RegisterOptions{
		Submission: &nc.JobSubmission{
			Source: hcl,
			Format: "hcl2",
		},
	}, opts)

	if err != nil {
		return "", fmt.Errorf("error while registering nomad job: %s", err)
	}

	return res.EvalID, nil
}

func (client *Client) DeleteJob(name, namespace string) error {
	opts, cancel := client.writeOptions()
	defer cancel()
	if namespace != "" {
		opts.Namespace = namespace
	}

	_, _, err := client.nc.Jobs().Deregister(name, true, opts)
	if err != nil {
		return err
	}

	return nil
}

func (client *Client) GetVariableItems(path, namespace string) (nc.VariableItems, error) {
	opts, cancel := client.queryOptions()
	defer cancel()
	if namespace != "" {
		opts.Namespace = namespace
	}

	variableItems, _, err := client.nc.Variables().GetVariableItems(path, opts)
	if err != nil {
		return nil, err
	}

	return variableItems, nil
}

func (client *Client) UpdateVariable(v *nc.Variable) error {
	opts, cancel := client.writeOptions()
	defer cancel()
	if v.Namespace != "" {
		opts.Namespace = v.Namespace
	}

	_, _, err := client.nc.Variables().Update(v, opts)
	if err != nil {
		return err
	}

	return nil
}

func (client *Client) DeleteVariable(path, namespace string) error {
	opts, cancel := client.writeOptions()
	defer cancel()
	if namespace != "" {
		opts.Namespace = namespace
	}

	_, err := client.nc.Variables().Delete(path, opts)
	if err != nil {
		return err
	}

	return nil
}

func (client *Client) ListVariables() (map[string]*nc.Variable, error) {
	opts, cancel := client.queryOptions()
	defer cancel()
	opts.Namespace = "*"

	variablelist, _, err := client.nc.Variables().List(opts)
	if err != nil {
		return nil, err
	}

	variables := make(map[string]*nc.Variable)

	for _, meta := range variablelist {
		namespace := meta.Namespace
		if namespace == "" {
			namespace = "default"
		}

		readOpts, readCancel := client.queryOptions()
		readOpts.Namespace = namespace
		v, _, err := client.nc.Variables().Read(meta.Path, readOpts)
		readCancel()
		if err != nil {
			return nil, err
		}
		if v.Namespace == "" {
			v.Namespace = namespace
		}
		variables[VariableKey(v.Namespace, v.Path)] = v
	}

	return variables, nil
}
