package reconcile

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/go-git/go-billy/v5/memfs"
	"github.com/go-git/go-billy/v5/util"
	nc "github.com/hashicorp/nomad/api"
)

type fakeJobAPI struct {
	registered []*nc.Job
	list       []*nc.JobListStub
	deleted    []string
}

func newFakeJobAPI(t *testing.T, f *fakeJobAPI) *httptest.Server {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPut && r.URL.Path == "/v1/jobs/parse":
			var req nc.JobsParseRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			if strings.Contains(req.JobHCL, "bad") {
				http.Error(w, "parse error", http.StatusBadRequest)
				return
			}
			name := "good"
			if strings.Contains(req.JobHCL, "dup") {
				name = "dup"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ID": name, "Name": name, "Namespace": "default",
			})

		case r.Method == http.MethodPut && strings.HasSuffix(r.URL.Path, "/plan"):
			_, _ = w.Write([]byte("{}"))

		case r.Method == http.MethodPut && r.URL.Path == "/v1/jobs":
			var req nc.JobRegisterRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			f.registered = append(f.registered, req.Job)
			_, _ = w.Write([]byte(`{"EvalID":"e1"}`))

		case r.Method == http.MethodGet && r.URL.Path == "/v1/jobs":
			_ = json.NewEncoder(w).Encode(f.list)

		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/v1/job/"):
			id := strings.TrimPrefix(r.URL.Path, "/v1/job/")
			namespace := r.URL.Query().Get("namespace")
			if namespace == "" {
				namespace = "default"
			}
			f.deleted = append(f.deleted, namespace+"/"+id)
			_, _ = w.Write([]byte(`{"EvalID":"e1"}`))

		default:
			http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)

	return srv
}

func TestApplyJobs(t *testing.T) {
	fake := &fakeJobAPI{}
	client := testClient(t, newFakeJobAPI(t, fake).URL)

	fs := memfs.New()
	for _, name := range []string{"bad.hcl", "good.hcl"} {
		if err := util.WriteFile(fs, "jobs/"+name, []byte("job \""+strings.TrimSuffix(name, ".hcl")+"\" {}"), 0644); err != nil {
			t.Fatal(err)
		}
	}

	desired, err := applyJobs(client, fs, "jobs/*.hcl")
	if err != nil {
		t.Fatalf("applyJobs: %v", err)
	}
	if !reflect.DeepEqual(desired, map[string]struct{}{"default/good": {}}) {
		t.Fatalf("desired = %v", desired)
	}
	if len(fake.registered) != 1 {
		t.Fatalf("registered = %d, want 1", len(fake.registered))
	}
	if fake.registered[0].Meta["nomoperator"] != "op" {
		t.Fatalf("job marker = %v", fake.registered[0].Meta)
	}
}

func TestApplyJobsDuplicate(t *testing.T) {
	fake := &fakeJobAPI{}
	client := testClient(t, newFakeJobAPI(t, fake).URL)

	fs := memfs.New()
	for _, name := range []string{"a.hcl", "b.hcl"} {
		if err := util.WriteFile(fs, "jobs/"+name, []byte("job \"dup\" {}"), 0644); err != nil {
			t.Fatal(err)
		}
	}

	desired, err := applyJobs(client, fs, "jobs/*.hcl")
	if err != nil {
		t.Fatalf("applyJobs: %v", err)
	}
	if len(desired) != 1 || len(fake.registered) != 1 {
		t.Fatalf("duplicate applied: desired=%v registered=%d", desired, len(fake.registered))
	}
}

func TestPruneJobs(t *testing.T) {
	fake := &fakeJobAPI{
		list: []*nc.JobListStub{
			{Name: "gone", Namespace: "default", Meta: map[string]string{"nomoperator": "op"}},
			{Name: "keep", Namespace: "default", Meta: map[string]string{"nomoperator": "op"}},
			{Name: "foreign", Namespace: "default"},
		},
	}
	client := testClient(t, newFakeJobAPI(t, fake).URL)

	pruneJobs(client, map[string]struct{}{"default/keep": {}})

	if !reflect.DeepEqual(fake.deleted, []string{"default/gone"}) {
		t.Fatalf("deleted = %v, want [default/gone]", fake.deleted)
	}
}
