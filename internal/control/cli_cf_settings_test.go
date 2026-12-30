package control

import (
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	kruncli "github.com/krun-dev/krun/internal/cli"
)

func cfTestCLI(t *testing.T, s *Server) func(...string) (string, error) {
	t.Helper()
	server := httptest.NewServer(s)
	t.Cleanup(server.Close)
	t.Setenv("KRUN_ENDPOINT", server.URL)
	t.Setenv("KRUN_TOKEN", "krun_cli_admin")
	profile := filepath.Join(t.TempDir(), "profile.yaml")
	return func(args ...string) (string, error) {
		var out strings.Builder
		args = append(args, "--profile", profile, "--no-update-check", "--org", "org-a", "--workspace", workerTestWS)
		err := kruncli.Run(t.Context(), args, strings.NewReader(""), &out, io.Discard)
		return out.String(), err
	}
}

func TestCLIWorkerScriptSettingsAndMySQL(t *testing.T) {
	s, _, _ := cfTestServer(t)
	enableWorkerSecrets(s.Config.Workers)
	run := cfTestCLI(t, s)
	file := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(file, []byte(`{"tags":["cli"],"observability":{"enabled":true,"head_sampling_rate":0.5}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := run("workers", "script-settings", "patch", "fixture", "--file", file); err != nil {
		t.Fatal(err)
	}
	out, err := run("workers", "script-settings", "get", "fixture")
	if err != nil || !strings.Contains(out, "0.5") || !strings.Contains(out, `"cli"`) {
		t.Fatal(err, out)
	}
	out, err = run("hyperdrive", "create", "mysql-test", "--connection-string", "mysql://test:fixture-password@db.example.test/orders")
	if err != nil || !strings.Contains(out, "3306") || !strings.Contains(out, `"mysql"`) || strings.Contains(out, "fixture-password") {
		t.Fatalf("unexpected MySQL create result: %v", err)
	}
}
