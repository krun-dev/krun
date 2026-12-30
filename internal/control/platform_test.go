package control

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/krun-dev/krun/internal/domain"
)

func TestPlatformReports(t *testing.T) {
	s, store := testServer(t)
	const root = "/api/v1/system/"
	const admin = "krun_cli_admin"
	for _, report := range strings.Fields("overview info people spaces domains hyperdrive instances activity cleanup risks providers transfers usage search") {
		t.Run(report, func(t *testing.T) {
			path := root + "reports/" + report + "?limit=1"
			for token, want := range map[string]int{"": 401, "krun_cli_viewer": 403, admin: 200} {
				w := request(s, "GET", path, token, "")
				if w.Code != want || !json.Valid(w.Body.Bytes()) {
					t.Fatalf("%s: %d %s", report, w.Code, w.Body.String())
				}
				if strings.Contains(w.Body.String(), "ciphertext") {
					t.Fatal("unsafe projection")
				}
			}
		})
	}
	seedAuditPages(t, store)
	page := getAuditPage(t, s, root+"audit?organization=org-b&decision=deny&resource=svc-b", admin)
	if page.Total != 1 {
		t.Fatal(page.Total)
	}
	page = getAuditPage(t, s, "/api/v1/orgs/org-a/audit?organization=org-b", admin)
	if page.Total != 0 {
		t.Fatal("filter escaped scope")
	}
	const body = `{"workers":1,"buckets":1,"active_builds":1,"artifact_bytes":100,"revision":0}`
	const check = `{"user_id":"viewer","resource_kind":"organization","resource_id":"org-a","action":"organization.read"}`
	for _, tc := range []struct{ path, method, body string }{{"limits/org-a", "PUT", body}, {"diagnose", "POST", check}} {
		for token, want := range map[string]int{"krun_cli_viewer": 403, admin: 200} {
			w := request(s, tc.method, root+tc.path, token, tc.body)
			if w.Code != want {
				t.Fatalf("%s: %d %s", tc.path, w.Code, w.Body.String())
			}
		}
	}
	if w := request(s, http.MethodPut, root+"limits/org-a", admin, body); w.Code != 409 {
		t.Fatal(w.Code)
	}
}
func TestPlatformWorkerLimit(t *testing.T) {
	s, _ := testServer(t)
	s.Config.Workers = testWorkersConfig()
	s.routes()
	const admin = "krun_cli_admin"
	ws := newWorkerWorkspace(t, s, "org-a")
	mustWorkspaceRequest(t, s, "PUT", "/api/v1/system/limits/org-a", admin, `{"workers":2,"buckets":0,"active_builds":0,"artifact_bytes":0,"revision":0}`, 200, nil)
	var wg sync.WaitGroup
	codes := make(chan int, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w := request(s, "POST", "/api/v1/orgs/org-a/workspaces/"+ws+"/workers", admin, fmt.Sprintf(`{"name":"new-%d"}`, i))
			if w.Code == http.StatusConflict && !strings.Contains(w.Body.String(), "ORGANIZATION_LIMIT") {
				t.Errorf("unexpected conflict: %s", w.Body.String())
			}
			codes <- w.Code
		}()
	}
	wg.Wait()
	a, b := <-codes, <-codes
	if !(a == 201 && b == 409 || a == 409 && b == 201) {
		t.Fatalf("unexpected admissions %d %d", a, b)
	}
}

func TestPlatformCapacityAcrossWorkspaces(t *testing.T) {
	s, store := testServer(t)
	const admin = "krun_cli_admin"
	ws := newWorkerWorkspace(t, s, "org-a")
	mustWorkspaceRequest(t, s, "PUT", "/api/v1/system/limits/org-a", admin, `{"workers":0,"buckets":1,"active_builds":1,"artifact_bytes":30,"revision":0}`, 200, nil)
	ctx := t.Context()
	if _, err := postgresTestPool(store).Exec(ctx, `INSERT INTO krun_workers(worker_id,org_id) VALUES ('quota-svc',$1)`, ws); err != nil {
		t.Fatal(err)
	}
	if err := store.Update(ctx, PartitionWorkers, func(st *State) error {
		st.Workers.Buckets["bucket-a"] = domain.WorkerBucket{ID: "bucket-a", Organization: "org-a", Name: "images", Store: "private-store", Revision: 1, Created: now()}
		st.Workers.Builds["quota-build"] = WorkerBuild{ID: "quota-build", Organization: ws, Worker: "quota-svc", State: "queued", Environment: "production", Created: now()}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	blocked := func(err error) {
		t.Helper()
		if e, ok := err.(*APIError); !ok || e.Code != "ORGANIZATION_LIMIT" {
			t.Fatalf("expected organization quota, got %v", err)
		}
	}
	blocked(store.Update(ctx, PartitionWorkers, func(st *State) error {
		st.Workers.Buckets["bucket-b"] = domain.WorkerBucket{ID: "bucket-b", Organization: ws, Name: "archive", Store: "private-store", Revision: 1, Created: now()}
		return nil
	}))
	blocked(store.StartUploadedBuild(ctx, WorkerBuild{ID: "second-build", Organization: ws, Worker: "quota-svc"}, domain.WorkerActor{}))
	blocked(store.ReserveBuildArtifact(ctx, "quota-build", "replica", &domain.WorkerArtifact{Organization: ws, ID: "quota-bundle", Size: 31}, "previous"))
	for _, test := range []struct{ path, contains string }{
		{"usage?q=org-a", `"active_builds":1`},
		{"activity?category=build&status=queued", "quota-build"},
		{"activity?category=release", `"items":[]`},
		{"activity?from=2099-01-01T00:00:00Z", `"items":[]`},
	} {
		w := request(s, "GET", "/api/v1/system/reports/"+test.path, admin, "")
		if w.Code != 200 || !strings.Contains(strings.ReplaceAll(w.Body.String(), " ", ""), test.contains) {
			t.Fatal(test.path, w.Code, w.Body.String())
		}
	}
}
