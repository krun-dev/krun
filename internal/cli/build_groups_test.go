package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

func TestBuildGroups(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/api/v1/orgs/team/workspaces/ws/workers/site/overview" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{
  "builds":[{"id":"new","state":"succeeded","artifact_id":"same"},
  {"id":"failed","state":"failed"},{"id":"old","state":"succeeded","artifact_id":"same"},{"id":"running","state":"building"}],
  "versions":{"v1":{"artifact_id":"same","environment":"production"},"v2":{"artifact_id":"same","environment":"production"}},
  "environments":[{"environment":{"name":"production","enabled":true,"version_id":"v1","confirmed_version_id":"v1","candidate_version":"v2","candidate_weight":12500},
  "history":[{"version_id":"v1"},{"version_id":"v1"}]}]}`)
	}))
	defer server.Close()
	var out bytes.Buffer
	c := Client{Profile: Profile{Endpoint: server.URL}, Out: &out, Err: io.Discard}
	args := []string{"groups", "--org", "team", "--workspace", "ws", "--worker", "site", "--env", "production"}
	if err := c.build(context.Background(), args); err != nil {
		t.Fatal(err)
	}
	var result struct {
		Items   []buildGroup        `json:"items"`
		Traffic []versionPercentage `json:"traffic"`
	}
	if err := json.Unmarshal(out.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	expected := []buildGroup{
		{Artifact: "same", Builds: []string{"new", "old"}, Versions: []string{"v1", "v2"}},
		{Builds: []string{"failed"}, Versions: []string{}},
		{Builds: []string{"running"}, Versions: []string{}},
	}
	if !reflect.DeepEqual(result.Items, expected) || !reflect.DeepEqual(result.Traffic, []versionPercentage{{"v1", 87.5}, {"v2", 12.5}}) {
		t.Fatal(out.String())
	}
}

func TestHistoryPageFlags(t *testing.T) {
	for _, tc := range []struct {
		args []string
		path string
	}{
		{[]string{"build", "list"}, "/builds"},
		{[]string{"workers", "environments", "history", "--env", "production"}, "/environments/production/history"},
		{[]string{"workers", "configurations", "list", "--env", "production"}, "/environments/production/configurations"},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != "GET" || r.URL.Path != "/api/v1/orgs/team/workers/site"+tc.path ||
				(r.URL.RawQuery != "after=cursor&limit=10&q=a%2Bb" && r.URL.RawQuery != "page=3&per_page=20") {
				t.Errorf("unexpected %s %s", r.Method, r.URL)
			}
			io.WriteString(w, `{"items":[],"next_after":"next"}`)
		}))
		var out bytes.Buffer
		c := Client{Profile: Profile{Endpoint: server.URL}, Out: &out, Err: io.Discard}
		args := append(tc.args[1:], "--org", "team", "--worker", "site", "--limit", "10", "--after", "cursor", "--q", "a+b")
		run := c.workers
		if tc.args[0] == "build" {
			run = c.build
		}
		err := run(t.Context(), args)
		defer server.Close()
		var result struct {
			Next string `json:"next_after"`
		}
		if err != nil || json.Unmarshal(out.Bytes(), &result) != nil || result.Next != "next" {
			t.Fatalf("%s: %v %s", tc.path, err, out.String())
		}
		args = append(tc.args[1:], "--org", "team", "--worker", "site", "--page", "3", "--per-page", "20")
		if err := run(t.Context(), args); err != nil {
			t.Fatal(err)
		}
		if err := run(t.Context(), append(args, "--limit", "10")); err == nil {
			t.Fatal("mixed pagination accepted")
		}
	}
}
