package cli

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestWorkerDashboardCommands(t *testing.T) {
	for _, action := range []string{"metrics", "logs"} {
		t.Run(action, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.EscapedPath() != "/api/v1/orgs/team/workers/worker-a/"+action {
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.EscapedPath())
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"dashboard_url":"https://grafana.example.com/d/example"}`)
			}))
			defer server.Close()

			client := Client{Profile: Profile{Endpoint: server.URL}, Out: io.Discard, Err: io.Discard}
			if err := client.workers(t.Context(), []string{action, "--org", "team", "--worker", "worker-a"}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestWorkerLogEntriesCommand(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		from, fromErr := time.Parse(time.RFC3339Nano, query.Get("from"))
		to, toErr := time.Parse(time.RFC3339Nano, query.Get("to"))
		if r.Method != http.MethodGet || r.URL.EscapedPath() != "/api/v1/orgs/team/workers/worker-a/environments/preview/log-entries" ||
			query.Get("level") != "error" || query.Get("limit") != "20" || fromErr != nil || toErr != nil || to.Sub(from) != 15*time.Minute {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL)
		}
		_, _ = io.WriteString(w, `{"enabled":true,"entries":[]}`)
	}))
	defer server.Close()
	client := Client{Profile: Profile{Endpoint: server.URL}, Out: io.Discard, Err: io.Discard}
	if err := client.workers(t.Context(), []string{"log-entries", "--org", "team", "--worker", "worker-a", "--environment", "preview", "--minutes", "15", "--level", "error", "--limit", "20"}); err != nil {
		t.Fatal(err)
	}
}
