package cli

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestWorkerSiteBarCommands(t *testing.T) {
	for _, action := range []string{"get", "disable", "enable"} {
		t.Run(action, func(t *testing.T) {
			writes := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/v1/orgs/team/workers/hello/site-bar" {
					t.Errorf("path: %s", r.URL)
				}
				if r.Method == "PUT" {
					writes++
					var in struct {
						Enabled  *bool `json:"enabled"`
						Expected int   `json:"expected_revision"`
					}
					if json.NewDecoder(r.Body).Decode(&in) != nil || in.Enabled == nil || *in.Enabled != (action == "enable") || in.Expected != 3 {
						t.Error("invalid change")
					}
				}
				_, _ = io.WriteString(w, `{"enabled":true,"revision":3}`)
			}))
			client := Client{Profile: Profile{Endpoint: server.URL}, Out: io.Discard, Err: io.Discard}
			err := client.workers(t.Context(), []string{"site-bar", action, "--org", "team", "--worker", "hello"})
			server.Close()
			if err != nil || writes != map[bool]int{true: 0, false: 1}[action == "get"] {
				t.Fatalf("%v writes=%d", err, writes)
			}
		})
	}
}
