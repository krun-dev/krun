package workers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/krun-dev/krun/internal/adapters/kubernetes"
	appconfig "github.com/krun-dev/krun/internal/config"
)

type readyRoundTripFunc func(*http.Request) (*http.Response, error)

func (f readyRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestCheckServingCapabilitiesCachesReadyProbesAndEnforcesProtocols(t *testing.T) {
	var calls atomic.Int32
	client := &http.Client{
		Transport: readyRoundTripFunc(func(r *http.Request) (*http.Response, error) {
			rec := httptest.NewRecorder()
			if r.URL.Path != "/ready" {
				http.NotFound(rec, r)
				return rec.Result(), nil
			}
			calls.Add(1)
			_ = json.NewEncoder(rec).Encode(map[string]any{
				"status":                   "ready",
				"role":                     "runtime",
				"pool":                     "pool-a",
				"pod_uid":                  "uid-1",
				"gradual_release_protocol": 1,
				"hyperdrive_protocol":      2,
			})
			return rec.Result(), nil
		}),
	}
	controller := &Controller{Http: client}
	pool := appconfig.WorkerRuntimePool{ID: "pool-a", ManagementToken: "tok"}
	pods := []kubernetes.WorkerPod{{Name: "pod-1", UID: "uid-1", IP: "10.0.0.1"}}
	cache := map[string]map[string]any{}

	gradual := runtimeCapability{protocolKey: "gradual_release_protocol", required: 1, waitingReason: "need gradual"}
	hyperdrive := runtimeCapability{protocolKey: "hyperdrive_protocol", required: 2, requireRole: "runtime", waitingReason: "need hyperdrive"}
	missing := runtimeCapability{protocolKey: "identity_protocol", required: 1, requireRole: "runtime", waitingReason: "need identity"}

	if reason, ok := controller.checkServingCapabilities(t.Context(), pool, pods, cache, gradual); !ok || reason != "" {
		t.Fatalf("gradual check failed: ok=%v reason=%q", ok, reason)
	}
	if reason, ok := controller.checkServingCapabilities(t.Context(), pool, pods, cache, hyperdrive); !ok || reason != "" {
		t.Fatalf("hyperdrive check failed: ok=%v reason=%q", ok, reason)
	}
	if calls.Load() != 1 {
		t.Fatalf("expected /ready cached across capability checks, got %d HTTP calls", calls.Load())
	}
	if reason, ok := controller.checkServingCapabilities(t.Context(), pool, pods, cache, missing); ok || reason != "need identity" {
		t.Fatalf("expected missing capability rejected with waitingReason, got ok=%v reason=%q", ok, reason)
	}
	if readyMatchesCapability(cache["uid-1"], "pool-a", "wrong-uid", hyperdrive) {
		t.Fatal("mismatched pod_uid must be rejected")
	}
	if readyMatchesCapability(cache["uid-1"], "pool-b", "uid-1", hyperdrive) {
		t.Fatal("mismatched pool must be rejected")
	}
}
