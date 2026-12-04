package reconcile

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/go-git/go-billy/v5"
	"github.com/go-git/go-billy/v5/memfs"
	"github.com/go-git/go-billy/v5/util"
	nc "github.com/hashicorp/nomad/api"

	"nomad-gitops-operator/pkg/nomad"
)

type fakeNamespaceAPI struct {
	applied   []*nc.Namespace
	current   []*nc.Namespace
	deleted   []string
	listCalls int
}

func newFakeNamespaceAPI(t *testing.T, f *fakeNamespaceAPI) *httptest.Server {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPut && r.URL.Path == "/v1/namespace":
			var ns nc.Namespace
			if err := json.NewDecoder(r.Body).Decode(&ns); err != nil {
				t.Errorf("decode namespace: %v", err)
			}
			f.applied = append(f.applied, &ns)
			_, _ = w.Write([]byte("{}"))

		case r.Method == http.MethodGet && r.URL.Path == "/v1/namespaces":
			f.listCalls++
			_ = json.NewEncoder(w).Encode(f.current)

		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/v1/namespace/"):
			name := strings.TrimPrefix(r.URL.Path, "/v1/namespace/")
			if name == "blocked" {
				http.Error(w, "namespace has jobs", http.StatusBadRequest)
				return
			}
			f.deleted = append(f.deleted, name)
			_, _ = w.Write([]byte("{}"))

		default:
			http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)

	return srv
}

func testClient(t *testing.T, url string) *nomad.Client {
	t.Helper()
	t.Setenv("NOMAD_ADDR", url)

	client, err := nomad.NewClient(context.Background(), "op")
	if err != nil {
		t.Fatalf("new client: %v", err)
	}

	return client
}

func TestApplyNamespaces(t *testing.T) {
	fake := &fakeNamespaceAPI{}
	client := testClient(t, newFakeNamespaceAPI(t, fake).URL)

	fs := memfs.New()
	doc := `name: team-a
description: A
capabilities:
  enabled_task_drivers: [docker]
---
name: team-b
---
description: missing name
---
name: team-a
---
`
	if err := util.WriteFile(fs, "ns/team.namespace.yml", []byte(doc), 0644); err != nil {
		t.Fatal(err)
	}

	desired, files, err := loadNamespaces(fs, "ns/*.namespace.yml")
	if err != nil {
		t.Fatalf("loadNamespaces: %v", err)
	}
	if files != 1 {
		t.Fatalf("files = %d, want 1", files)
	}
	if len(desired) != 2 {
		t.Fatalf("desired = %v, want 2 entries", desired)
	}
	if err := applyNamespaces(client, desired, nil); err != nil {
		t.Fatalf("applyNamespaces: %v", err)
	}
	if len(fake.applied) != 2 {
		t.Fatalf("applied = %d, want 2", len(fake.applied))
	}
	var teamA *nc.Namespace
	for _, ns := range fake.applied {
		if ns.Meta["nomoperator"] != "op" {
			t.Fatalf("namespace %s marker = %v", ns.Name, ns.Meta)
		}
		if ns.Name == "team-a" {
			teamA = ns
		}
	}
	if teamA == nil {
		t.Fatalf("team-a was not applied: %+v", fake.applied)
	}
	caps := teamA.Capabilities
	if caps == nil || !reflect.DeepEqual(caps.EnabledTaskDrivers, []string{"docker"}) {
		t.Fatalf("capabilities not converted: %+v", caps)
	}
}

func TestApplyNamespacesUnknownField(t *testing.T) {
	fs := memfs.New()
	if err := util.WriteFile(fs, "bad.namespace.yml", []byte("naem: x\n"), 0644); err != nil {
		t.Fatal(err)
	}

	if _, _, err := loadNamespaces(fs, "*.namespace.yml"); err == nil {
		t.Fatal("expected an error for an unknown field")
	}
}

func TestApplyNamespacesDisabled(t *testing.T) {
	desired, files, err := loadNamespaces(memfs.New(), "")
	if err != nil || files != 0 || len(desired) != 0 {
		t.Fatalf("disabled load: desired=%v files=%d err=%v", desired, files, err)
	}
}

