package control

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	workerapp "github.com/krun-dev/krun/internal/workers"
)

func TestWorkspaceVersionOverrideAuthorization(t *testing.T) {
	s, store, _ := workerTestServer(t)
	version := seedPublishedWorker(t, store)
	ctx := t.Context()
	cfg := s.Config.Workers
	controller := &workerapp.Controller{Config: cfg, Service: s.workerApplication(nil)}
	if _, err := controller.PublishRuntimeResources(ctx); err != nil {
		t.Fatal(err)
	}
	pool := cfg.RuntimePools[0]
	const host = "svc-a.workers.test"
	_, route, err := s.runtimeApplication().OverrideRoute(ctx, host, pool.ID)
	if err != nil || len(route.Routes) != 1 || route.Routes[0].Version != version.ID {
		t.Fatalf("expected production version %s, got %+v: %v", version.ID, route.Routes, err)
	}
	for _, test := range []struct {
		token   string
		version string
		want    int
	}{
		{"krun_cli_viewer", version.ID, http.StatusForbidden},
		{"krun_cli_admin", "unrelated", http.StatusForbidden},
		{"krun_cli_admin", version.ID, http.StatusOK},
	} {
		body := fmt.Sprintf(`{"host":%q,"credential":"Bearer %s","version":%q}`, host, test.token, test.version)
		req := httptest.NewRequest(http.MethodPost, "/api/internal/workers/version-overrides/authorize", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+pool.RuntimeToken)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Runtime-Pool", pool.ID)
		out := httptest.NewRecorder()
		s.serveInternal(out, req)
		if out.Code != test.want {
			t.Fatalf("override for %s version %s: got %d, want %d: %s", test.token, test.version, out.Code, test.want, out.Body)
		}
	}
}
