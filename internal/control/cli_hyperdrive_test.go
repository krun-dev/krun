package control

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	kruncli "github.com/krun-dev/krun/internal/cli"
)

func TestCLIHyperdriveBindings(t *testing.T) {
	s, _, _ := cfTestServer(t)
	enableWorkerSecrets(s.Config.Workers)
	configs := cfPrefix + "/accounts/" + workerTestWS + "/hyperdrive/configs"
	created := request(s, http.MethodPost, configs, "krun_cli_admin", `{
		"name":"orders",
		"origin":{"scheme":"postgresql","host":"orders.example.test","port":5432,"database":"orders","user":"app","password":"fixture-password"}
	}`)
	var config struct{ Result struct{ ID string } }
	if err := json.Unmarshal(created.Body.Bytes(), &config); err != nil || config.Result.ID == "" {
		t.Fatalf("create Hyperdrive: %d %s", created.Code, created.Body)
	}
	id := config.Result.ID
	server := httptest.NewServer(s)
	defer server.Close()
	t.Setenv("KRUN_ENDPOINT", server.URL)
	t.Setenv("KRUN_TOKEN", "krun_cli_admin")
	dir := t.TempDir()
	run := func(args ...string) map[string]string {
		t.Helper()
		args = append(args, "--profile", filepath.Join(dir, "profile.yaml"), "--no-update-check",
			"--org", "org-a", "--workspace", workerTestWS, "--worker", "svc-a")
		var out strings.Builder
		if err := kruncli.Run(t.Context(), args, strings.NewReader(""), &out, io.Discard); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		var result struct {
			Bindings map[string]string `json:"hyperdrive_bindings"`
		}
		if err := json.Unmarshal([]byte(out.String()), &result); err != nil {
			t.Fatal(err)
		}
		return result.Bindings
	}
	file := func(name, content string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	env := file("db.yaml", "DB: \""+id+"\"\n")
	snapshot := file("snapshot.json", `{"ORDERS":"`+id+`"}`)
	const flag = "--hyperdrive-bindings-file"
	if got := run("workers", "environments", "update", "--env", "production", flag, env); got["DB"] != id {
		t.Fatalf("environment bindings: %v", got)
	}
	if got := run("workers", "configurations", "create", "--env", "production", "--name", "orders", flag, snapshot); len(got) != 1 || got["ORDERS"] != id {
		t.Fatalf("snapshot did not replace bindings: %v", got)
	}
	if got := run("workers", "configurations", "create", "--env", "production", "--name", "inherited"); got["DB"] != id {
		t.Fatalf("omitting the flag did not preserve DB: %v", got)
	}
	if got := run("workers", "previews-base", "update", flag, env); got["DB"] != id {
		t.Fatalf("preview defaults: %v", got)
	}
	if got := run("workers", "environments", "update", "--env", "production", flag, file("clear.json", "{}")); len(got) != 0 {
		t.Fatalf("expected no bindings: %v", got)
	}
}
