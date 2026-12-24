package cli

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestPlatformCommands(t *testing.T) {
	for _, tc := range []struct {
		args []string
		url  string
	}{
		{[]string{"workers", "--limit", "20", "--after", "2026-12-01T00:00:00Z~wrk1"}, "/api/v1/system/inventory/workers?after=2026-12-01T00%3A00%3A00Z~wrk1&limit=20"},
		{[]string{"activity", "--status", "failed", "--category", "build"}, "/api/v1/system/reports/activity?category=build&status=failed"},
		{[]string{"api-keys", "--status", "active"}, "/api/v1/system/inventory/api-keys?status=active"},
		{[]string{"bucket-usage", "--org", "org-a", "--workspace", "ws-a", "--id", "bkt-a"}, "/api/v1/orgs/org-a/workspaces/ws-a/buckets/bkt-a/objects?limit=200&summary=true"},
	} {
		t.Run(tc.args[0], func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.URL.RequestURI() != tc.url {
					t.Error(r.Method, r.URL)
				}
				_, _ = io.WriteString(w, "{}")
			}))
			defer server.Close()
			c := Client{Profile: Profile{Endpoint: server.URL}, Out: io.Discard, Err: io.Discard}
			if err := c.platform(t.Context(), tc.args); err != nil {
				t.Fatal(err)
			}
		})
	}
}
