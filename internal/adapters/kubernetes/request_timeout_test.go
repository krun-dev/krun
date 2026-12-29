package kubernetes

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/krun-dev/krun/internal/config"
)

func TestExistingWorkerRouteReceivesRequestTimeout(t *testing.T) {
	var patch map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{"spec": map[string]any{
				"parentRefs": []any{map[string]any{"name": "gateway", "namespace": "gateway-system", "sectionName": "http"}},
				"hostnames":  []string{"worker.example.com"},
				"rules": []any{map[string]any{
					"backendRefs": []any{map[string]any{"name": "runtime", "port": 8081}},
					"filters":     []any{map[string]any{"requestHeaderModifier": map[string]any{"remove": []string{"x-krun-route"}}}},
				}},
			}})
		case http.MethodPatch:
			if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
				t.Error(err)
			}
		default:
			t.Errorf("unexpected method %s", r.Method)
		}
	}))
	defer server.Close()

	client := Client{Base: server.URL, Namespace: "workers", Client: server.Client(), requestTimeoutSeconds: 300}
	gateway := config.WorkerGateway{Name: "gateway", Namespace: "gateway-system", Section: "http"}
	if _, err := client.EnsureRoute(t.Context(), "worker", "runtime", gateway, []string{"worker.example.com"}); err != nil {
		t.Fatal(err)
	}
	if patch == nil {
		t.Fatal("existing route without timeout was not patched")
	}
	rules := patch["spec"].(map[string]any)["rules"].([]any)
	timeouts := rules[0].(map[string]any)["timeouts"].(map[string]any)
	if timeouts["request"] != "300s" {
		t.Fatalf("unexpected timeout: %v", timeouts)
	}
}

func TestGatewayPreservesAccessCredentialInputs(t *testing.T) {
	removed := workerIngressRemovals()
	for _, name := range []string{"cf-access-token", "cf-access-client-id", "cf-access-client-secret", "cookie"} {
		if slices.Contains(removed, name) {
			t.Errorf("Supervisor cannot authenticate %s", name)
		}
	}
	for _, name := range []string{
		"x-forwarded-host", "forwarded",
		"cf-access-jwt-assertion", "x-krun-access-sub", "x-krun-access-private", "x-krun-access-snapshot",
	} {
		if !slices.Contains(removed, name) {
			t.Errorf("missing gateway removal %s", name)
		}
	}
	if slices.Contains(removed, "x-forwarded-proto") {
		t.Errorf("x-forwarded-proto must be overwritten via set, not listed in remove")
	}
	for _, tc := range []struct {
		scheme string
		want   string
	}{
		{"", "https"},
		{"https", "https"},
		{"http", "http"},
	} {
		mod := workerIngressHeaderModifier(config.WorkerGateway{Scheme: tc.scheme}, "")
		set := mod["set"].([]any)
		if len(set) != 1 || set[0].(map[string]string)["name"] != "x-forwarded-proto" || set[0].(map[string]string)["value"] != tc.want {
			t.Errorf("scheme %q: unexpected set %#v", tc.scheme, set)
		}
	}
}
