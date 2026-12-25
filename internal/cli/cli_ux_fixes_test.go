package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFlagOrderAndR2Unification(t *testing.T) {
	for _, args := range [][]string{
		{"--org", "team", "r2", "bucket", "create", "photo-wall"},
		{"r2", "bucket", "create", "--org", "team", "photo-wall"},
		{"r2", "bucket", "create", "photo-wall", "--org", "team"},
	} {
		t.Run(strings.Join(args, "_"), func(t *testing.T) {
			var gotMethod, gotPath, gotBody string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				gotMethod, gotPath, gotBody = r.Method, r.URL.Path, strings.TrimSpace(string(raw))
				io.WriteString(w, `{"success":true,"result":{"id":"bkt-123","name":"photo-wall"}}`)
			}))
			defer server.Close()
			t.Setenv("KRUN_TOKEN", "krun_cli_admin")
			t.Setenv("KRUN_ENDPOINT", server.URL)
			var out bytes.Buffer
			err := Run(t.Context(), append(args, "--profile", filepath.Join(t.TempDir(), "p.yaml"), "--no-update-check"), strings.NewReader(""), &out, io.Discard)
			if err != nil {
				t.Fatalf("Run failed: %v", err)
			}
			if gotMethod != http.MethodPost || gotPath != "/api/v1/cloudflare/client/v4/accounts/team/r2/buckets" || gotBody != `{"name":"photo-wall"}` {
				t.Fatalf("unexpected request: %s %s %s", gotMethod, gotPath, gotBody)
			}
			if !strings.Contains(out.String(), `"id": "bkt-123"`) {
				t.Fatalf("expected id in output, got: %s", out.String())
			}
		})
	}
}

func TestR2BucketDeleteAndObjectListPositional(t *testing.T) {
	var patchedBody string
	var listPath string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/orgs/team/buckets":
			io.WriteString(w, `{"items":[{"id":"bkt-123","name":"photo-wall","enabled":true,"revision":4}]}`)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/orgs/team/buckets/bkt-123":
			io.WriteString(w, `{"id":"bkt-123","name":"photo-wall","enabled":true,"revision":4}`)
		case r.Method == http.MethodPatch && r.URL.Path == "/api/v1/orgs/team/buckets/bkt-123":
			raw, _ := io.ReadAll(r.Body)
			patchedBody = strings.TrimSpace(string(raw))
			io.WriteString(w, `{"id":"bkt-123","name":"photo-wall","enabled":false,"revision":5}`)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/orgs/team/buckets/bkt-123/objects":
			listPath = r.URL.Path
			io.WriteString(w, `{"objects":[]}`)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	t.Setenv("KRUN_TOKEN", "krun_cli_admin")
	t.Setenv("KRUN_ENDPOINT", server.URL)
	profile := filepath.Join(t.TempDir(), "p.yaml")

	var out bytes.Buffer
	if err := Run(t.Context(), []string{"r2", "bucket", "delete", "photo-wall", "--org", "team", "--profile", profile, "--no-update-check"}, strings.NewReader(""), &out, io.Discard); err != nil {
		t.Fatalf("r2 bucket delete failed: %v", err)
	}
	if patchedBody != `{"enabled":false,"revision":4}` {
		t.Fatalf("unexpected patch body: %s", patchedBody)
	}

	out.Reset()
	if err := Run(t.Context(), []string{"r2", "object", "list", "photo-wall", "--org", "team", "--profile", profile, "--no-update-check"}, strings.NewReader(""), &out, io.Discard); err != nil {
		t.Fatalf("r2 object list positional failed: %v", err)
	}
	if listPath != "/api/v1/orgs/team/buckets/bkt-123/objects" {
		t.Fatalf("unexpected list path: %s", listPath)
	}
}

func TestWorkersLogEntriesEnvAndEnvironmentAlias(t *testing.T) {
	for _, flagName := range []string{"--env", "--environment"} {
		t.Run(flagName, func(t *testing.T) {
			var gotPath string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotPath = r.URL.Path
				io.WriteString(w, `{"enabled":true,"entries":[]}`)
			}))
			defer server.Close()
			t.Setenv("KRUN_TOKEN", "krun_cli_admin")
			t.Setenv("KRUN_ENDPOINT", server.URL)
			var out bytes.Buffer
			err := Run(t.Context(), []string{
				"workers", "log-entries", "--org", "team", "--worker", "w-1", flagName, "staging",
				"--profile", filepath.Join(t.TempDir(), "p.yaml"), "--no-update-check",
			}, strings.NewReader(""), &out, io.Discard)
			if err != nil {
				t.Fatalf("log-entries with %s failed: %v", flagName, err)
			}
			if gotPath != "/api/v1/orgs/team/workers/w-1/environments/staging/log-entries" {
				t.Fatalf("unexpected path: %s", gotPath)
			}
		})
	}
}

