package control

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestWorkerLogHistoryUsesAuthorizedEnvironment(t *testing.T) {
	s, _, base := workerTestServer(t)
	previewPath := base + "/environments/fix-demo/log-entries"
	disabled := request(s, http.MethodGet, previewPath, "krun_cli_viewer", "")
	if disabled.Code != http.StatusOK || !strings.Contains(disabled.Body.String(), `"enabled":false`) {
		t.Fatal(disabled.Code, disabled.Body.String())
	}
	var requests atomic.Int32
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != http.MethodPost || r.URL.Path != "/select/logsql/query" || r.ParseForm() != nil {
			t.Error("unexpected VictoriaLogs request", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		want := `component:="worker-business" AND organization:="` + workerTestWS + `" AND worker:="svc-a" AND environment:="fix-demo" AND level:="error" | fields _time, _msg, level, version, stack`
		if r.Form.Get("query") != want || r.Form.Get("limit") != "1" || r.Form.Get("start") != "2026-12-05T12:00:00Z" || r.Form.Get("end") != "2026-12-05T13:00:00Z" {
			t.Errorf("unexpected log query: %v", r.Form)
		}
		fmt.Fprintln(w, `{"_time":"2026-12-05T12:30:00Z","_msg":"verification log","kind":"exception","level":"error","stack":"Error: verification"}`)
	}))
	defer backend.Close()
	s.Config.Workers.WorkerLogQueryURL = backend.URL

	issue := request(s, http.MethodPost, "/api/v1/orgs/org-a/workspaces/"+workerTestWS+"/api-keys", "krun_cli_admin", `{
		"name":"preview log viewer","expires_in":3600,"policy":{"schema_version":1,"statements":[{
			"effect":"allow","actions":["worker.read"],
			"resource":{"kind":"worker","ids":["svc-a"]},
			"conditions":{"environments":["fix-demo"]}
		}]}
	}`)
	var token struct{ Key string }
	if issue.Code != http.StatusCreated || json.Unmarshal(issue.Body.Bytes(), &token) != nil || token.Key == "" {
		t.Fatal(issue.Code, issue.Body.String())
	}
	denied := request(s, http.MethodGet, base+"/environments/production/log-entries", token.Key, "")
	if denied.Code != http.StatusForbidden || requests.Load() != 0 {
		t.Fatal(denied.Code, denied.Body.String(), requests.Load())
	}
	invalid := request(s, http.MethodGet, previewPath+"?limit=201", token.Key, "")
	if invalid.Code != http.StatusUnprocessableEntity || requests.Load() != 0 {
		t.Fatal(invalid.Code, invalid.Body.String(), requests.Load())
	}
	response := request(s, http.MethodGet, previewPath+"?level=error&limit=1&from=2026-12-05T12:00:00Z&to=2026-12-05T13:00:00Z&query=*&organization=org-b", token.Key, "")
	if response.Code != http.StatusOK || response.Header().Get("Cache-Control") != "private, no-store" ||
		!strings.Contains(response.Body.String(), `"_msg":"verification log"`) || requests.Load() != 1 {
		t.Fatal(response.Code, response.Body.String(), requests.Load())
	}
}
