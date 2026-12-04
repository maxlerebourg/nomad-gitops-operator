package reconcile

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/go-git/go-billy/v5"
	"github.com/go-git/go-billy/v5/memfs"
	"github.com/go-git/go-billy/v5/util"
	nc "github.com/hashicorp/nomad/api"
)

type fakeCSIVolumeAPI struct {
	volumes    map[string]*nc.CSIVolume
	created    []*nc.CSIVolume
	applied    []*nc.CSIVolume
	attempted  []string
	deleted    []string
	listCalls  int
	failCreate bool
}

func newFakeCSIVolumeAPI(t *testing.T, f *fakeCSIVolumeAPI) *httptest.Server {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		namespace := r.URL.Query().Get("namespace")
		if namespace == "" || namespace == "*" {
			namespace = "default"
		}

		switch {
		case r.Method == http.MethodGet && (r.URL.Path == "/v1/jobs" || r.URL.Path == "/v1/vars"):
			_, _ = w.Write([]byte("[]"))

		case r.Method == http.MethodGet && r.URL.Path == "/v1/volumes":
			f.listCalls++
			var stubs []*nc.CSIVolumeListStub
			for _, vol := range f.volumes {
				stubs = append(stubs, &nc.CSIVolumeListStub{
					ID: vol.ID, Namespace: vol.Namespace, Name: vol.Name,
					ExternalID: vol.ExternalID, PluginID: vol.PluginID,
				})
			}
			_ = json.NewEncoder(w).Encode(stubs)

		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/volume/csi/"):
			id := strings.TrimPrefix(r.URL.Path, "/v1/volume/csi/")
			vol, ok := f.volumes[namespace+"/"+id]
			if !ok {
				http.Error(w, `{"error":"not found"}`, http.StatusNotFound)
				return
			}
			_ = json.NewEncoder(w).Encode(vol)

		case r.Method == http.MethodPut && strings.HasSuffix(r.URL.Path, "/create"):
			if f.failCreate {
				http.Error(w, "create not supported", http.StatusBadRequest)
				return
			}
			var req nc.CSIVolumeCreateRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			vol := req.Volumes[0]
			if f.volumes == nil {
				f.volumes = make(map[string]*nc.CSIVolume)
			}
			f.volumes[namespace+"/"+vol.ID] = vol
			f.created = append(f.created, vol)
			_, _ = w.Write([]byte("{}"))

		case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/v1/volume/csi/"):
			var req nc.CSIVolumeRegisterRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			vol := req.Volumes[0]
			if f.volumes == nil {
				f.volumes = make(map[string]*nc.CSIVolume)
			}
			f.volumes[namespace+"/"+vol.ID] = vol
			f.applied = append(f.applied, vol)
			_, _ = w.Write([]byte("{}"))

		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/v1/volume/csi/"):
			id := strings.TrimPrefix(r.URL.Path, "/v1/volume/csi/")
			f.attempted = append(f.attempted, namespace+"/"+id)
			if strings.Contains(id, "busy") {
				http.Error(w, "volume is in use", http.StatusBadRequest)
				return
			}
			delete(f.volumes, namespace+"/"+id)
			f.deleted = append(f.deleted, namespace+"/"+id)
			_, _ = w.Write([]byte("{}"))

		default:
			http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)

	return srv
}

func TestLoadVolumes(t *testing.T) {
	fs := memfs.New()
	doc := `id: nomoperator-a
namespace: dc2
plugin_id: aws-ebs
capabilities:
  - access_mode: single-node-writer
    attachment_mode: file-system
mount_options:
  fs_type: ext4
  mount_flags: [noatime]
parameters:
  type: gp3
---
id: nomoperator-b
plugin_id: aws-ebs
capabilities:
  - access_mode: single-node-reader-only
    attachment_mode: file-system
---
`
	if err := util.WriteFile(fs, "volumes/volumes.volume.yml", []byte(doc), 0644); err != nil {
		t.Fatal(err)
	}

	desired, files, err := loadVolumes(fs, "volumes/*.volume.yml", "nomoperator-")
	if err != nil {
		t.Fatalf("loadVolumes: %v", err)
	}
	if files != 1 || len(desired) != 2 {
		t.Fatalf("files=%d desired=%d, want 1 and 2", files, len(desired))
	}

	vol := desired["dc2/nomoperator-a"]
	if vol == nil || vol.PluginID != "aws-ebs" {
		t.Fatalf("volume not converted: %+v", vol)
	}
	if vol.MountOptions == nil || vol.MountOptions.FSType != "ext4" {
		t.Fatalf("mount options not converted: %+v", vol.MountOptions)
	}
	if len(vol.RequestedCapabilities) != 1 ||
		vol.RequestedCapabilities[0].AccessMode != nc.CSIVolumeAccessMode("single-node-writer") {
		t.Fatalf("capabilities not converted: %+v", vol.RequestedCapabilities)
	}
}

