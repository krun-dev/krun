package control

import (
	"net/http"
	"net/http/httptest"
	"testing"

	appconfig "github.com/krun-dev/krun/internal/config"
)

func TestParseServerRole(t *testing.T) {
	cases := []struct {
		in      string
		want    ServerRole
		wantErr bool
	}{
		{in: "", want: RoleAll},
		{in: "all", want: RoleAll},
		{in: " ALL ", want: RoleAll},
		{in: "api", want: RoleAPI},
		{in: "API", want: RoleAPI},
		{in: "runtime", want: RoleRuntime},
		{in: "Runtime", want: RoleRuntime},
		{in: "worker", wantErr: true},
		{in: "controller", wantErr: true},
	}
	for _, tc := range cases {
		got, err := ParseServerRole(tc.in)
		if tc.wantErr {
			if err == nil {
				t.Fatalf("ParseServerRole(%q) expected error, got %q", tc.in, got)
			}
			continue
		}
		if err != nil {
			t.Fatalf("ParseServerRole(%q) unexpected error: %v", tc.in, err)
		}
		if got != tc.want {
			t.Fatalf("ParseServerRole(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestValidateServerRole(t *testing.T) {
	base := appconfig.Config{
		Listen:         "0.0.0.0:9000",
		InternalListen: "0.0.0.0:9001",
		Workers:        &appconfig.WorkersConfig{},
	}
	enableWorkerSecrets(base.Workers)
	if err := validateServerRole(base, RoleAll); err != nil {
		t.Fatalf("RoleAll unexpected error: %v", err)
	}
	if err := validateServerRole(base, RoleAPI); err != nil {
		t.Fatalf("RoleAPI unexpected error: %v", err)
	}
	if err := validateServerRole(base, RoleRuntime); err != nil {
		t.Fatalf("RoleRuntime unexpected error: %v", err)
	}

	merged := base
	merged.MergedDeployment = true
	if err := validateServerRole(merged, RoleAPI); err == nil {
		t.Fatal("expected RoleAPI with merged_deployment to fail")
	}

	noWorkers := base
	noWorkers.Workers = nil
	if err := validateServerRole(noWorkers, RoleRuntime); err == nil {
		t.Fatal("expected RoleRuntime without workers config to fail")
	}

	noKey := base
	noKey.Workers = &appconfig.WorkersConfig{}
	if err := validateServerRole(noKey, RoleAll); err == nil {
		t.Fatal("expected RoleAll without Worker secret encryption to fail")
	}
	noInternal := base
	noInternal.InternalListen = ""
	if err := validateServerRole(noInternal, RoleRuntime); err == nil {
		t.Fatal("expected RoleRuntime without internal_listen to fail")
	}
}

func TestBuildHTTPServersByRole(t *testing.T) {
	c := appconfig.Config{
		Listen:         "0.0.0.0:9000",
		InternalListen: "0.0.0.0:9001",
		Workers:        &appconfig.WorkersConfig{},
	}
	s := &Server{Config: c}

	all := buildHTTPServers(s, c, RoleAll)
	if len(all) != 2 || all[0].Addr != "0.0.0.0:9000" || all[1].Addr != "0.0.0.0:9001" {
		t.Fatalf("RoleAll servers = %v, want [9000, 9001]", addrs(all))
	}

	apiOnly := buildHTTPServers(s, c, RoleAPI)
	if len(apiOnly) != 1 || apiOnly[0].Addr != "0.0.0.0:9000" {
		t.Fatalf("RoleAPI servers = %v, want [9000]", addrs(apiOnly))
	}

	runtimeOnly := buildHTTPServers(s, c, RoleRuntime)
	if len(runtimeOnly) != 1 || runtimeOnly[0].Addr != "0.0.0.0:9001" {
		t.Fatalf("RoleRuntime servers = %v, want [9001]", addrs(runtimeOnly))
	}
}

func TestInternalHealthzEndpoints(t *testing.T) {
	s, _ := testServer(t)
	for _, path := range []string{"/healthz", "/api/internal/healthz"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		s.serveInternal(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200 (body=%s)", path, rec.Code, rec.Body.String())
		}
	}
}

func addrs(servers []*http.Server) []string {
	out := make([]string, len(servers))
	for i, srv := range servers {
		out[i] = srv.Addr
	}
	return out
}
