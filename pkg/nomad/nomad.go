package nomad

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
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

// IsManaged reports whether an object belongs to this operator.
func (client *Client) IsManaged(meta map[string]string) bool {
	value, ok := meta[managedMetaName]
	return ok && value == client.operatorID
}

func (client *Client) queryOptions(namespace string) (*nc.QueryOptions, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(client.ctx, requestTimeout)
	return (&nc.QueryOptions{Namespace: namespace}).WithContext(ctx), cancel
}

func (client *Client) writeOptions(namespace string) (*nc.WriteOptions, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(client.ctx, requestTimeout)
	return (&nc.WriteOptions{Namespace: namespace}).WithContext(ctx), cancel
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
	opts, cancel := client.queryOptions("*")
	defer cancel()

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

	namespace := ""
	if job.Namespace != nil {
		namespace = *job.Namespace
	}

	opts, cancel := client.writeOptions(namespace)
	defer cancel()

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
	opts, cancel := client.writeOptions(namespace)
	defer cancel()

	_, _, err := client.nc.Jobs().Deregister(name, true, opts)
	if err != nil {
		return err
	}

	return nil
}

func (client *Client) GetVariableItems(path, namespace string) (nc.VariableItems, error) {
	opts, cancel := client.queryOptions(namespace)
	defer cancel()

	variableItems, _, err := client.nc.Variables().GetVariableItems(path, opts)
	if err != nil {
		return nil, err
	}

	return variableItems, nil
}

func (client *Client) UpdateVariable(v *nc.Variable) error {
	opts, cancel := client.writeOptions(v.Namespace)
	defer cancel()

	_, _, err := client.nc.Variables().Update(v, opts)
	if err != nil {
		return err
	}

	return nil
}

func (client *Client) DeleteVariable(path, namespace string) error {
	opts, cancel := client.writeOptions(namespace)
	defer cancel()

	_, err := client.nc.Variables().Delete(path, opts)
	if err != nil {
		return err
	}

	return nil
}

func (client *Client) ListVariables() (map[string]*nc.Variable, error) {
	opts, cancel := client.queryOptions("*")
	defer cancel()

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

		readOpts, readCancel := client.queryOptions(namespace)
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

func (client *Client) ListNamespaces() (map[string]*nc.Namespace, error) {
	opts, cancel := client.queryOptions("")
	defer cancel()

	list, _, err := client.nc.Namespaces().List(opts)
	if err != nil {
		return nil, err
	}

	namespaces := make(map[string]*nc.Namespace, len(list))
	for _, ns := range list {
		namespaces[ns.Name] = ns
	}

	return namespaces, nil
}

func (client *Client) ApplyNamespace(ns *nc.Namespace) error {
	if ns.Meta == nil {
		ns.Meta = make(map[string]string)
	}
	ns.Meta[managedMetaName] = client.operatorID

	opts, cancel := client.writeOptions("")
	defer cancel()

	_, err := client.nc.Namespaces().Register(ns, opts)
	return err
}

func (client *Client) DeleteNamespace(name string) error {
	if name == nc.DefaultNamespace {
		return fmt.Errorf("refusing to delete the default namespace")
	}

	opts, cancel := client.writeOptions("")
	defer cancel()

	_, err := client.nc.Namespaces().Delete(name, opts)
	return err
}

func CSIVolumeKey(namespace, id string) string {
	if namespace == "" {
		namespace = "default"
	}
	return namespace + "/" + id
}

// GetCSIVolume returns nil, nil when the volume does not exist.
func (client *Client) GetCSIVolume(id, namespace string) (*nc.CSIVolume, error) {
	opts, cancel := client.queryOptions(namespace)
	defer cancel()

	vol, _, err := client.nc.CSIVolumes().Info(id, opts)
	if err != nil {
		if isNotFound(err) {
			return nil, nil
		}
		return nil, err
	}

	return vol, nil
}

func (client *Client) ListCSIVolumes() (map[string]*nc.CSIVolumeListStub, error) {
	opts, cancel := client.queryOptions("*")
	defer cancel()

	list, _, err := client.nc.CSIVolumes().List(opts)
	if err != nil {
		return nil, err
	}

	volumes := make(map[string]*nc.CSIVolumeListStub, len(list))
	for _, vol := range list {
		volumes[CSIVolumeKey(vol.Namespace, vol.ID)] = vol
	}

	return volumes, nil
}

func (client *Client) RegisterCSIVolume(vol *nc.CSIVolume) error {
	opts, cancel := client.writeOptions(vol.Namespace)
	defer cancel()

	_, err := client.nc.CSIVolumes().Register(vol, opts)
	return err
}

func (client *Client) CreateCSIVolume(vol *nc.CSIVolume) error {
	opts, cancel := client.writeOptions(vol.Namespace)
	defer cancel()

	_, _, err := client.nc.CSIVolumes().Create(vol, opts)
	return err
}

// DeregisterCSIVolume removes the volume from Nomad without deleting it from
// the storage provider.
func (client *Client) DeregisterCSIVolume(id, namespace string) error {
	opts, cancel := client.writeOptions(namespace)
	defer cancel()

	return client.nc.CSIVolumes().Deregister(id, false, opts)
}

func (client *Client) CSIVolumeMatches(current, desired *nc.CSIVolume) bool {
	return len(client.CSIVolumeDifferences(current, desired)) == 0
}

// CSIVolumeDifferences lists the fields that differ. Optional fields left empty
// in the desired spec are ignored because Nomad may preserve server-side values
// that it cannot clear.
func (client *Client) CSIVolumeDifferences(current, desired *nc.CSIVolume) []string {
	if current == nil {
		return []string{"not registered"}
	}

	var diffs []string

	if current.ID != desired.ID {
		diffs = append(diffs, "id")
	}
	if desired.Name != "" && current.Name != desired.Name {
		diffs = append(diffs, "name")
	}
	if desired.ExternalID != "" && current.ExternalID != desired.ExternalID {
		diffs = append(diffs, "external_id")
	}
	if current.Namespace != desired.Namespace {
		diffs = append(diffs, "namespace")
	}
	if current.PluginID != desired.PluginID {
		diffs = append(diffs, "plugin_id")
	}
	if desired.MountOptions != nil && !mountOptionsEqual(current.MountOptions, desired.MountOptions) {
		diffs = append(diffs, "mount_options")
	}
	if len(desired.Parameters) > 0 && !maps.Equal(current.Parameters, desired.Parameters) {
		diffs = append(diffs, "parameters")
	}
	if len(desired.Context) > 0 && !maps.Equal(current.Context, desired.Context) {
		diffs = append(diffs, "context")
	}
	if !volumeCapabilitiesEqual(current.RequestedCapabilities, desired.RequestedCapabilities) {
		diffs = append(diffs, "capabilities")
	}

	return diffs
}

const redactedMountFlag = "[REDACTED]"

func mountOptionsEqual(a, b *nc.CSIMountOptions) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil {
		a = &nc.CSIMountOptions{}
	}
	if b == nil {
		b = &nc.CSIMountOptions{}
	}
	if a.FSType != b.FSType {
		return false
	}

	// The Nomad API redacts MountFlags in read responses, so they cannot be
	// compared; assume unchanged when the current value is the sentinel.
	if len(a.MountFlags) == 1 && a.MountFlags[0] == redactedMountFlag {
		return true
	}

	return slices.Equal(a.MountFlags, b.MountFlags)
}

