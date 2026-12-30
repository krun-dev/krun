package control

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	workerartifact "github.com/krun-dev/krun/internal/artifact"
	appconfig "github.com/krun-dev/krun/internal/config"
	"github.com/krun-dev/krun/internal/domain"
	workerapp "github.com/krun-dev/krun/internal/workers"
)

const workerTestWS = "ws-00000000000000000000000a"

func workerTestServer(t *testing.T) (*Server, *Store, string) {
	t.Helper()
	return workerTestServerWithRole(t, "viewer")
}

func workerTestServerWithRole(t *testing.T, role string) (*Server, *Store, string) {
	t.Helper()
	s, store := serverWithFixture(t, func(st *State) {
		workerFixture(st)
		key := memberKey(workerTestWS, "viewer")
		m := st.WorkspaceMembers[key]
		m.Role = role
		st.WorkspaceMembers[key] = m
	})
	s.Config.Workers = testWorkersConfig()
	s.routes()
	return prepareWorker(t, s, store)
}

func workerFixture(st *State) {
	st.Workspaces[workerTestWS] = domain.Workspace{ID: workerTestWS, Organization: "org-a", Name: "Tests", Revision: 1, OwnershipRevision: 1}
	st.WorkspaceMembers[memberKey(workerTestWS, "viewer")] = domain.WorkspaceMember{Workspace: workerTestWS, User: "viewer", Role: "viewer"}
	res := st.Resources["svc-a"]
	res.Workspace = workerTestWS
	st.Resources[res.ID] = res
}

func prepareWorker(t *testing.T, s *Server, store *Store) (*Server, *Store, string) {
	t.Helper()
	// A default preview so build/permission tests have a non-baseline target.
	if e := store.Update(context.Background(), PartitionAll, func(st *State) error {
		ws := s.worker(st, Target{ID: "svc-a", Organization: "org-a", Workspace: workerTestWS})
		ws.Environments["fix-demo"] = WorkerEnvironment{Name: "fix-demo", Enabled: true, Domains: []string{"internal"}, ConfigRevision: 1, Variables: map[string]any{}}
		st.Workers.Workers["svc-a"] = ws
		return nil
	}); e != nil {
		t.Fatal(e)
	}
	return s, store, "/api/v1/orgs/org-a/workspaces/" + workerTestWS + "/workers/svc-a"
}

func TestWorkerBuildPermissionScopeAndIdempotency(t *testing.T) {
	s, store, base := workerTestServer(t)
	payload := `{"environment":"fix-demo","entrypoint":"index.ts","files":{"index.ts":"export default {fetch(){return new Response('ok')}}"},"idempotency_key":"build-one"}`
	if r := request(s, "POST", base+"/builds", "krun_cli_viewer", payload); r.Code != 403 {
		t.Fatal(r.Code, r.Body.String())
	}
	first := request(s, "POST", base+"/builds", "krun_cli_admin", payload)
	if first.Code != 202 {
		t.Fatal(first.Code, first.Body.String())
	}
	var b WorkerBuild
	_ = json.Unmarshal(first.Body.Bytes(), &b)
	logs := request(s, "GET", base+"/builds/"+b.ID+"/logs", "krun_cli_admin", "")
	if logs.Code != 200 || logs.Header().Get("X-Log-Poll-Interval") != "10" {
		t.Fatalf("active build logs: status=%d header=%q body=%s", logs.Code, logs.Header().Get("X-Log-Poll-Interval"), logs.Body.String())
	}
	retry := request(s, "POST", base+"/builds", "krun_cli_admin", payload)
	var same WorkerBuild
	_ = json.Unmarshal(retry.Body.Bytes(), &same)
	if retry.Code != 200 || same.ID != b.ID {
		t.Fatal(retry.Code, retry.Body.String())
	}
	changed := strings.Replace(payload, "'ok'", "'different'", 1)
	if r := request(s, "POST", base+"/builds", "krun_cli_admin", changed); r.Code != 409 {
		t.Fatal(r.Code, r.Body.String())
	}
	r := request(s, "GET", base+"/builds/"+b.ID, "krun_cli_admin", "")
	if strings.Contains(r.Body.String(), "fetch()") || strings.Contains(r.Body.String(), "Files") || strings.Contains(r.Body.String(), "Actor") {
		t.Fatal("private source/identity leaked", r.Body.String())
	}
	if r := request(s, "GET", "/api/v1/orgs/org-b/workers/svc-b/builds/"+b.ID, "krun_cli_admin", ""); r.Code != 404 {
		t.Fatal(r.Code, r.Body.String())
	}
	private, found, err := store.WorkerBuildPrivate(t.Context(), b.ID)
	if err != nil || !found || len(private.Files) != 1 {
		t.Fatalf("queue/source not persisted: found=%v files=%d err=%v", found, len(private.Files), err)
	}
	if err := store.FinishBuild(context.Background(), b.ID, "failed", "test failure", "", ""); err != nil {
		t.Fatal(err)
	}
	final := request(s, "GET", base+"/builds/"+b.ID+"/logs", "krun_cli_admin", "")
	if final.Code != 200 || final.Header().Get("X-Log-Poll-Interval") != "" {
		t.Fatal("terminal log requested another poll", final.Code)
	}
	denied := request(s, "GET", base+"/builds/missing/logs", "krun_cli_admin", "")
	if denied.Code != 404 || denied.Header().Get("X-Log-Poll-Interval") != "" {
		t.Fatal("error response included a poll interval")
	}

}

