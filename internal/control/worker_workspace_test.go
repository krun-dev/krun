package control

import (
	"net/http"
	"strings"
	"testing"

	"github.com/krun-dev/krun/internal/domain"
)

func newWorkerWorkspace(t *testing.T, s *Server, org string) string {
	t.Helper()
	var ws domain.Workspace
	mustWorkspaceRequest(t, s, http.MethodPost, "/api/v1/orgs/"+org+"/workspaces", "krun_cli_admin", `{"name":"Worker tests"}`, http.StatusCreated, &ws)
	return ws.ID
}

func TestNewWorkerRequiresWorkspace(t *testing.T) {
	s, _ := testServer(t)
	s.Config.Workers = testWorkersConfig()
	s.routes()
	const admin = "krun_cli_admin"
	const native = "/api/v1/orgs/org-a/workers"
	const cf = cfPrefix + "/accounts/org-a/workers/workers"
	var decision struct {
		Allowed bool   `json:"allowed"`
		Reason  string `json:"reason"`
	}
	mustWorkspaceRequest(t, s, http.MethodPost, "/api/v1/authz/check", admin, `{"action":"worker.create","resource_kind":"organization","resource_id":"org-a"}`, 200, &decision)
	if decision.Allowed || decision.Reason != "WORKSPACE_REQUIRED" {
		t.Fatalf("unexpected decision: %+v", decision)
	}
	for _, path := range []string{native, cf} {
		r := request(s, http.MethodPost, path, admin, `{"name":"unscoped"}`)
		if r.Code != http.StatusForbidden || !strings.Contains(r.Body.String(), "workspace") {
			t.Fatalf("unscoped create %s: %d %s", path, r.Code, r.Body)
		}
		if path == native && !strings.Contains(r.Body.String(), "WORKSPACE_REQUIRED") {
			t.Fatalf("missing error code: %s", r.Body)
		}
		mustWorkspaceRequest(t, s, http.MethodGet, native+"/unscoped", admin, "", 404, nil)
	}
	// An existing organization script cannot be read, updated or republished.
	mustWorkspaceRequest(t, s, http.MethodGet, native+"/svc-a", admin, "", 404, nil)
	mustWorkspaceRequest(t, s, http.MethodPost, native+"/svc-a/environments/production/deployments", admin, `{"version_id":"v1","idempotency_key":"blocked"}`, 403, nil)
	mustWorkspaceRequest(t, s, http.MethodPost, cf, admin, `{"name":"svc-a"}`, 403, nil)
	mustWorkspaceRequest(t, s, http.MethodPost, cf, "", `{"name":"svc-a"}`, 401, nil)
	ws := newWorkerWorkspace(t, s, "org-a")
	mustWorkspaceRequest(t, s, http.MethodPost, native, admin, `{"name":"no-fallback"}`, 403, nil)
	mustWorkspaceRequest(t, s, http.MethodPost, "/api/v1/orgs/org-b/workspaces/"+ws+"/workers", admin, `{"name":"wrong-org"}`, 404, nil)
	var worker Resource
	mustWorkspaceRequest(t, s, http.MethodPost, "/api/v1/orgs/org-a/workspaces/"+ws+"/workers", admin, `{"name":"unscoped"}`, 201, &worker)
	if worker.Workspace != ws {
		t.Fatalf("wrong workspace %q", worker.Workspace)
	}
}