func TestHyperdriveCommands(t *testing.T) {
	var createdBody map[string]any
	var deletedPath string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/orgs/team/workspaces/ws-1":
			io.WriteString(w, `{}`)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/cloudflare/client/v4/accounts/ws-1/hyperdrive/configs":
			_ = json.NewDecoder(r.Body).Decode(&createdBody)
			io.WriteString(w, `{"success":true,"result":{"id":"0123456789abcdef0123456789abcdef","name":"pg-main"}}`)
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/cloudflare/client/v4/accounts/ws-1/hyperdrive/configs/0123456789abcdef0123456789abcdef":
			deletedPath = r.URL.Path
			io.WriteString(w, `{"success":true,"result":null}`)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	t.Setenv("KRUN_TOKEN", "krun_cli_admin")
	t.Setenv("KRUN_ENDPOINT", server.URL)
	profile := filepath.Join(t.TempDir(), "p.yaml")

	var out bytes.Buffer
	err := Run(t.Context(), []string{
		"hyperdrive", "create", "pg-main", "--org", "team", "--workspace", "ws-1",
		"--connection-string", "postgres://alice:secret@db.example.com:5433/appdb",
		"--profile", profile, "--no-update-check",
	}, strings.NewReader(""), &out, io.Discard)
	if err != nil {
		t.Fatalf("hyperdrive create failed: %v", err)
	}
	origin, _ := createdBody["origin"].(map[string]any)
	if createdBody["name"] != "pg-main" || origin["scheme"] != "postgresql" || origin["host"] != "db.example.com" || origin["port"] != float64(5433) || origin["database"] != "appdb" || origin["user"] != "alice" || origin["password"] != "secret" {
		t.Fatalf("unexpected hyperdrive payload: %#v", createdBody)
	}

	out.Reset()
	err = Run(t.Context(), []string{
		"hyperdrive", "delete", "0123456789abcdef0123456789abcdef", "--org", "team", "--workspace", "ws-1",
		"--profile", profile, "--no-update-check",
	}, strings.NewReader(""), &out, io.Discard)
	if err != nil {
		t.Fatalf("hyperdrive delete failed: %v", err)
	}
	if deletedPath == "" || !strings.Contains(out.String(), `"deleted": true`) {
		t.Fatalf("unexpected delete output: %s", out.String())
	}
}