func TestWorkerBuildUsesScopedJSONBodyLimit(t *testing.T) {
	s, _, base := workerTestServer(t)
	source := strings.Repeat("x", apiJSONBodyMax+1024)
	payload, err := json.Marshal(map[string]any{
		"environment":     "production",
		"entrypoint":      "index.js",
		"files":           map[string]string{"index.js": source},
		"idempotency_key": "large-inline-source",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(payload) <= apiJSONBodyMax {
		t.Fatalf("test payload did not exceed the default API limit: %d", len(payload))
	}
	response := request(s, "POST", base+"/builds", "krun_cli_admin", string(payload))
	if response.Code != http.StatusAccepted {
		t.Fatalf("scoped build body limit: %d %s", response.Code, response.Body.String())
	}

	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(strings.Repeat(" ", apiJSONBodyMax+1)))
	req.Header.Set("Content-Type", "application/json")
	var value map[string]any
	apiErr, ok := body(req, &value).(*APIError)
	if !ok || apiErr.Status != http.StatusRequestEntityTooLarge {
		t.Fatalf("default API body limit changed: %#v", apiErr)
	}
}

func TestWorkerPreviewLimitAndRevisionLifecycle(t *testing.T) {
	s, store, _ := workerTestServer(t)
	s.Config.Workers.PreviewLimit = 1
	previews := cfPrefix + "/accounts/" + workerTestWS + "/workers/workers/svc-a/previews"
	if r := request(s, "POST", previews, "krun_cli_admin", `{"name":"second"}`); r.Code != 409 {
		t.Fatalf("preview limit not enforced: %d %s", r.Code, r.Body.String())
	}
	if r := request(s, "DELETE", previews+"/fix-demo", "krun_cli_admin", ""); r.Code != 200 {
		t.Fatalf("delete preview: %d %s", r.Code, r.Body.String())
	}
	if r := request(s, "POST", previews, "krun_cli_admin", `{"name":"second"}`); r.Code != 200 {
		t.Fatalf("create replacement preview: %d %s", r.Code, r.Body.String())
	}
	if r := request(s, "POST", previews, "krun_cli_admin", `{"name":"third"}`); r.Code != 409 {
		t.Fatalf("replacement exceeded preview limit: %d %s", r.Code, r.Body.String())
	}
	if err := store.Update(context.Background(), PartitionWorkers, func(st *State) error {
		service := st.Workers.Workers["svc-a"]
		if service.PreviewRevision != 2 || previewCount(service.Environments) != 1 {
			t.Fatalf("preview lifecycle state: %+v", service)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestTerminalBuildRetentionDoesNotBlockNextBuild(t *testing.T) {
	s, store, base := workerTestServer(t)
	if err := store.Update(context.Background(), PartitionWorkers, func(st *State) error {
		for i := 0; i < workerBuildRetainPerWorker; i++ {
			id := fmt.Sprintf("old-%03d", i)
			st.Workers.Builds[id] = WorkerBuild{ID: id, Organization: workerTestWS, Worker: "svc-a", Environment: "production", State: "succeeded", Created: now()}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	payload := `{"environment":"production","entrypoint":"index.ts","files":{"index.ts":"export default {fetch(){return new Response('ok')}}"},"idempotency_key":"after-retention-cap"}`
	if response := request(s, "POST", base+"/builds", "krun_cli_admin", payload); response.Code != 202 {
		t.Fatalf("terminal build history permanently blocked a new build: %d %s", response.Code, response.Body.String())
	}
}

func TestWorkerOverviewAggregatesPollingState(t *testing.T) {
	s, store, base := workerTestServer(t)
	build := seedWorkerBuild(t, s, store, base)
	if err := store.Update(context.Background(), PartitionWorkers, func(st *State) error {
		version := WorkerVersion{ID: "rel-overview", Worker: "svc-a", Organization: workerTestWS, Environment: "production", Artifact: build.Artifact, ArchiveDigest: "archive", ModuleDigest: "module", Created: now()}
		st.Workers.Versions[version.ID] = version
		service := st.Workers.Workers["svc-a"]
		env := service.Environments["production"]
		env.Version, env.Confirmed = version.ID, version.ID
		service.Environments["production"] = env
		st.Workers.Workers[service.Worker] = service
		st.Workers.Histories["svc-a/production"] = []WorkerHistory{{Revision: 1, Version: version.ID, Operation: "op-overview", Kind: "publish", Time: now()}}
		st.Workers.Operations["op-overview"] = WorkerOperation{ID: "op-overview", Worker: "svc-a", Organization: workerTestWS, Environment: "production", State: "available", Version: version.ID, Created: now()}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	response := request(s, "GET", base+"/overview", "krun_cli_admin", "")
	if response.Code != 200 {
		t.Fatal(response.Code, response.Body.String())
	}
	var overview struct {
		Builds       []WorkerBuild                         `json:"builds"`
		Environments []workerapp.WorkerOverviewEnvironment `json:"environments"`
		Operations   []WorkerOperation                     `json:"operations"`
		Versions     map[string]WorkerVersion              `json:"versions"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &overview); err != nil {
		t.Fatal(err)
	}
	if len(overview.Builds) != 1 || len(overview.Environments) != 2 || len(overview.Operations) != 1 {
		t.Fatalf("unexpected overview: %+v", overview)
	}
	if overview.Versions["rel-overview"].Artifact != build.Artifact {
		t.Fatalf("history version missing from overview: %+v", overview.Versions)
	}
	if overview.Environments[0].Environment.Name != "production" || len(overview.Environments[0].History) != 1 || overview.Environments[0].CurrentVersion == nil {
		t.Fatalf("production overview incomplete: %+v", overview.Environments[0])
	}
}

func TestWorkerSourcesCannotEscapeOrOverridePlatformEntry(t *testing.T) {
	cases := []struct {
		entry string
		files map[string]string
	}{{"../evil.ts", map[string]string{"../evil.ts": "x"}}, {"/etc/passwd.js", map[string]string{"/etc/passwd.js": "x"}}, {"a/../index.ts", map[string]string{"a/../index.ts": "x"}}, {"__krun_entry__.mjs", map[string]string{"__krun_entry__.mjs": "x"}}, {"index.ts", map[string]string{"index.ts": strings.Repeat("x", workerartifact.WorkerSourceBytesMax+1)}}}
	for _, tc := range cases {
		if workerartifact.SourceValid(tc.entry, tc.files) == nil {
			t.Fatal("source accepted", tc.entry)
		}
	}
	if e := workerartifact.SourceValid("src/index.ts", map[string]string{"src/index.ts": "import './util'", "src/util.ts": "export const x=1"}); e != nil {
		t.Fatal(e)
	}
}

func seedWorkerBuild(t *testing.T, s *Server, store *Store, base string) WorkerBuild {
	r := request(s, "POST", base+"/builds", "krun_cli_admin", `{"environment":"production","entrypoint":"index.ts","files":{"index.ts":"export default {fetch(){return new Response('ok')}}"},"idempotency_key":"seed"}`)
	if r.Code != 202 {
		t.Fatal(r.Code, r.Body.String())
	}
	var b WorkerBuild
	_ = json.Unmarshal(r.Body.Bytes(), &b)
	b.Artifact = "a"
	b.State = "succeeded"
	if err := store.Update(t.Context(), PartitionWorkers, func(st *State) error {
		st.Workers.Artifacts[b.Artifact] = WorkerArtifact{ID: b.Artifact, Organization: workerTestWS, State: "finalized", ArchiveDigest: "archive", ModuleDigest: "module"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.FinishBuild(t.Context(), b.ID, b.State, "", b.Artifact, ""); err != nil {
		t.Fatal(err)
	}
	return b
}

func TestWorkerVersionQueuesImmutableConfigurationAndRejectsInvalidTarget(t *testing.T) {
	s, store, base := workerTestServer(t)
	b := seedWorkerBuild(t, s, store, base)
	publish := `{"build_id":"` + b.ID + `","expected_revision":0,"idempotency_key":"publish-one"}`
	if r := request(s, "POST", base+"/environments/missing-preview/deployments", "krun_cli_admin", publish); r.Code != 404 {
		t.Fatal(r.Code, r.Body.String())
	}
	first := request(s, "POST", base+"/environments/production/deployments", "krun_cli_admin", publish)
	if first.Code != 202 {
		t.Fatal(first.Code, first.Body.String())
	}
	var op WorkerOperation
	_ = json.Unmarshal(first.Body.Bytes(), &op)
	if r := request(s, "POST", base+"/environments/production/deployments", "krun_cli_admin", publish); r.Code != 200 {
		t.Fatal(r.Code, r.Body.String())
	}
	if r := request(s, "PATCH", base+"/environments/production", "krun_cli_admin", `{"expected_revision":1,"variables":{"VALUE":"new"}}`); r.Code != 409 {
		t.Fatal(r.Code, r.Body.String())
	}
	if r := request(s, "POST", base+"/environments/missing-preview/rollbacks", "krun_cli_admin", `{"version_id":"`+op.Version+`","expected_revision":0,"idempotency_key":"rollback-wrong-environment"}`); r.Code != 404 {
		t.Fatal(r.Code, r.Body.String())
	}
	_ = store.Update(context.Background(), PartitionAll, func(st *State) error {
		env := st.Workers.Workers["svc-a"].Environments["production"]
		if env.Revision != 0 || env.Version != "" {
			t.Fatal("enqueue committed a version")
		}
		d := st.Workers.Versions[op.Version]
		if d.Environment != "production" || d.ConfigRevision != 1 {
			t.Fatal(d)
		}
		return nil
	})
}

func TestWorkerActorKeyRevocationIsRechecked(t *testing.T) {
	s, store, base := workerTestServer(t)
	b := seedWorkerBuild(t, s, store, base)
	_ = b
	_ = store.Update(context.Background(), PartitionAll, func(st *State) error {
		user := st.Users["admin"]
		st.Keys["key"] = APIKey{ID: "key", Owner: user.ID, ScopeKind: "personal", Policy: Policy{Version: 1, Statements: []Statement{{Effect: "allow", Actions: []string{"build.start"}, Resource: Selector{Kind: "worker", Workspace: workerTestWS, IDs: []string{"svc-a"}}}}}}
		a := WorkerActor{User: user.ID, Key: "key", AuthVersion: user.AuthVersion}
		if s.workerAuthorizeActor(st, a, "svc-a", "fix-demo", "build.start") != nil {
			t.Fatal("valid key denied")
		}
		key := st.Keys["key"]
		key.Revoked = true
		st.Keys["key"] = key
		if s.workerAuthorizeActor(st, a, "svc-a", "fix-demo", "build.start") == nil {
			t.Fatal("revoked queued credential accepted")
		}
		return nil
	})
}

func TestWorkerRollbackCanRecoverACommittedVersion(t *testing.T) {
	s, store, base := workerTestServer(t)
	b := seedWorkerBuild(t, s, store, base)
	first := request(s, "POST", base+"/environments/production/deployments", "krun_cli_admin", `{"build_id":"`+b.ID+`","expected_revision":0,"idempotency_key":"first"}`)
	var op WorkerOperation
	_ = json.Unmarshal(first.Body.Bytes(), &op)
	_ = store.Update(context.Background(), PartitionAll, func(st *State) error {
		ws := st.Workers.Workers["svc-a"]
		env := ws.Environments["production"]
		env.Revision, env.Version, env.Confirmed = 2, op.Version, op.Version
		ws.Environments["production"] = env
		st.Workers.Workers["svc-a"] = ws
		st.Workers.Histories["svc-a/production"] = []WorkerHistory{{Revision: 1, Version: op.Version}}
		op.State = "committed"
		st.Workers.Operations[op.ID] = op
		return nil
	})
	if r := request(s, "POST", base+"/environments/production/rollbacks", "krun_cli_admin", `{"version_id":"missing","expected_revision":2,"idempotency_key":"bad"}`); r.Code != 404 {
		t.Fatal(r.Code, r.Body.String())
	}
	if r := request(s, "POST", base+"/environments/production/rollbacks", "krun_cli_admin", `{"version_id":"`+op.Version+`","expected_revision":2,"idempotency_key":"recover"}`); r.Code != 202 {
		t.Fatal(r.Code, r.Body.String())
	}
	_ = store.Update(context.Background(), PartitionAll, func(st *State) error {
		if st.Workers.Operations[op.ID].State != "committed" || st.Workers.Workers["svc-a"].Environments["production"].Revision != 2 {
			t.Fatal("rollback enqueue changed the active version before validation")
		}
		return nil
	})
}

// A committed operation is durable even before every runtime Pod has acked.
// It must not block the next publish; the newer commit supersedes convergence.
func TestCommittedVersionDoesNotBlockNewPublish(t *testing.T) {
	s, store, base := workerTestServer(t)
	b := seedWorkerBuild(t, s, store, base)
	first := request(s, "POST", base+"/environments/production/deployments", "krun_cli_admin", `{"build_id":"`+b.ID+`","expected_revision":0,"idempotency_key":"first-committed"}`)
	if first.Code != 202 {
		t.Fatal(first.Code, first.Body.String())
	}
	var op WorkerOperation
	_ = json.Unmarshal(first.Body.Bytes(), &op)
	_ = store.Update(context.Background(), PartitionAll, func(st *State) error {
		ws := st.Workers.Workers["svc-a"]
		env := ws.Environments["production"]
		env.Revision, env.Version = 2, op.Version
		ws.Environments["production"] = env
		st.Workers.Workers["svc-a"] = ws
		op.State = "committed"
		st.Workers.Operations[op.ID] = op
		return nil
	})
	next := request(s, "POST", base+"/environments/production/deployments", "krun_cli_admin", `{"build_id":"`+b.ID+`","expected_revision":2,"idempotency_key":"after-committed"}`)
	if next.Code != 202 {
		t.Fatal(next.Code, next.Body.String())
	}
}

func TestWorkerEnvironmentScopedKeyCanReadCollections(t *testing.T) {
	s, store, base := workerTestServer(t)
	seedWorkerBuild(t, s, store, base)
	r := request(s, "POST", "/api/v1/orgs/org-a/workspaces/"+workerTestWS+"/api-keys", "krun_cli_admin", `{"name":"test only","expires_in":3600,"policy":{"schema_version":1,"statements":[{"effect":"allow","actions":["worker.read","worker.version.read"],"resource":{"kind":"worker","ids":["svc-a"]},"conditions":{"environments":["fix-demo"]}}]}}`)
	if r.Code != 201 {
		t.Fatal(r.Code, r.Body.String())
	}
	var issued struct{ Key string }
	_ = json.Unmarshal(r.Body.Bytes(), &issued)
	envs := request(s, "GET", base+"/environments", issued.Key, "")
	if envs.Code != 200 || strings.Contains(envs.Body.String(), "production") || !strings.Contains(envs.Body.String(), `"fix-demo"`) {
		t.Fatal(envs.Code, envs.Body.String())
	}
	preview := request(s, "POST", base+"/builds", "krun_cli_admin", `{"environment":"fix-demo","entrypoint":"index.ts","files":{"index.ts":"export default {fetch(){return new Response('preview')}}"},"idempotency_key":"scoped-preview"}`)
	if preview.Code != 202 {
		t.Fatal(preview.Code, preview.Body.String())
	}
	builds := request(s, "GET", base+"/builds", issued.Key, "")
	if builds.Code != 200 || !strings.Contains(builds.Body.String(), `"environment":"fix-demo"`) || strings.Contains(builds.Body.String(), `"environment":"production"`) {
		t.Fatal(builds.Code, builds.Body.String())
	}
	var visible WorkerBuild
	if err := json.Unmarshal(preview.Body.Bytes(), &visible); err != nil {
		t.Fatal(err)
	}
	paged := request(s, "GET", base+"/builds?environment=fix-demo&per_page=1", issued.Key, "")
	if paged.Code != 200 || !strings.Contains(paged.Body.String(), visible.ID) || !strings.Contains(paged.Body.String(), `"total_count":1`) {
		t.Fatalf("unexpected scoped page %d %s", paged.Code, paged.Body)
	}
	for _, path := range []string{"/builds?environment=production&page=1", "/environments/production/history?page=1", "/environments/production/configurations?page=1"} {
		if denied := request(s, "GET", base+path, issued.Key, ""); denied.Code != 403 {
			t.Errorf("production %s: %d", path, denied.Code)
		}
	}
	cfPath := cfPrefix + "/accounts/" + workerTestWS + "/builds/workers/svc-a/builds?per_page=1"
	cf := request(s, "GET", cfPath, issued.Key, "")
	if cf.Code != 200 || !strings.Contains(cf.Body.String(), visible.ID) || !strings.Contains(cf.Body.String(), `"total_count":1`) {
		t.Fatalf("expected just the authorized preview build: %d %s", cf.Code, cf.Body)
	}
	if r := request(s, "GET", base+"/artifacts/a", issued.Key, ""); r.Code != 404 {
		t.Fatal(r.Code, r.Body.String())
	}
}

func workerArchive(t *testing.T, names []string, module string, link bool) []byte {
	t.Helper()
	manifest, _ := json.Marshal(workerartifact.WorkerManifest{Schema: 2, Profile: workerartifact.WorkerProfile, CompatibilityDate: workerartifact.WorkerDefaultCompatibilityDate, MainModule: "index.js", Modules: []workerartifact.WorkerManifestModule{{Name: "index.js", Path: "modules/index.js", Type: "esm", Digest: workerartifact.BytesDigest([]byte(module)), Size: len(module)}}})
	var raw bytes.Buffer
	gz := gzip.NewWriter(&raw)
	tr := tar.NewWriter(gz)
	for _, name := range names {
		data := []byte(module)
		if name == "manifest.json" {
			data = manifest
		}
		h := &tar.Header{Name: name, Size: int64(len(data)), Mode: 0600, Typeflag: tar.TypeReg}
		if link {
			h.Typeflag = tar.TypeSymlink
			h.Linkname = "/etc/passwd"
			h.Size = 0
		}
		if e := tr.WriteHeader(h); e != nil {
			t.Fatal(e)
		}
		if !link {
			_, _ = tr.Write(data)
		}
	}
	_ = tr.Close()
	_ = gz.Close()
	return raw.Bytes()
}

func TestWorkerArchiveIntegrityAndTraversal(t *testing.T) {
	raw := workerArchive(t, []string{"manifest.json", "modules/index.js"}, "export default {}", false)
	code, _, e := workerartifact.ParseWorkerArchive(raw)
	if e != nil || code.ArchiveDigest != workerartifact.BytesDigest(raw) {
		t.Fatal(e, code)
	}
	for _, bad := range [][]byte{workerArchive(t, []string{"manifest.json", "../../escape"}, "x", false), workerArchive(t, []string{"manifest.json", "modules/index.js", "modules/index.js"}, "x", false), workerArchive(t, []string{"manifest.json", "modules/index.js"}, "x", true), raw[:len(raw)-4]} {
		if _, _, e := workerartifact.ParseWorkerArchive(bad); e == nil {
			t.Fatal("unsafe or truncated archive accepted")
		}
	}
}

func TestWorkerRoutesReportUnconfiguredInsteadOfMissing(t *testing.T) {
	s, _ := serverWithFixture(t, workerFixture)
	r := request(s, http.MethodGet, "/api/v1/orgs/org-a/workspaces/"+workerTestWS+"/workers", "krun_cli_admin", "")
	if r.Code != 200 || !strings.Contains(r.Body.String(), `"kind":"worker"`) {
		t.Fatalf("Worker metadata should remain available: %d %s", r.Code, r.Body.String())
	}
	r = request(s, http.MethodGet, "/api/v1/orgs/org-a/workspaces/"+workerTestWS+"/workers/svc-a/overview", "krun_cli_admin", "")
	if r.Code != 503 || !strings.Contains(r.Body.String(), "WORKERS_NOT_CONFIGURED") {
		t.Fatalf("unconfigured workers route: %d %s", r.Code, r.Body.String())
	}
	me := request(s, http.MethodGet, "/api/auth/me", "krun_cli_admin", "")
	if me.Code != 200 || !strings.Contains(me.Body.String(), `"workers_configured":false`) {
		t.Fatalf("me should advertise disabled workers: %d %s", me.Code, me.Body.String())
	}
}

func TestWorkerRuntimeChannelRequiresCredentialAndPool(t *testing.T) {
	s, _, _ := workerTestServer(t)
	token := s.Config.Workers.DefaultRuntimePool().RuntimeToken
	r := httptest.NewRequest("GET", "/api/internal/workers/config/watch", nil)
	r.Header.Set("Authorization", "Bearer "+token)
	if s.workerRuntimeAllowed(r) {
		t.Fatal("missing pool accepted")
	}
	r.Header.Set("X-Runtime-Pool", "default")
	if !s.workerRuntimeAllowed(r) {
		t.Fatal("valid workload credential denied")
	}
	r.Header.Set("X-Runtime-Pool", "other")
	if s.workerRuntimeAllowed(r) {
		t.Fatal("foreign pool accepted")
	}
	if r := request(s, http.MethodGet, "/api/internal/workers/config/watch", "", ""); r.Code != 404 {
		t.Fatal("internal endpoint must not be reachable on the public mux:", r.Code)
	}
	if r := request(s, http.MethodGet, "/internal/workers/config/watch", "", ""); r.Code != 404 {
		t.Fatal("root-level internal path must stay unreachable:", r.Code)
	}
}

func TestWorkerVersionAPIHidesRuntimePool(t *testing.T) {
	s, store, base := workerTestServer(t)
	version := seedPublishedWorker(t, store)
	response := request(s, http.MethodGet, base+"/versions/"+version.ID, "krun_cli_admin", "")
	if response.Code != http.StatusOK {
		t.Fatalf("version: %d %s", response.Code, response.Body.String())
	}
	if strings.Contains(response.Body.String(), `"pool"`) || strings.Contains(response.Body.String(), "runtime-default") {
		t.Fatalf("runtime placement leaked: %s", response.Body.String())
	}
	if !strings.Contains(response.Body.String(), `"worker_id":"`+version.Worker+`"`) || strings.Contains(response.Body.String(), `"service_id"`) {
		t.Fatalf("version must identify its Worker: %s", response.Body.String())
	}
}

func TestWorkerStaticAssetRouteUsesWorkerIdentity(t *testing.T) {
	s, _, _ := workerTestServer(t)
	pool := s.Config.Workers.DefaultRuntimePool()
	path := "/api/internal/workers/static-assets/pub/org-a/svc-a/" + strings.Repeat("a", 64) + "/credentials"
	r := httptest.NewRequest(http.MethodPost, path, nil)
	r.Header.Set("Authorization", "Bearer "+pool.RuntimeToken)
	r.Header.Set("X-Runtime-Pool", pool.ID)
	w := httptest.NewRecorder()
	s.serveInternal(w, r)
	// A valid Worker identity reaches the pool access check. This private pool
	// cannot serve public assets; an unbound route parameter would return 404.
	if w.Code != http.StatusForbidden || r.PathValue("worker") != "svc-a" {
		t.Fatalf("static asset Worker identity lost: %d %s", w.Code, w.Body.String())
	}
}

func TestWorkerConsoleReadsRespectServiceAndEnvironment(t *testing.T) {
	s, store, base := workerTestServer(t)
	b := seedWorkerBuild(t, s, store, base)
	r := request(s, "POST", base+"/environments/production/deployments", "krun_cli_admin", `{"build_id":"`+b.ID+`","expected_revision":0,"idempotency_key":"console"}`)
	var op WorkerOperation
	_ = json.Unmarshal(r.Body.Bytes(), &op)
	if r.Code != 202 {
		t.Fatal(r.Code, r.Body.String())
	}
	if r := request(s, "GET", base+"/versions/"+op.Version, "krun_cli_admin", ""); r.Code != 200 {
		t.Fatal(r.Code, r.Body.String())
	}
	if r := request(s, "GET", "/api/v1/orgs/org-b/workers/svc-b/versions/"+op.Version, "krun_cli_admin", ""); r.Code != 404 {
		t.Fatal(r.Code, r.Body.String())
	}
	r = request(s, "POST", "/api/v1/orgs/org-a/workspaces/"+workerTestWS+"/api-keys", "krun_cli_admin", `{"name":"test read","expires_in":3600,"policy":{"schema_version":1,"statements":[{"effect":"allow","actions":["worker.read","worker.version.read"],"resource":{"kind":"worker","ids":["svc-a"]},"conditions":{"environments":["fix-demo"]}}]}}`)
	var key struct{ Key string }
	_ = json.Unmarshal(r.Body.Bytes(), &key)
	if r := request(s, "GET", base+"/versions/"+op.Version, key.Key, ""); r.Code != 403 {
		t.Fatal(r.Code, r.Body.String())
	}
	if r := request(s, "GET", base+"/operations", key.Key, ""); r.Code != 200 || strings.Contains(r.Body.String(), op.ID) {
		t.Fatal(r.Code, r.Body.String())
	}
}

// testWorkersConfig is a minimal catalog: one Gateway, one default domain.
func testWorkersConfig() *appconfig.WorkersConfig {
	return &appconfig.WorkersConfig{
		Namespace:   "workers-mvp",
		BuilderMode: "local",
		RuntimePools: []appconfig.WorkerRuntimePool{{
			ID: "default", Access: []string{"private"}, PrivateEgress: "direct", PublicEgress: "deny",
			RuntimeService: "runtime-default", ValidatorService: "runtime-validator-default", RuntimeToken: "fixture-default-runtime-credential",
			ManagementToken: "fixture-default-management-credential", Default: true,
		}},
		NetworkProfiles: []appconfig.WorkerNetworkProfile{{
			ID: "default", Name: "Default", Default: true, Approval: "none", Visibility: "public",
			Requirements: appconfig.WorkerNetworkRequirements{Ingress: []string{"private"}, PrivateEgress: "direct", PublicEgress: "deny"},
		}},

		Gateways: []appconfig.WorkerGateway{
			{ID: "internal", Name: "workers-mvp", Namespace: "kgateway-system", Section: "private"},
		},
		Domains: []appconfig.WorkerDomain{
			{ID: "internal", Types: []appconfig.WorkerDomainType{appconfig.WorkerDomainDefault}, Domain: "workers.test", Label: "内网", Access: "private", Gateway: "internal", Default: true},
		},
	}
}

func (s *Server) worker(st *State, t Target) Worker {
	return s.workerApplication(nil).Worker(st, t)
}

func (s *Server) workerAuthorizeActor(st *State, a WorkerActor, service, env, action string) error {
	return s.workerApplication(nil).WorkerAuthorizeActor(st, a, service, env, action)
}

func (s *Server) workerRuntimeAllowed(r *http.Request) bool {
	_, ok := s.workerRuntimePool(r)
	return ok
}