func TestLoadVolumesPrefixGuard(t *testing.T) {
	fs := memfs.New()
	if err := util.WriteFile(fs, "bad.volume.yml", []byte("id: ghost-db\nplugin_id: p\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := loadVolumes(fs, "*.volume.yml", "nomoperator-"); err == nil {
		t.Fatal("expected a prefix error")
	}

	desired, _, err := loadVolumes(fs, "*.volume.yml", "")
	if err != nil {
		t.Fatalf("empty prefix should accept any id: %v", err)
	}
	if _, ok := desired["default/ghost-db"]; !ok {
		t.Fatalf("volume not loaded: %v", desired)
	}

	fs = memfs.New()
	if err := util.WriteFile(fs, "bad.volume.yml", []byte("plugin_id: p\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := loadVolumes(fs, "*.volume.yml", ""); err == nil {
		t.Fatal("expected a missing id error")
	}
}

func TestLoadVolumesQuotedPrefix(t *testing.T) {
	fs := memfs.New()
	if err := util.WriteFile(fs, "ok.volume.yml", []byte("id: ghost-db\nplugin_id: p\n"), 0644); err != nil {
		t.Fatal(err)
	}

	desired, _, err := loadVolumes(fs, "*.volume.yml", "''")
	if err != nil {
		t.Fatalf("quoted empty prefix should disable the guard: %v", err)
	}
	if _, ok := desired["default/ghost-db"]; !ok {
		t.Fatalf("volume not loaded: %v", desired)
	}
}

func TestApplyVolumes(t *testing.T) {
	fake := &fakeCSIVolumeAPI{}
	client := testClient(t, newFakeCSIVolumeAPI(t, fake).URL)

	vol := &nc.CSIVolume{
		ID: "nomoperator-data", Name: "data", ExternalID: "vol-1",
		Namespace: "default", PluginID: "aws-ebs",
		RequestedCapabilities: []*nc.CSIVolumeCapability{{
			AccessMode:     nc.CSIVolumeAccessMode("single-node-writer"),
			AttachmentMode: nc.CSIVolumeAttachmentMode("file-system"),
		}},
	}
	desired := map[string]*nc.CSIVolume{"default/nomoperator-data": vol}

	if err := applyVolumes(client, desired); err != nil {
		t.Fatalf("applyVolumes: %v", err)
	}
	if len(fake.created) != 1 || len(fake.applied) != 0 {
		t.Fatalf("created=%d applied=%d, want 1 and 0", len(fake.created), len(fake.applied))
	}

	if err := applyVolumes(client, desired); err != nil {
		t.Fatalf("applyVolumes: %v", err)
	}
	if len(fake.created) != 1 || len(fake.applied) != 0 {
		t.Fatalf("unchanged volume was applied again: created=%d applied=%d", len(fake.created), len(fake.applied))
	}

	vol.Parameters = map[string]string{"type": "gp3"}
	if err := applyVolumes(client, desired); err != nil {
		t.Fatalf("applyVolumes: %v", err)
	}
	if len(fake.applied) != 1 {
		t.Fatalf("changed volume was not applied: %d", len(fake.applied))
	}
}

func TestApplyVolumesCreateFallback(t *testing.T) {
	fake := &fakeCSIVolumeAPI{failCreate: true}
	client := testClient(t, newFakeCSIVolumeAPI(t, fake).URL)

	desired := map[string]*nc.CSIVolume{
		"default/op-data": {
			ID: "op-data", Namespace: "default", PluginID: "p",
			RequestedCapacityMin: 1024,
			RequestedCapabilities: []*nc.CSIVolumeCapability{{
				AccessMode:     nc.CSIVolumeAccessMode("single-node-writer"),
				AttachmentMode: nc.CSIVolumeAttachmentMode("file-system"),
			}},
		},
	}

	if err := applyVolumes(client, desired); err != nil {
		t.Fatalf("applyVolumes: %v", err)
	}
	if len(fake.created) != 0 {
		t.Fatalf("created = %d, want 0", len(fake.created))
	}
	if len(fake.applied) != 1 {
		t.Fatalf("fallback register was not called: applied=%d", len(fake.applied))
	}

	if err := applyVolumes(client, desired); err != nil {
		t.Fatalf("applyVolumes: %v", err)
	}
	if len(fake.applied) != 1 {
		t.Fatalf("existing volume should not be re-registered: applied=%d", len(fake.applied))
	}
}

func TestApplyVolumesIgnoresServerOnlyFields(t *testing.T) {
	fake := &fakeCSIVolumeAPI{
		volumes: map[string]*nc.CSIVolume{
			"default/nomoperator-data": {
				ID: "nomoperator-data", Name: "server-name", ExternalID: "ext",
				Namespace: "default", PluginID: "p",
				Parameters: map[string]string{"server": "10.0.0.1"},
				Context:    map[string]string{"server": "10.0.0.1"},
				RequestedCapabilities: []*nc.CSIVolumeCapability{{
					AccessMode:     nc.CSIVolumeAccessMode("single-node-writer"),
					AttachmentMode: nc.CSIVolumeAttachmentMode("file-system"),
				}},
			},
		},
	}
	client := testClient(t, newFakeCSIVolumeAPI(t, fake).URL)

	desired := map[string]*nc.CSIVolume{
		"default/nomoperator-data": {
			ID: "nomoperator-data", Namespace: "default", PluginID: "p",
			RequestedCapabilities: []*nc.CSIVolumeCapability{{
				AccessMode:     nc.CSIVolumeAccessMode("single-node-writer"),
				AttachmentMode: nc.CSIVolumeAttachmentMode("file-system"),
			}},
		},
	}

	if err := applyVolumes(client, desired); err != nil {
		t.Fatalf("applyVolumes: %v", err)
	}
	if len(fake.applied) != 0 {
		t.Fatalf("server-only fields triggered a re-apply: %v", fake.applied)
	}

	desired["default/nomoperator-data"].Parameters = map[string]string{"server": "10.0.0.2"}
	if err := applyVolumes(client, desired); err != nil {
		t.Fatalf("applyVolumes: %v", err)
	}
	if len(fake.applied) != 1 {
		t.Fatalf("changed parameters were not applied: %d", len(fake.applied))
	}
}

func TestApplyVolumesRedactedMountFlags(t *testing.T) {
	fake := &fakeCSIVolumeAPI{
		volumes: map[string]*nc.CSIVolume{
			"default/nomoperator-data": {
				ID: "nomoperator-data", Namespace: "default", PluginID: "p",
				MountOptions: &nc.CSIMountOptions{
					FSType:     "nfs",
					MountFlags: []string{"[REDACTED]"},
				},
			},
		},
	}
	client := testClient(t, newFakeCSIVolumeAPI(t, fake).URL)

	desired := map[string]*nc.CSIVolume{
		"default/nomoperator-data": {
			ID: "nomoperator-data", Namespace: "default", PluginID: "p",
			MountOptions: &nc.CSIMountOptions{
				FSType:     "nfs",
				MountFlags: []string{"timeo=30"},
			},
		},
	}

	if err := applyVolumes(client, desired); err != nil {
		t.Fatalf("applyVolumes: %v", err)
	}
	if len(fake.applied) != 0 {
		t.Fatalf("volume with redacted mount flags was re-applied: %d", len(fake.applied))
	}

	fake.volumes["default/nomoperator-data"].MountOptions.FSType = "xfs"
	if err := applyVolumes(client, desired); err != nil {
		t.Fatalf("applyVolumes: %v", err)
	}
	if len(fake.applied) != 1 {
		t.Fatalf("changed mount options were not applied: %d", len(fake.applied))
	}
}

func TestPruneVolumes(t *testing.T) {
	fake := &fakeCSIVolumeAPI{
		volumes: map[string]*nc.CSIVolume{
			"default/nomoperator-a":    {ID: "nomoperator-a", Namespace: "default"},
			"default/nomoperator-busy": {ID: "nomoperator-busy", Namespace: "default"},
			"default/foreign-b":        {ID: "foreign-b", Namespace: "default"},
		},
	}
	client := testClient(t, newFakeCSIVolumeAPI(t, fake).URL)

	pruneVolumes(client, map[string]*nc.CSIVolume{}, "nomoperator-")

	gotAttempted := append([]string(nil), fake.attempted...)
	sort.Strings(gotAttempted)
	wantAttempted := []string{"default/nomoperator-a", "default/nomoperator-busy"}
	if !reflect.DeepEqual(gotAttempted, wantAttempted) {
		t.Fatalf("attempted = %v, want %v", fake.attempted, wantAttempted)
	}

	gotDeleted := append([]string(nil), fake.deleted...)
	sort.Strings(gotDeleted)
	wantDeleted := []string{"default/nomoperator-a"}
	if !reflect.DeepEqual(gotDeleted, wantDeleted) {
		t.Fatalf("deleted = %v, want %v", fake.deleted, wantDeleted)
	}
}

func TestRunDeregistersVolumes(t *testing.T) {
	fake := &fakeCSIVolumeAPI{
		volumes: map[string]*nc.CSIVolume{
			"default/op-ghost-db": {ID: "op-ghost-db", Namespace: "default"},
		},
	}
	srv := newFakeCSIVolumeAPI(t, fake)
	t.Setenv("NOMAD_ADDR", srv.URL)

	fs := memfs.New()
	err := Run(ReconcileOptions{
		Context:           context.Background(),
		OperatorID:        "op",
		VolumePrefix:      "op-",
		Path:              "none/*.hcl",
		VarPath:           "none/*.yml",
		VolumePath:        "volumes/*.volume.yml", // matches no file
		DeregisterVolumes: true,
		Watch:             false,
		Fs:                func() (billy.Filesystem, error) { return fs, nil },
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	if !reflect.DeepEqual(fake.deleted, []string{"default/op-ghost-db"}) {
		t.Fatalf("deleted = %v, want [default/op-ghost-db]", fake.deleted)
	}
}

func TestRunUsesVolumePrefix(t *testing.T) {
	fake := &fakeCSIVolumeAPI{
		volumes: map[string]*nc.CSIVolume{
			"default/custom-ghost-db": {ID: "custom-ghost-db", Namespace: "default"},
			"default/op-ghost-db":     {ID: "op-ghost-db", Namespace: "default"},
		},
	}
	srv := newFakeCSIVolumeAPI(t, fake)
	t.Setenv("NOMAD_ADDR", srv.URL)

	fs := memfs.New()
	err := Run(ReconcileOptions{
		Context:           context.Background(),
		OperatorID:        "op",
		VolumePrefix:      "custom-",
		Path:              "none/*.hcl",
		VarPath:           "none/*.yml",
		VolumePath:        "volumes/*.volume.yml", // matches no file
		DeregisterVolumes: true,
		Watch:             false,
		Fs:                func() (billy.Filesystem, error) { return fs, nil },
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	if !reflect.DeepEqual(fake.deleted, []string{"default/custom-ghost-db"}) {
		t.Fatalf("deleted = %v, want [default/custom-ghost-db]", fake.deleted)
	}
}

func TestRunDisablesVolumePrefix(t *testing.T) {
	fake := &fakeCSIVolumeAPI{
		volumes: map[string]*nc.CSIVolume{
			"default/custom-ghost-db": {ID: "custom-ghost-db", Namespace: "default"},
			"default/other-ghost-db":  {ID: "other-ghost-db", Namespace: "default"},
		},
	}
	srv := newFakeCSIVolumeAPI(t, fake)
	t.Setenv("NOMAD_ADDR", srv.URL)

	fs := memfs.New()
	err := Run(ReconcileOptions{
		Context:           context.Background(),
		OperatorID:        "op",
		VolumePrefix:      "",
		Path:              "none/*.hcl",
		VarPath:           "none/*.yml",
		VolumePath:        "volumes/*.volume.yml", // matches no file
		DeregisterVolumes: true,
		Watch:             false,
		Fs:                func() (billy.Filesystem, error) { return fs, nil },
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	gotDeleted := append([]string(nil), fake.deleted...)
	sort.Strings(gotDeleted)
	wantDeleted := []string{"default/custom-ghost-db", "default/other-ghost-db"}
	if !reflect.DeepEqual(gotDeleted, wantDeleted) {
		t.Fatalf("deleted = %v, want %v", gotDeleted, wantDeleted)
	}
}
