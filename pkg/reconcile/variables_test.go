package reconcile

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/go-git/go-billy/v5/memfs"
	"github.com/go-git/go-billy/v5/util"
	nc "github.com/hashicorp/nomad/api"
)

type fakeVariableAPI struct {
	items   map[string]map[string]string
	applied map[string]map[string]string
	deleted []string
}

func newFakeVariableAPI(t *testing.T, f *fakeVariableAPI) *httptest.Server {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		path := strings.TrimPrefix(r.URL.Path, "/v1/var/")
		namespace := r.URL.Query().Get("namespace")
		if namespace == "" {
			namespace = "default"
		}
		key := namespace + "/" + path

		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/vars":
			var metas []*nc.VariableMetadata
			for k := range f.items {
				parts := strings.SplitN(k, "/", 2)
				metas = append(metas, &nc.VariableMetadata{Namespace: parts[0], Path: parts[1]})
			}
			_ = json.NewEncoder(w).Encode(metas)

		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/var/"):
			items, ok := f.items[key]
			if !ok {
				http.Error(w, `{"error":"not found"}`, http.StatusNotFound)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Namespace": namespace, "Path": path, "Items": items,
			})

		case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/v1/var/"):
			var body struct {
				Namespace string
				Items     map[string]string
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body.Namespace != "" {
				namespace = body.Namespace
				key = namespace + "/" + path
			}
			f.items[key] = body.Items
			if f.applied == nil {
				f.applied = make(map[string]map[string]string)
			}
			f.applied[key] = body.Items
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Namespace": namespace, "Path": path, "Items": body.Items,
			})

		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/v1/var/"):
			delete(f.items, key)
			f.deleted = append(f.deleted, key)
			_, _ = w.Write([]byte("{}"))

		default:
			http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)

	return srv
}

func TestApplyVariablesMergeAndPrune(t *testing.T) {
	fake := &fakeVariableAPI{
		items: map[string]map[string]string{
			"dc2/v": {
				"A": "1", "B": "2", "U": "3",
				"nomoporator": "A,B", "nomoporatorOldKeys": "A",
			},
		},
	}
	client := testClient(t, newFakeVariableAPI(t, fake).URL)

	fs := memfs.New()
	doc := `namespace: dc2
path: v
items:
  A: "10"
---
path: w
items:
  B: "2"
`
	if err := util.WriteFile(fs, "vars/v.yml", []byte(doc), 0644); err != nil {
		t.Fatal(err)
	}

	desired, err := applyVariables(client, fs, "vars/*.yml", "nomoporator", false)
	if err != nil {
		t.Fatalf("applyVariables: %v", err)
	}
	if len(desired) != 2 {
		t.Fatalf("desired = %v, want 2 entries", desired)
	}

	want := map[string]string{"A": "10", "U": "3", "nomoporator": "A"}
	if !reflect.DeepEqual(fake.applied["dc2/v"], want) {
		t.Fatalf("dc2/v = %v, want %v", fake.applied["dc2/v"], want)
	}
	if _, ok := fake.applied["dc2/v"]["nomoporatorOldKeys"]; ok {
		t.Fatal("nomoporatorOldKeys should have been dropped")
	}

	wantDefault := map[string]string{"B": "2", "nomoporator": "B"}
	if !reflect.DeepEqual(fake.applied["default/w"], wantDefault) {
		t.Fatalf("default/w = %v, want %v", fake.applied["default/w"], wantDefault)
	}
}

func TestApplyVariablesSkipsUnchanged(t *testing.T) {
	fake := &fakeVariableAPI{
		items: map[string]map[string]string{
			"default/v": {"a": "1", "b": "2", "nomoporator": "a,b"},
		},
	}
	client := testClient(t, newFakeVariableAPI(t, fake).URL)

	fs := memfs.New()
	doc := "path: v\nitems:\n  b: \"2\"\n  a: \"1\"\n"
	if err := util.WriteFile(fs, "vars/v.yml", []byte(doc), 0644); err != nil {
		t.Fatal(err)
	}

	if _, err := applyVariables(client, fs, "vars/*.yml", "nomoporator", false); err != nil {
		t.Fatalf("applyVariables: %v", err)
	}
	if len(fake.applied) != 0 {
		t.Fatalf("unchanged variable was applied: %v", fake.applied)
	}

	doc = "path: v\nitems:\n  a: \"11\"\n  b: \"2\"\n"
	if err := util.WriteFile(fs, "vars/v.yml", []byte(doc), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := applyVariables(client, fs, "vars/*.yml", "nomoporator", false); err != nil {
		t.Fatalf("applyVariables: %v", err)
	}
	if len(fake.applied) != 1 {
		t.Fatalf("changed variable was not applied: %v", fake.applied)
	}
	if got := fake.applied["default/v"]["a"]; got != "11" {
		t.Fatalf("a = %q, want 11", got)
	}
}

func TestApplyVariablesDeleteUnmanaged(t *testing.T) {
	fake := &fakeVariableAPI{
		items: map[string]map[string]string{
			"default/v": {"A": "1", "U": "3", "nomoporator": "A"},
		},
	}
	client := testClient(t, newFakeVariableAPI(t, fake).URL)

	fs := memfs.New()
	if err := util.WriteFile(fs, "vars/v.yml", []byte("path: v\nitems:\n  A: \"10\"\n"), 0644); err != nil {
		t.Fatal(err)
	}

	if _, err := applyVariables(client, fs, "vars/*.yml", "nomoporator", true); err != nil {
		t.Fatalf("applyVariables: %v", err)
	}

	want := map[string]string{"A": "10", "nomoporator": "A"}
	if !reflect.DeepEqual(fake.applied["default/v"], want) {
		t.Fatalf("default/v = %v, want %v", fake.applied["default/v"], want)
	}
}

func TestPruneVariables(t *testing.T) {
	for _, tc := range []struct {
		name            string
		deleteUnmanaged bool
		wantDeleted     []string
	}{
		{name: "managed only", deleteUnmanaged: false, wantDeleted: []string{"default/m"}},
		{name: "with unmanaged", deleteUnmanaged: true, wantDeleted: []string{"default/m", "default/u"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeVariableAPI{
				items: map[string]map[string]string{
					"default/m": {"x": "1", "nomoporator": "x"},
					"default/u": {"y": "2"},
					"default/k": {"x": "1", "z": "2", "nomoporator": "x"},
				},
			}
			client := testClient(t, newFakeVariableAPI(t, fake).URL)

			if err := pruneVariables(client, map[string]struct{}{}, "nomoporator", tc.deleteUnmanaged); err != nil {
				t.Fatalf("pruneVariables: %v", err)
			}

			gotDeleted := append([]string(nil), fake.deleted...)
			wantDeleted := append([]string(nil), tc.wantDeleted...)
			sort.Strings(gotDeleted)
			sort.Strings(wantDeleted)
			if !reflect.DeepEqual(gotDeleted, wantDeleted) {
				t.Fatalf("deleted = %v, want %v", fake.deleted, tc.wantDeleted)
			}
			if got := fake.items["default/k"]; !reflect.DeepEqual(got, map[string]string{"z": "2"}) {
				t.Fatalf("default/k = %v, want only the unmanaged item", got)
			}
			if _, ok := fake.items["default/u"]; ok == tc.deleteUnmanaged {
				t.Fatalf("default/u presence = %v, deleteUnmanaged = %v", ok, tc.deleteUnmanaged)
			}
		})
	}
}
