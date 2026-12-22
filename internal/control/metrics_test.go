package control

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestControlMetricsAndProbes(t *testing.T) {
	s, _ := testServer(t)

	for _, path := range []string{"/api/livez", "/api/readyz", "/api/healthz"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200 (body=%s)", path, rec.Code, rec.Body.String())
		}
	}

	for _, path := range []string{"/livez", "/readyz", "/api/internal/livez", "/api/internal/readyz"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		s.serveInternal(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("internal GET %s status = %d, want 200 (body=%s)", path, rec.Code, rec.Body.String())
		}
	}

	for _, path := range []string{"/metrics", "/api/internal/metrics"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		s.serveInternal(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", path, rec.Code)
		}
		body := rec.Body.String()
		for _, want := range []string{
			"krun_control_ready 1",
			"krun_control_db_pool_connections{state=\"max\"}",
			"krun_control_http_requests_total{listener=\"public\",status_class=\"2xx\"} 3",
			"krun_control_http_requests_in_flight{listener=\"public\"} 0",
		} {
			if !strings.Contains(body, want) {
				t.Fatalf("GET %s missing %q in:\n%s", path, want, body)
			}
		}
	}

	s.BeginShutdown()

	liveRec := httptest.NewRecorder()
	s.ServeHTTP(liveRec, httptest.NewRequest(http.MethodGet, "/api/livez", nil))
	if liveRec.Code != http.StatusOK {
		t.Fatalf("GET /api/livez during shutdown = %d, want 200", liveRec.Code)
	}

	readyRec := httptest.NewRecorder()
	s.ServeHTTP(readyRec, httptest.NewRequest(http.MethodGet, "/api/readyz", nil))
	if readyRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("GET /api/readyz during shutdown = %d, want 503", readyRec.Code)
	}

	metricsRec := httptest.NewRecorder()
	s.serveInternal(metricsRec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if !strings.Contains(metricsRec.Body.String(), "krun_control_ready 0") {
		t.Fatalf("expected krun_control_ready 0 during shutdown, got:\n%s", metricsRec.Body.String())
	}
}
