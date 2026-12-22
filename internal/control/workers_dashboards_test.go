package control

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestWorkerMetricsDashboard(t *testing.T) {
	s, _, base := workerTestServer(t)

	r := request(s, http.MethodGet, base+"/metrics", "krun_cli_viewer", "")
	if r.Code != http.StatusOK || strings.TrimSpace(r.Body.String()) != "{}" {
		t.Fatalf("unconfigured metrics: %d %s", r.Code, r.Body.String())
	}

	if err := json.Unmarshal([]byte(`{"worker_metrics":{"grafana_url":"https://charts.example.com/grafana/","dashboard_uid":"custom-dashboard"}}`), &s.Config); err != nil {
		t.Fatal(err)
	}
	r = request(s, http.MethodGet, base+"/metrics", "krun_cli_viewer", "")
	var body struct {
		DashboardURL string `json:"dashboard_url"`
	}
	if r.Code != http.StatusOK || json.Unmarshal(r.Body.Bytes(), &body) != nil {
		t.Fatalf("metrics: %d %s", r.Code, r.Body.String())
	}
	dashboard, err := url.Parse(body.DashboardURL)
	if err != nil || dashboard.Host != "charts.example.com" || dashboard.Path != "/grafana/d/custom-dashboard" ||
		dashboard.Query().Get("var-organization") != workerTestWS || dashboard.Query().Get("var-worker") != "svc-a" {
		t.Fatalf("unexpected dashboard: %q (%v)", body.DashboardURL, err)
	}
	if !strings.Contains(s.consoleContentSecurityPolicy(), "frame-src 'self' https://charts.example.com;") {
		t.Fatal(s.consoleContentSecurityPolicy())
	}

	r = request(s, http.MethodGet, strings.Replace(base, "/org-a/", "/org-b/", 1)+"/metrics", "krun_cli_viewer", "")
	if r.Code != http.StatusForbidden && r.Code != http.StatusNotFound {
		t.Fatalf("cross-organization request: %d %s", r.Code, r.Body.String())
	}
}

func TestWorkerLogsDashboard(t *testing.T) {
	s, _, base := workerTestServer(t)

	r := request(s, http.MethodGet, base+"/logs", "krun_cli_viewer", "")
	if r.Code != http.StatusOK || strings.TrimSpace(r.Body.String()) != "{}" {
		t.Fatalf("unconfigured logs: %d %s", r.Code, r.Body.String())
	}

	raw := `{"worker_metrics":{"grafana_url":"https://metrics.example.com","dashboard_uid":"metrics"},"worker_logs":{"grafana_url":"https://logs.example.com/grafana/","dashboard_uid":"worker-logs"}}`
	if err := json.Unmarshal([]byte(raw), &s.Config); err != nil {
		t.Fatal(err)
	}
	r = request(s, http.MethodGet, base+"/logs", "krun_cli_viewer", "")
	var body struct {
		DashboardURL string `json:"dashboard_url"`
	}
	if r.Code != http.StatusOK || json.Unmarshal(r.Body.Bytes(), &body) != nil {
		t.Fatalf("logs: %d %s", r.Code, r.Body.String())
	}
	dashboard, err := url.Parse(body.DashboardURL)
	if err != nil || dashboard.Host != "logs.example.com" || dashboard.Path != "/grafana/d/worker-logs" ||
		dashboard.Query().Get("var-organization") != workerTestWS || dashboard.Query().Get("var-worker") != "svc-a" {
		t.Fatalf("unexpected logs dashboard: %q (%v)", body.DashboardURL, err)
	}
	if !strings.Contains(s.consoleContentSecurityPolicy(), "frame-src 'self' https://metrics.example.com https://logs.example.com;") {
		t.Fatal(s.consoleContentSecurityPolicy())
	}
	r = request(s, http.MethodGet, strings.Replace(base, "/org-a/", "/org-b/", 1)+"/logs", "krun_cli_viewer", "")
	if r.Code != http.StatusForbidden && r.Code != http.StatusNotFound {
		t.Fatalf("cross-organization request: %d %s", r.Code, r.Body.String())
	}
}

func TestWorkerDashboardRejectsWrongWorkspace(t *testing.T) {
	s, _, base := workerTestServer(t)
	other := newWorkerWorkspace(t, s, "org-a")
	wrong := strings.Replace(base, workerTestWS, other, 1)
	for _, path := range []string{"/metrics", "/logs"} {
		mustWorkspaceRequest(t, s, http.MethodGet, wrong+path, "krun_cli_admin", "", http.StatusNotFound, nil)
	}
}
