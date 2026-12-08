package cli

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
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