func TestWorkspaceKeysCreateFlexibleAndRevokeOutput(t *testing.T) {
	var payloads []map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/orgs/team/workspaces/ws-1/api-keys":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			payloads = append(payloads, body)
			io.WriteString(w, `{"id":"key-1","key":"krun_key_secret"}`)
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/orgs/team/workspaces/ws-1/api-keys/key-1":
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	t.Setenv("KRUN_TOKEN", "krun_cli_admin")
	t.Setenv("KRUN_ENDPOINT", server.URL)
	dir := t.TempDir()
	profile := filepath.Join(dir, "p.yaml")

	// 1. --file with string duration expires_in: "24h"
	keyFile := filepath.Join(dir, "key.yaml")
	if err := os.WriteFile(keyFile, []byte("name: ci-bot\nexpires_in: 24h\npolicy:\n  schema_version: 1\n  statements: []\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := Run(t.Context(), []string{"workspace-keys", "create", "--org", "team", "--workspace", "ws-1", "--file", keyFile, "--profile", profile, "--no-update-check"}, strings.NewReader(""), &out, io.Discard); err != nil {
		t.Fatalf("workspace-keys create --file failed: %v", err)
	}

	// 2. --name + --policy + --expires without --file
	policyFile := filepath.Join(dir, "policy.yaml")
	if err := os.WriteFile(policyFile, []byte("schema_version: 1\nstatements: []\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Run(t.Context(), []string{"workspace-keys", "create", "--org", "team", "--workspace", "ws-1", "--name", "deploy-bot", "--expires", "2h", "--policy", policyFile, "--profile", profile, "--no-update-check"}, strings.NewReader(""), &out, io.Discard); err != nil {
		t.Fatalf("workspace-keys create --policy failed: %v", err)
	}
	if len(payloads) != 2 || payloads[0]["expires_in"] != float64(86400) || payloads[1]["expires_in"] != float64(7200) || payloads[1]["name"] != "deploy-bot" {
		t.Fatalf("unexpected workspace-keys payloads: %#v", payloads)
	}

	// 3. revoke outputs JSON object instead of null
	out.Reset()
	if err := Run(t.Context(), []string{"workspace-keys", "revoke", "--org", "team", "--workspace", "ws-1", "--id", "key-1", "--profile", profile, "--no-update-check"}, strings.NewReader(""), &out, io.Discard); err != nil {
		t.Fatalf("workspace-keys revoke failed: %v", err)
	}
	if !strings.Contains(out.String(), `"id": "key-1"`) || !strings.Contains(out.String(), `"revoked": true`) {
		t.Fatalf("expected revoke confirmation JSON, got: %s", out.String())
	}
}

func TestVersionsUploadLocalPath(t *testing.T) {
	projectDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(projectDir, "wrangler.jsonc"), []byte(`{"name":"demo","main":"index.js","compatibility_date":"2026-09-28"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projectDir, "index.js"), []byte(`export default { fetch() { return new Response("ok"); } };`), 0600); err != nil {
		t.Fatal(err)
	}

	var uploadedLocal, createdVersion bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/orgs/team/workers/w-1/environments/production/local-builds":
			uploadedLocal = true
			io.WriteString(w, `{"build":{"id":"bld-local-1","state":"succeeded"}}`)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/orgs/team/workers/w-1/builds/bld-local-1":
			io.WriteString(w, `{"id":"bld-local-1","state":"succeeded"}`)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/orgs/team/workers/w-1/environments/production/versions":
			createdVersion = true
			io.WriteString(w, `{"id":"ver-1","build_id":"bld-local-1"}`)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	t.Setenv("KRUN_TOKEN", "krun_cli_admin")
	t.Setenv("KRUN_ENDPOINT", server.URL)
	var out bytes.Buffer
	err := Run(t.Context(), []string{
		"versions", "upload", "--org", "team", "--worker", "w-1", "--env", "production", "--path", projectDir,
		"--profile", filepath.Join(t.TempDir(), "p.yaml"), "--no-update-check",
	}, strings.NewReader(""), &out, io.Discard)
	if err != nil {
		t.Fatalf("versions upload --path failed: %v", err)
	}
	if !uploadedLocal || !createdVersion || !strings.Contains(out.String(), `"id": "ver-1"`) {
		t.Fatalf("expected local build + version upload, got uploaded=%v version=%v out=%s", uploadedLocal, createdVersion, out.String())
	}
}

func TestEnvironmentsUpdateWarnsOnRemovedR2Bindings(t *testing.T) {
	bindingsFile := filepath.Join(t.TempDir(), "r2.json")
	if err := os.WriteFile(bindingsFile, []byte(`{"KEEP":"bucket-a"}`), 0600); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/orgs/team/workers/w-1/environments":
			io.WriteString(w, `{"items":[{"name":"production","configuration_revision":2,"r2_buckets":{"KEEP":{"bucket_name":"bucket-a"},"OLD_BUCKET":{"bucket_name":"bucket-b"}}}]}`)
		case r.Method == http.MethodPatch && r.URL.Path == "/api/v1/orgs/team/workers/w-1/environments/production":
			io.WriteString(w, `{"name":"production","configuration_revision":3}`)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	t.Setenv("KRUN_TOKEN", "krun_cli_admin")
	t.Setenv("KRUN_ENDPOINT", server.URL)
	var out, errOut bytes.Buffer
	err := Run(t.Context(), []string{
		"workers", "environments", "update", "--org", "team", "--worker", "w-1", "--env", "production",
		"--r2-bindings-file", bindingsFile,
		"--profile", filepath.Join(t.TempDir(), "p.yaml"), "--no-update-check",
	}, strings.NewReader(""), &out, &errOut)
	if err != nil {
		t.Fatalf("environments update failed: %v", err)
	}
	if !strings.Contains(errOut.String(), "OLD_BUCKET") {
		t.Fatalf("expected warning about removed R2 binding OLD_BUCKET, got stderr: %s", errOut.String())
	}
}

func TestWorkersGetDeleteAcceptWorkerAlias(t *testing.T) {
	var seen []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.Path)
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/orgs/team/workers/orders":
			io.WriteString(w, `{"id":"orders"}`)
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/cloudflare/client/v4/accounts/team/workers/workers/orders":
			io.WriteString(w, `{"success":true,"result":{}}`)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	t.Setenv("KRUN_TOKEN", "krun_cli_admin")
	t.Setenv("KRUN_ENDPOINT", server.URL)
	profile := filepath.Join(t.TempDir(), "p.yaml")

	for _, args := range [][]string{
		{"workers", "get", "--org", "team", "--worker", "orders", "--profile", profile, "--no-update-check"},
		{"workers", "delete", "--org", "team", "--worker", "orders", "--profile", profile, "--no-update-check"},
	} {
		var out bytes.Buffer
		if err := Run(t.Context(), args, strings.NewReader(""), &out, io.Discard); err != nil {
			t.Fatalf("%v failed: %v", args, err)
		}
	}
	if len(seen) != 2 {
		t.Fatalf("expected 2 requests, got %v", seen)
	}

	var out bytes.Buffer
	err := Run(t.Context(), []string{
		"workers", "delete", "--org", "team", "--id", "orders", "--worker", "other",
		"--profile", profile, "--no-update-check",
	}, strings.NewReader(""), &out, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "conflicting --id and --worker") {
		t.Fatalf("expected conflicting flag error, got %v", err)
	}
}
