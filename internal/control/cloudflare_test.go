package control

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/krun-dev/krun/internal/adapters/cfcompat"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"testing"
)

func cfTestServer(t *testing.T) (*Server, *Store, string) {
	s, store, _ := workerTestServer(t)
	if _, err := postgresTestPool(store).Exec(t.Context(), "UPDATE krun_resources SET locator='fixture' WHERE resource_id='svc-a'"); err != nil {
		t.Fatal(err)
	}
	return s, store, cfPrefix + "/accounts/" + workerTestWS + "/workers/scripts/fixture"
}
func TestCloudflareEnvelopeAuthenticationAndIsolation(t *testing.T) {
	s, _, base := cfTestServer(t)
	for _, tc := range []struct {
		url, token string
		status     int
	}{{base + "/settings", "", 401}, {base + "/settings", "krun_cli_admin", 200}, {strings.Replace(base, workerTestWS, "org-b", 1) + "/settings", "krun_cli_admin", 404}, {base + "/unknown", "krun_cli_admin", 404}, {cfPrefix + "/accounts", "krun_cli_admin", 200}} {
		r := request(s, "GET", tc.url, tc.token, "")
		if r.Code != tc.status {
			t.Fatalf("%s: %d %s", tc.url, r.Code, r.Body.String())
		}
		var out struct {
			Success bool
			Errors  []struct {
				Code    int
				Message string
			}
			Result json.RawMessage
		}
		if err := json.Unmarshal(r.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		if out.Success != (tc.status == 200) || tc.status != 200 && (len(out.Errors) != 1 || out.Errors[0].Code == 0 || out.Errors[0].Message == "") {
			t.Fatalf("invalid envelope: %s", r.Body.String())
		}
	}
}
func TestCloudflareEmptySchedules(t *testing.T) {
	s, _, base := cfTestServer(t)
	for _, tc := range []struct {
		method, body, token string
		status              int
	}{
		{"GET", "", "krun_cli_admin", 200},
		{"PUT", "[]", "krun_cli_admin", 200},
		{"PUT", "[]", "", 401},
		{"PUT", "null", "krun_cli_admin", 422},
		{"PUT", `[{"cron":"0 * * * *"}]`, "krun_cli_admin", 422},
	} {
		r := request(s, tc.method, base+"/schedules", tc.token, tc.body)
		if tc.status == 422 && (!strings.Contains(r.Body.String(), `"code":10021`) || !strings.Contains(r.Body.String(), "不会回滚")) {
			t.Fatalf("missing unsupported schedule warning: %s", r.Body.String())
		}
		if r.Code != tc.status || tc.status == 200 && !strings.Contains(r.Body.String(), `"result":{"schedules":[]}`) {
			t.Fatalf("%s %s: %d %s", tc.method, tc.body, r.Code, r.Body.String())
		}
	}
}

func TestCloudflarePreviewsBaseCopiesAndMasksSecrets(t *testing.T) {
	s, store, _ := cfTestServer(t)
	enableWorkerSecrets(s.Config.Workers)
	base := cfPrefix + "/accounts/" + workerTestWS + "/workers/workers/fixture"
	r := request(s, "PATCH", base, "krun_cli_admin", `{"previews_base_config":{"env":{"apiToken":{"type":"secret_text","text":"masked-fixture"},"label":{"type":"plain_text","text":"base"}}}}`)
	if r.Code != 200 || strings.Contains(r.Body.String(), "masked-fixture") {
		t.Fatalf("base: %d %s", r.Code, r.Body.String())
	}
	r = request(s, "POST", base+"/previews", "krun_cli_admin", `{"name":"branch-one"}`)
	if r.Code != 200 {
		t.Fatalf("preview: %d %s", r.Code, r.Body.String())
	}
	if err := store.View(context.Background(), PartitionWorkers, func(st *State) error {
		service := st.Workers.Workers["svc-a"]
		if service.Environments["branch-one"].SecretVersions["apiToken"] == "" || service.Environments["branch-one"].Variables["label"] != "base" || len(service.Environments["production"].SecretVersions) != 0 {
			t.Fatal("Preview base isolation failed")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
func TestCloudflareRejectsInvalidTrafficAndBindings(t *testing.T) {
	s, _, base := cfTestServer(t)
	r := request(s, "POST", base+"/deployments", "krun_cli_admin", `{"strategy":"percentage","versions":[{"version_id":"a","percentage":50},{"version_id":"b","percentage":49}]}`)
	if r.Code != 422 {
		t.Fatalf("invalid weights accepted: %d %s", r.Code, r.Body.String())
	}
	if _, err := cfcompat.BindingInput(cfcompat.UploadMetadata{Bindings: []cfcompat.Binding{{Name: "DB", Type: "d1"}}}, false); err == nil {
		t.Fatal("D1 binding accepted")
	}
	r = request(s, "POST", base+"/subdomain", "krun_cli_admin", `{"enabled":false}`)
	if r.Code != 200 || !strings.Contains(r.Body.String(), `"enabled":false`) {
		t.Fatalf("disable generated URL: %d %s", r.Code, r.Body.String())
	}
	r = request(s, "GET", base+"/subdomain", "krun_cli_admin", "")
	if r.Code != 200 || !strings.Contains(r.Body.String(), `"enabled":false`) {
		t.Fatalf("read disabled URL state: %d %s", r.Code, r.Body.String())
	}
}
func TestCloudflareMultipartRetainsNestedModuleNames(t *testing.T) {
	var raw bytes.Buffer
	mw := multipart.NewWriter(&raw)
	_ = mw.WriteField("metadata", `{"main_module":"nested/index.mjs","compatibility_date":"2026-09-28"}`)
	h := textproto.MIMEHeader{}
	h.Set("Content-Disposition", `form-data; name="files"; filename="nested/index.mjs"`)
	h.Set("Content-Type", "application/javascript+module")
	part, _ := mw.CreatePart(h)
	_, _ = part.Write([]byte("export default {fetch(){return new Response('ok')}}"))
	_ = mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/", &raw)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	meta, modules, err := cfcompat.ReadUpload(req)
	if err != nil || meta.Main != "nested/index.mjs" || len(modules) != 1 || modules[0].Name != meta.Main {
		t.Fatalf("multipart paths lost: %#v %#v %v", meta, modules, err)
	}
}

func TestCloudflareDoesNotResurrectDeletedWorkerID(t *testing.T) {
	s, store, _ := cfTestServer(t)
	account := cfPrefix + "/accounts/" + newWorkerWorkspace(t, s, "org-a")
	workers := account + "/workers/workers"
	create := func() string {
		t.Helper()
		created := request(s, "POST", workers, "krun_cli_admin", `{"name":"retired-script"}`)
		var out struct{ Result struct{ Tag string } }
		if created.Code != 200 || json.Unmarshal(created.Body.Bytes(), &out) != nil || out.Result.Tag == "" {
			t.Fatalf("create: %d %s", created.Code, created.Body)
		}
		return out.Result.Tag
	}
	id := create()
	endpoint := workers + "/" + id
	if denied := request(s, "DELETE", endpoint, "krun_cli_viewer", ""); denied.Code != 403 {
		t.Fatalf("denied delete: %d %s", denied.Code, denied.Body)
	}
	deleted := request(s, "DELETE", endpoint, "krun_cli_admin", "")
	if deleted.Code != 200 {
		t.Fatalf("delete: %d %s", deleted.Code, deleted.Body)
	}
	missing := request(s, "GET", account+"/workers/scripts/retired-script/settings", "krun_cli_admin", "")
	if missing.Code != 404 {
		t.Fatalf("deleted locator still resolves: %d %s", missing.Code, missing.Body)
	}
	if held := request(s, "POST", workers, "krun_cli_admin", `{"name":"retired-script"}`); held.Code != 409 {
		t.Fatalf("reserved name: %d %s", held.Code, held.Body)
	}
	// Simulate expiry of the address reservation in the isolated fixture.
	if _, err := postgresTestPool(store).Exec(t.Context(), "UPDATE krun_worker_address_claims SET expires_at=now() WHERE owner_kind='worker' AND owner_id=$1", id); err != nil {
		t.Fatal(err)
	}
	if create() == id || request(s, "GET", endpoint, "krun_cli_admin", "").Code != 404 {
		t.Fatal("deleted Worker identity was resurrected")
	}
}

func TestCloudflareScriptSettings(t *testing.T) {
	s, _, base := cfTestServer(t)
	path := base + "/script-settings"
	if res := request(s, "PATCH", path, "krun_cli_viewer", `{"tags":["viewer"]}`); res.Code != http.StatusForbidden {
		t.Fatalf("viewer PATCH status: %d", res.Code)
	}
	patch := func(body string) int {
		res := request(s, "PATCH", path, "krun_cli_admin", body)
		if res.Code != 200 {
			t.Log(res.Body.String())
		}
		return res.Code
	}
	if patch(`{"tags":["team:demo"],"observability":{"enabled":true,"head_sampling_rate":0.2},"tail_consumers":[],"logpush":false}`) != 200 ||
		patch(`{"observability":{"logs":{"head_sampling_rate":0}}}`) != 200 {
		t.Fatal("cannot patch settings")
	}
	if patch(`{"tags":["hidden"],"logpush":true}`) != 422 || patch(`{"observability":{"head_sampling_rate":2}}`) < 400 {
		t.Fatal("invalid settings accepted")
	}
	res := request(s, "GET", path, "krun_cli_admin", "")
	if res.Code != 200 || !strings.Contains(res.Body.String(), `"tags":["team:demo"]`) || !strings.Contains(res.Body.String(), `"head_sampling_rate":0`) {
		t.Fatal(res.Body.String())
	}
}

func TestScriptSettingsFirstWriteConflict(t *testing.T) {
	s, _ := serverWithFixture(t, func(st *State) {
		workerFixture(st)
		res := st.Resources["svc-a"]
		res.Locator = "fixture"
		st.Resources[res.ID] = res
	})
	s.Config.Workers = testWorkersConfig()
	s.routes()
	path := cfPrefix + "/accounts/" + workerTestWS + "/workers/scripts/fixture/script-settings"
	patch := func(body string) *httptest.ResponseRecorder { return request(s, "PATCH", path, "krun_cli_admin", body) }
	// The first request has loaded a missing row. Complete a second request
	// before the first persists its snapshot, without timing either goroutine.
	decode := s.cf.DecodeBody
	raced := false
	s.cf.DecodeBody = func(r *http.Request, v any) error {
		if !raced {
			raced = true
			if out := patch(`{"tags":[]}`); out.Code != 200 {
				t.Fatalf("default write: %d %s", out.Code, out.Body)
			}
		}
		return decode(r, v)
	}
	const change = `{"tags":["first"]}`
	if out := patch(change); !raced || out.Code != 409 {
		t.Fatalf("first write: %d %s", out.Code, out.Body)
	}
	if out := patch(change); out.Code != 200 {
		t.Fatal(out.Body)
	}
	if out := request(s, "GET", path, "krun_cli_admin", ""); out.Code != 200 || !strings.Contains(out.Body.String(), `"tags":["first"]`) {
		t.Fatal(out.Body)
	}
}

func TestScriptSettingsWranglerDefaults(t *testing.T) {
	s, store, base := cfTestServer(t)
	path := base + "/script-settings"
	patch := func(body string, want int) {
		t.Helper()
		if res := request(s, "PATCH", path, "krun_cli_admin", body); res.Code != want {
			t.Errorf("want %d got %d: %s", want, res.Code, res.Body)
		}
	}
	patch(`{"observability":{"enabled":true,"redact_query_string":false,"logs":{"enabled":true,"invocation_logs":true,"persist":true,"head_sampling_rate":0.25,"destinations":[]},"traces":{"enabled":false,"persist":true,"head_sampling_rate":1,"destinations":[]}}}`, 200)
	for _, obs := range []string{`"logs":{"destinations":["external"]}`, `"traces":{"destinations":["external"]}`, `"logs":{"invocation_logs":false}`, `"logs":{"persist":false}`, `"redact_query_string":true`, `"traces":{"enabled":true}`} {
		patch(`{"tags":["unapplied"],"observability":{`+obs+`}}`, 422)
	}
	patch(`{"observability":{"traces":{"head_sampling_rate":1.5}}}`, 422)
	patch(`{"observability":{"logs":{"typo":true}}}`, 400)
	version := func() string {
		var xmin string
		if err := postgresTestPool(store).QueryRow(t.Context(), "SELECT xmin::text FROM krun_workers WHERE worker_id='svc-a'").Scan(&xmin); err != nil {
			t.Fatal(err)
		}
		return xmin
	}
	before := version()
	patch(`{"tags":[]}`, 200)
	if version() != before {
		t.Error("empty tags rewrote unchanged settings")
	}
	if out := request(s, "GET", path, "krun_cli_admin", ""); out.Code != 200 || !strings.Contains(out.Body.String(), `"head_sampling_rate":0.25`) || !strings.Contains(out.Body.String(), `"tags":[]`) {
		t.Fatal(out.Body)
	}
}
