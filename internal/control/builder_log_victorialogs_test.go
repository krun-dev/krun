package control

import (
	"bytes"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/krun-dev/krun/internal/adapters/buildlog"
	appconfig "github.com/krun-dev/krun/internal/config"
	workerapp "github.com/krun-dev/krun/internal/workers"
)

// Run against a disposable VictoriaLogs instance with KRUN_TEST_VICTORIALOGS_URL.
func TestBuilderWritesDirectlyToVictoriaLogs(t *testing.T) {
	backend := os.Getenv("KRUN_TEST_VICTORIALOGS_URL")
	if backend == "" {
		t.Skip("set KRUN_TEST_VICTORIALOGS_URL to a dedicated VictoriaLogs test instance")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	ingestURL, err := url.JoinPath(backend, "insert/jsonline")
	if err != nil {
		t.Fatal(err)
	}

	s, store, base := workerTestServer(t)
	const signingKey = "synthetic-builder-log-signing-key-32"
	s.Config.Workers.BuilderLogs = &appconfig.BuilderLogsConfig{
		IngestURL: ingestURL, QueryURL: backend, SigningKey: signingKey,
	}
	s.Config.Workers.BuilderMode = "kubernetes"
	s.workers = &workerapp.Controller{Config: s.Config.Workers}
	build := seedWorkerBuild(t, s, store, base)
	if !strings.HasPrefix(build.Job, buildlog.DirectJobPrefix) {
		t.Fatalf("expected a direct-ingest job, got %q", build.Job)
	}

	tmp := t.TempDir()
	wrapper, err := os.ReadFile(filepath.Join("..", "..", "workers", "builder", "build-with-logs.mjs"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "build-with-logs.mjs"), wrapper, 0600); err != nil {
		t.Fatal(err)
	}
	const fixture = `
	if (Object.keys(process.env).some((key) => key.startsWith("KRUN_BUILD_LOG_"))) {
		throw new Error("builder subprocess inherited log credentials");
	}
	console.log(process.env.KRUN_BUILD_PHASE + " output");
	console.error("fixture URL: https://example.invalid/?X-Amz-Signature=redact-this");
	`
	if err := os.WriteFile(filepath.Join(tmp, "build-worker.mjs"), []byte(fixture), 0600); err != nil {
		t.Fatal(err)
	}
	for i, phase := range []string{"build", "pack"} {
		phaseID := fmt.Sprint(i)
		command := exec.CommandContext(t.Context(), node, filepath.Join(tmp, "build-with-logs.mjs"))
		command.Env = append(os.Environ(),
			"KRUN_BUILD_PHASE="+phase,
			"KRUN_BUILD_LOG_URL="+ingestURL,
			"KRUN_BUILD_LOG_ORGANIZATION="+build.Organization,
			"KRUN_BUILD_LOG_WORKER="+build.Worker,
			"KRUN_BUILD_LOG_BUILD="+build.ID,
			"KRUN_BUILD_LOG_PHASE="+phaseID,
			"KRUN_BUILD_LOG_ROW_KEY="+buildlog.RowKey(signingKey, build, phaseID),
		)
		if output, err := command.CombinedOutput(); err != nil || !bytes.Contains(output, []byte(phase+" output")) {
			t.Fatalf("Builder wrapper did not forward %s: %v %s", phase, err, output)
		}
	}

	forged := fmt.Sprintf(`{"component":"worker-build","organization":%q,"worker":%q,"build_id":%q,"phase":"0","sequence":"0000000000000002","stream":"stdout","_msg":"forged output"}`+"\n", build.Organization, build.Worker, build.ID)
	res, err := http.Post(ingestURL, "application/stream+json", strings.NewReader(forged))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("fixture write returned %d", res.StatusCode)
	}

	path := base + "/builds/" + build.ID + "/logs?inline=true"
	for deadline := time.Now().Add(5 * time.Second); ; {
		response := request(s, http.MethodGet, path, "krun_cli_admin", "")
		text := response.Body.String()
		if response.Code == 200 && strings.Contains(text, "build output") && strings.Contains(text, "pack output") {
			if strings.Contains(text, "forged output") || strings.Contains(text, "redact-this") ||
				strings.Count(text, "[signed URL redacted]") != 2 {
				t.Fatalf("unexpected build output: %s", text)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("build output unavailable: %d %s", response.Code, text)
		}
		time.Sleep(100 * time.Millisecond)
	}
	cfPath := cfPrefix + "/accounts/" + workerTestWS + "/builds/builds/" + build.ID + "/logs"
	response := request(s, http.MethodGet, cfPath, "krun_cli_admin", "")
	if text := response.Body.String(); response.Code != 200 || !strings.Contains(text, "pack output") || strings.Contains(text, "forged output") {
		t.Fatalf("unexpected Cloudflare build output: %d %s", response.Code, text)
	}
}
