package control

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	authapp "github.com/krun-dev/krun/internal/auth"
	appconfig "github.com/krun-dev/krun/internal/config"
	workerapp "github.com/krun-dev/krun/internal/workers"
)

func TestCloudflareBuildLogPaginationAndIsolation(t *testing.T) {
	s, store, base := workerTestServer(t)
	var buildID string
	logs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.FormValue("query")
		if !strings.Contains(query, `organization:="org-a" AND worker:="svc-a" AND build_id:="`+buildID+`"`) {
			t.Errorf("query must use the authorized build scope: %s", query)
		}
		start, end := 0, 129
		if strings.Contains(query, "sequence:>127") {
			start, end = 128, 129
		}
		for i := start; i < end; i++ {
			fmt.Fprintf(w, "{\"_time\":\"2026-01-01T00:00:00Z\",\"phase\":\"0\",\"sequence\":\"%016d\",\"_msg\":\"line %d\"}\n", i, i)
		}
	}))
	defer logs.Close()
	s.Config.Workers.BuilderMode = "kubernetes"
	s.Config.Workers.BuilderLogs = &appconfig.BuilderLogsConfig{QueryURL: logs.URL}
	s.workers = &workerapp.Controller{Config: s.Config.Workers}

	b := seedWorkerBuild(t, s, store, base)
	buildID = b.ID
	path := cfPrefix + "/accounts/org-a/builds/builds/" + buildID + "/logs"

	fromCF := func(cursor string) (string, [][2]any) {
		t.Helper()
		response := request(s, http.MethodGet, path+cursor, "krun_cli_admin", "")
		var out struct {
			Success bool
			Result  struct {
				Cursor string   `json:"cursor"`
				Lines  [][2]any `json:"lines"`
			}
		}
		if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &out) != nil || !out.Success {
			t.Fatalf("Cloudflare envelope: %d %s", response.Code, response.Body)
		}
		return out.Result.Cursor, out.Result.Lines
	}
	cursor, lines := fromCF("")
	if cursor == "" || len(lines) != 128 || lines[0] != ([2]any{float64(1767225600), "line 0"}) || lines[127][1] != "line 127" {
		t.Fatalf("unexpected first page: %q, %v", cursor, lines)
	}
	cursor, lines = fromCF("?cursor=" + cursor)
	if cursor != "" || len(lines) != 1 || lines[0][1] != "line 128" {
		t.Fatalf("unexpected second page: %q, %v", cursor, lines)
	}
	for _, tc := range []struct {
		path, token string
		code        int
	}{
		{path, "", http.StatusUnauthorized},
		{strings.Replace(path, "/org-a/", "/org-b/", 1), "krun_cli_admin", http.StatusNotFound},
		{path + "?cursor=invalid", "krun_cli_admin", http.StatusUnprocessableEntity},
	} {
		if response := request(s, http.MethodGet, tc.path, tc.token, ""); response.Code != tc.code {
			t.Fatalf("expected %d, got %d %s", tc.code, response.Code, response.Body)
		}
	}
	response := request(s, http.MethodGet, base+"/builds/"+b.ID+"/logs?inline=true", "krun_cli_admin", "")
	if response.Code != 200 || !strings.Contains(response.Body.String(), "line 128") {
		t.Fatalf("native inline log: %d %s", response.Code, response.Body)
	}

	insertTestSession(t, store, "oauth-browser", Session{User: "viewer", CSRF: "oauth-csrf", Created: now()})
	login := func(scope string) string {
		t.Helper()
		form := oauthCodeTest(t, s, authapp.OAuthCloudflareClient, scope+" offline_access")
		return oauthDecodeTest(t, oauthFormTest(s, oauthPrefix+"/token", form)).Access
	}
	token := login("workers_builds:read")
	if response := request(s, http.MethodGet, path, token, ""); response.Code != http.StatusOK ||
		!strings.Contains(response.Body.String(), "line 0") {
		t.Fatalf("build log OAuth scope: %d %s", response.Code, response.Body)
	}
	if response := request(s, http.MethodGet, path, login("user:read"), ""); response.Code != http.StatusForbidden {
		t.Fatalf("missing build log scope: %d %s", response.Code, response.Body)
	}
	if response := request(s, http.MethodGet, cfPrefix+"/accounts/org-a/workers/scripts/svc-a/versions", token, ""); response.Code != http.StatusForbidden {
		t.Fatalf("unexpected Worker version access with build log scope: %d %s", response.Code, response.Body)
	}
	if err := store.Update(t.Context(), PartitionIAM, func(st *State) error {
		assignment := st.Assignments["viewer"]
		assignment.Conditions = Conditions{Environments: []string{"fix-demo"}}
		st.Assignments[assignment.ID] = assignment
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if response := request(s, http.MethodGet, path, token, ""); response.Code != http.StatusForbidden {
		t.Fatalf("build log scope bypassed the user's environment permission: %d %s", response.Code, response.Body)
	}
}