func volumeCapabilitiesEqual(a, b []*nc.CSIVolumeCapability) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] == nil || b[i] == nil {
			if a[i] != b[i] {
				return false
			}
			continue
		}
		if a[i].AccessMode != b[i].AccessMode || a[i].AttachmentMode != b[i].AttachmentMode {
			return false
		}
	}

	return true
}

func isNotFound(err error) bool {
	var ure nc.UnexpectedResponseError
	return errors.As(err, &ure) && ure.StatusCode() == http.StatusNotFound
}

// NamespaceMatches reports whether the current namespace already matches the
// desired spec and this operator's ownership marker.
func (client *Client) NamespaceMatches(current, desired *nc.Namespace) bool {
	expected := *desired
	expected.Meta = make(map[string]string, len(desired.Meta)+1)
	for key, value := range desired.Meta {
		expected.Meta[key] = value
	}
	expected.Meta[managedMetaName] = client.operatorID

	return namespaceEqual(current, &expected)
}

// RequiredExtraClaims and OptionalExtraClaims are not part of the YAML schema,
// so they are intentionally not compared.
func namespaceEqual(current, desired *nc.Namespace) bool {
	return current.Name == desired.Name &&
		current.Description == desired.Description &&
		current.Quota == desired.Quota &&
		maps.Equal(current.Meta, desired.Meta) &&
		capabilitiesEqual(current.Capabilities, desired.Capabilities) &&
		nodePoolEqual(current.NodePoolConfiguration, desired.NodePoolConfiguration) &&
		vaultEqual(current.VaultConfiguration, desired.VaultConfiguration) &&
		consulEqual(current.ConsulConfiguration, desired.ConsulConfiguration)
}

func capabilitiesEqual(a, b *nc.NamespaceCapabilities) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil {
		a = &nc.NamespaceCapabilities{}
	}
	if b == nil {
		b = &nc.NamespaceCapabilities{}
	}

	return slices.Equal(a.EnabledTaskDrivers, b.EnabledTaskDrivers) &&
		slices.Equal(a.DisabledTaskDrivers, b.DisabledTaskDrivers) &&
		slices.Equal(a.EnabledNetworkModes, b.EnabledNetworkModes) &&
		slices.Equal(a.DisabledNetworkModes, b.DisabledNetworkModes)
}

func nodePoolEqual(a, b *nc.NamespaceNodePoolConfiguration) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil {
		a = &nc.NamespaceNodePoolConfiguration{}
	}
	if b == nil {
		b = &nc.NamespaceNodePoolConfiguration{}
	}

	return a.Default == b.Default &&
		slices.Equal(a.Allowed, b.Allowed) &&
		slices.Equal(a.Denied, b.Denied)
}

func vaultEqual(a, b *nc.NamespaceVaultConfiguration) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil {
		a = &nc.NamespaceVaultConfiguration{}
	}
	if b == nil {
		b = &nc.NamespaceVaultConfiguration{}
	}

	return a.Default == b.Default &&
		slices.Equal(a.Allowed, b.Allowed) &&
		slices.Equal(a.Denied, b.Denied)
}

func consulEqual(a, b *nc.NamespaceConsulConfiguration) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil {
		a = &nc.NamespaceConsulConfiguration{}
	}
	if b == nil {
		b = &nc.NamespaceConsulConfiguration{}
	}

	return a.Default == b.Default &&
		slices.Equal(a.Allowed, b.Allowed) &&
		slices.Equal(a.Denied, b.Denied)
}