func TestApplyNamespacesSkipsUnchanged(t *testing.T) {
	fake := &fakeNamespaceAPI{}
	client := testClient(t, newFakeNamespaceAPI(t, fake).URL)

	fs := memfs.New()
	doc := "name: team-a\ndescription: A\nmeta:\n  owner: x\n"
	if err := util.WriteFile(fs, "ns/team.yml", []byte(doc), 0644); err != nil {
		t.Fatal(err)
	}

	desired, _, err := loadNamespaces(fs, "ns/*.yml")
	if err != nil {
		t.Fatalf("loadNamespaces: %v", err)
	}

	current := map[string]*nc.Namespace{
		"team-a": {
			Name:        "team-a",
			Description: "A",
			Meta:        map[string]string{"owner": "x", "nomoperator": "op"},
		},
	}
	if err := applyNamespaces(client, desired, current); err != nil {
		t.Fatalf("applyNamespaces: %v", err)
	}
	if len(fake.applied) != 0 {
		t.Fatalf("unchanged namespace was applied: %+v", fake.applied)
	}

	current["team-a"].Description = "B"
	if err := applyNamespaces(client, desired, current); err != nil {
		t.Fatalf("applyNamespaces: %v", err)
	}
	if len(fake.applied) != 1 {
		t.Fatalf("changed namespace was not applied: %+v", fake.applied)
	}
}

func TestPruneNamespaces(t *testing.T) {
	fake := &fakeNamespaceAPI{
		current: []*nc.Namespace{
			{Name: "default", Meta: map[string]string{"nomoperator": "op"}},
			{Name: "team-a", Meta: map[string]string{"nomoperator": "op"}},
			{Name: "team-b", Meta: map[string]string{"nomoperator": "op"}},
			{Name: "foreign", Meta: map[string]string{"nomoperator": "other"}},
			{Name: "blocked", Meta: map[string]string{"nomoperator": "op"}},
		},
	}
	client := testClient(t, newFakeNamespaceAPI(t, fake).URL)

	current := make(map[string]*nc.Namespace, len(fake.current))
	for _, ns := range fake.current {
		current[ns.Name] = ns
	}
	desired := map[string]*nc.Namespace{"team-b": {Name: "team-b"}}

	pruneNamespaces(client, desired, current, 1)

	if fake.listCalls != 0 {
		t.Fatalf("listCalls = %d, want 0", fake.listCalls)
	}
	if !reflect.DeepEqual(fake.deleted, []string{"team-a"}) {
		t.Fatalf("deleted = %v, want [team-a]", fake.deleted)
	}
}

func TestPruneNamespacesZeroMatch(t *testing.T) {
	fake := &fakeNamespaceAPI{}
	client := testClient(t, newFakeNamespaceAPI(t, fake).URL)

	pruneNamespaces(client, nil, nil, 0)

	if fake.listCalls != 0 || len(fake.deleted) != 0 {
		t.Fatalf("prune ran without matched files: listCalls=%d deleted=%v", fake.listCalls, fake.deleted)
	}
}

func TestRunNamespaceLifecycle(t *testing.T) {
	var order []string
	current := []*nc.Namespace{
		{Name: "team-a", Meta: map[string]string{"nomoperator": "op"}},
		{Name: "team-old", Meta: map[string]string{"nomoperator": "op"}},
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPut && r.URL.Path == "/v1/namespace":
			var ns nc.Namespace
			_ = json.NewDecoder(r.Body).Decode(&ns)
			order = append(order, "apply:"+ns.Name)
			_, _ = w.Write([]byte("{}"))

		case r.Method == http.MethodGet && r.URL.Path == "/v1/jobs":
			order = append(order, "list-jobs")
			_, _ = w.Write([]byte("[]"))

		case r.Method == http.MethodGet && r.URL.Path == "/v1/vars":
			order = append(order, "list-vars")
			_, _ = w.Write([]byte("[]"))

		case r.Method == http.MethodGet && r.URL.Path == "/v1/namespaces":
			_ = json.NewEncoder(w).Encode(current)

		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/v1/namespace/"):
			order = append(order, "delete:"+strings.TrimPrefix(r.URL.Path, "/v1/namespace/"))
			_, _ = w.Write([]byte("{}"))

		default:
			http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
		}
	}))
	defer srv.Close()
	t.Setenv("NOMAD_ADDR", srv.URL)

	fs := memfs.New()
	if err := util.WriteFile(fs, "ns/team.yml", []byte("name: team-a\ndescription: A\n"), 0644); err != nil {
		t.Fatal(err)
	}

	err := Run(ReconcileOptions{
		Context:       context.Background(),
		OperatorID:    "op",
		Path:          "none/*.hcl",
		VarPath:       "none/*.yml",
		NamespacePath: "ns/*.yml",
		Watch:         false,
		Fs:            func() (billy.Filesystem, error) { return fs, nil },
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	joined := strings.Join(order, ",")
	if !strings.Contains(joined, "apply:team-a") || !strings.Contains(joined, "delete:team-old") {
		t.Fatalf("order = %v", order)
	}
	if strings.Contains(joined, "delete:team-a") {
		t.Fatalf("team-a should not be deleted: %v", order)
	}
	if strings.Index(joined, "apply:team-a") > strings.Index(joined, "delete:team-old") {
		t.Fatalf("apply should happen before delete: %v", order)
	}
}
