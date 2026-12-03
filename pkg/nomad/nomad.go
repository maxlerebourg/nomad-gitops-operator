package nomad

import (
	"context"
	"fmt"
	"time"

	nc "github.com/hashicorp/nomad/api"
)

const requestTimeout = 60 * time.Second

type Client struct {
	nc  *nc.Client
	ctx context.Context
}

func NewClient(ctx context.Context) (*Client, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	config := nc.DefaultConfig()
	ncClient, err := nc.NewClient(config)
	if err != nil {
		return nil, err
	}

	return &Client{nc: ncClient, ctx: ctx}, nil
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
	job.SetMeta("nomoporater", "true")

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

func (client *Client) GetVariableItems(name string) (nc.VariableItems, error) {
	opts, cancel := client.queryOptions()
	defer cancel()

	variableItems, _, err := client.nc.Variables().GetVariableItems(name, opts)
	if err != nil {
		return nil, err
	}

	return variableItems, nil
}

func (client *Client) UpdateVariable(v *nc.Variable) error {
	opts, cancel := client.writeOptions()
	defer cancel()

	_, _, err := client.nc.Variables().Update(v, opts)
	if err != nil {
		return err
	}

	return nil
}

func (client *Client) DeleteVariable(path string) error {
	opts, cancel := client.writeOptions()
	defer cancel()

	_, err := client.nc.Variables().Delete(path, opts)
	if err != nil {
		return err
	}

	return nil
}

func (client *Client) ListVariables() (map[string]*nc.Variable, error) {
	opts, cancel := client.queryOptions()
	defer cancel()

	variablelist, _, err := client.nc.Variables().List(opts)
	if err != nil {
		return nil, err
	}

	variables := make(map[string]*nc.Variable)

	for _, variable := range variablelist {
		v, _, err := client.nc.Variables().Read(variable.Path, opts)
		if err != nil {
			return nil, err
		}
		variables[variable.Path] = v
	}

	return variables, nil
}
