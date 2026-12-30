package cfcompat

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/krun-dev/krun/internal/adapters/workerlog"
	appconfig "github.com/krun-dev/krun/internal/config"
	"github.com/krun-dev/krun/internal/domain"
)

func TestObjectUploadCapacityPerServer(t *testing.T) {
	a, b := &Server{}, &Server{}
	slots := a.uploadSlots()
	if cap(slots) != 16 || cap(b.uploadSlots()) != 16 {
		t.Fatal("expected 16 upload slots per server")
	}
	for range cap(slots) {
		slots <- struct{}{}
	}
	// Reject metadata before signing to test admission without a storage service.
	req := httptest.NewRequest(http.MethodPut, "/", nil)
	req.Header.Set("Expires", "invalid")
	for server, want := range map[*Server]string{a: "OBJECT_UPLOAD_BUSY", b: "INVALID_REQUEST"} {
		err := server.putObject(t.Context(), httptest.NewRecorder(), req, domain.WorkerBucket{}, "file")
		if problem, ok := err.(*domain.APIError); !ok || problem.Code != want {
			t.Fatalf("want %s, got %v", want, err)
		}
	}
	if len(b.uploadSlots()) != 0 {
		t.Fatal("failed upload retained a slot")
	}
}

func TestCloudflareMergePatchBodies(t *testing.T) {
	r := httptest.NewRequest(http.MethodPatch, "/", strings.NewReader(`{"env":{"TOKEN":{"type":"secret_text","text":"fixture"}},"annotations":{"workers/message":"Updated secret"}}`))
	r.Header.Set("Content-Type", "application/merge-patch+json")
	var in struct {
		Env         map[string]*Binding `json:"env"`
		Annotations map[string]string   `json:"annotations"`
	}
	s := Server{DecodeBody: func(r *http.Request, value any) error {
		if got := r.Header.Get("Content-Type"); got != "application/json" {
			t.Fatalf("content type: %s", got)
		}
		return json.NewDecoder(r.Body).Decode(value)
	}}
	if err := s.body(r, &in); err != nil || in.Env["TOKEN"].Text != "fixture" {
		t.Fatalf("merge patch: %#v %v", in, err)
	}
}

func TestVersionIdentifier(t *testing.T) {
	versions := []domain.WorkerVersion{
		{ID: "abababab-1111-4444-8888-111111111111"},
		{ID: "abababab-2222-4444-8888-222222222222"},
		{ID: "12345678-2222-4444-8888-222222222222"},
	}
	for id, want := range map[string]int{"latest": 0, versions[1].ID: 1, "abababab-2": 1, "12345678": 2, "1234567": -1, "abababab": -1, "missing": -1} {
		if i, err := findWorkerVersion(versions, id); i != want || (err != nil) != (want == -1) {
			t.Errorf("version %s: %d %v", id, i, err)
		}
	}
}

func TestTailFilters(t *testing.T) {
	filters, err := parseTailFilters([]json.RawMessage{
		json.RawMessage(`{"outcome":["exception","exceededCpu"]}`),
		json.RawMessage(`{"method":["post"]}`),
		json.RawMessage(`{"query":"timeout"}`),
		json.RawMessage(`{"sampling_rate":1}`),
	})
	if err != nil {
		t.Fatalf("parse valid filters: %v", err)
	}
	matchEntry := workerlog.TailEntry{
		Entry:   workerlog.Entry{Message: "upstream timeout"},
		Method:  "POST",
		URL:     "https://worker.test/api",
		Outcome: "exception",
	}
	if !matchesTailFilters(filters, matchEntry) {
		t.Fatalf("expected matching tail entry")
	}
	wrongMethod := matchEntry
	wrongMethod.Method = "GET"
	if matchesTailFilters(filters, wrongMethod) {
		t.Fatalf("expected GET to be filtered out")
	}
	wrongOutcome := matchEntry
	wrongOutcome.Outcome = "ok"
	if matchesTailFilters(filters, wrongOutcome) {
		t.Fatalf("expected ok outcome to be filtered out")
	}
	wrongQuery := matchEntry
	wrongQuery.Message = "all good"
	if matchesTailFilters(filters, wrongQuery) {
		t.Fatalf("expected non-matching query to be filtered out")
	}
	headerAndIP, err := parseTailFilters([]json.RawMessage{
		json.RawMessage(`{"header":{"key":"X-Debug","query":"1"}}`),
		json.RawMessage(`{"client_ip":["1.2.3.4"]}`),
	})
	if err != nil {
		t.Fatalf("parse header/client_ip filters: %v", err)
	}
	matchHeaderIP := matchEntry
	matchHeaderIP.Headers = map[string]string{"x-debug": "1"}
	matchHeaderIP.ClientIP = "1.2.3.4"
	if !matchesTailFilters(headerAndIP, matchHeaderIP) {
		t.Fatalf("expected matching header and client_ip entry")
	}
	wrongHeader := matchHeaderIP
	wrongHeader.Headers = map[string]string{"x-debug": "0"}
	if matchesTailFilters(headerAndIP, wrongHeader) {
		t.Fatalf("expected non-matching header to be filtered out")
	}
	wrongIP := matchHeaderIP
	wrongIP.ClientIP = "5.6.7.8"
	if matchesTailFilters(headerAndIP, wrongIP) {
		t.Fatalf("expected non-matching client_ip to be filtered out")
	}
	if _, err := parseTailFilters([]json.RawMessage{json.RawMessage(`{"unknown_filter":["x"]}`)}); err == nil {
		t.Fatalf("expected unknown filter to fail")
	}
	if _, err := parseTailFilters([]json.RawMessage{json.RawMessage(`{"sampling_rate":1.5}`)}); err == nil {
		t.Fatalf("expected out-of-range sampling_rate to fail")
	}

	excEvent := tailLogEvent("demo", workerlog.TailEntry{
		Entry:   workerlog.Entry{Message: "TypeError: boom", Stack: "at fetch (index.js:1)"},
		Outcome: "exception",
	})
	exceptions := excEvent["exceptions"].([]any)
	if len(exceptions) != 1 || exceptions[0].(map[string]any)["name"] != "TypeError" {
		t.Fatalf("expected exception entry, got %#v", excEvent)
	}
	if len(excEvent["logs"].([]any)) != 1 {
		t.Fatalf("expected log entry alongside exception, got %#v", excEvent["logs"])
	}
}

func TestHyperdriveMySQLView(t *testing.T) {
	view := cfHyperdriveConfig(domain.HyperdriveConfig{
		ID: "hd1", Name: "mysql-db", Scheme: "mysql", Host: "db.example.com", Port: 3306, Database: "app", User: "root",
	})
	origin := view["origin"].(map[string]any)
	if origin["scheme"] != "mysql" || origin["port"] != 3306 {
		t.Fatalf("unexpected hyperdrive view: %#v", view)
	}
}

func TestAccessAppMapping(t *testing.T) {
	rules, everyone, err := fromCFAccessRules([]cfAccessRuleEntry{
		{Email: &struct {
			Email string `json:"email"`
		}{Email: "alice@example.com"}},
		{EmailDomain: &struct {
			Domain string `json:"domain"`
		}{Domain: "example.com"}},
		{Group: &struct {
			ID string `json:"id"`
		}{ID: "eng"}},
	}, "oidc")
	if err != nil || everyone || len(rules) != 3 {
		t.Fatalf("fromCFAccessRules: %#v %v %v", rules, everyone, err)
	}
	view := cfAccessAppView(
		domain.Resource{ID: "wrk_1", Locator: "demo"},
		domain.AccessPolicy{
			Aud: "aud-123",
			AccessSettings: domain.AccessSettings{
				Mode:            "restricted",
				Providers:       []string{"oidc"},
				SessionDuration: "24h",
				Allow:           rules,
				BypassPaths:     []string{"/healthz"},
			},
		},
		[]string{"demo.example.com"},
	)
	if view["id"] != "aud-123" || view["domain"] != "demo.example.com" {
		t.Fatalf("unexpected access app view: %#v", view)
	}
}

func TestKeepBindingsVersionMetadataAndAssets(t *testing.T) {
	in, err := BindingInput(UploadMetadata{
		Keep: []string{"secret_text", "version_metadata", "assets"},
	}, false)
	if err != nil {
		t.Fatalf("BindingInput: %v", err)
	}
	if !in.KeepSecrets || !in.KeepVersionMetadata || !in.KeepAssetsBinding {
		t.Fatalf("expected keep flags set: %+v", in)
	}
}

func TestVersionPreviewAliasAnnotation(t *testing.T) {
	v := domain.WorkerVersion{ID: "12345678-1111-4444-8888-111111111111", PreviewAlias: "staging"}
	cf := cfVersion(v, 1)
	annotations := cf["annotations"].(map[string]any)
	if annotations["workers/alias"] != "staging" {
		t.Fatalf("expected workers/alias=staging, got %#v", annotations)
	}
}

func TestBindingInputNullEnvPopulatesRemoveBindings(t *testing.T) {
	in, err := BindingInput(UploadMetadata{
		Env: map[string]*Binding{
			"DROP_R2": nil,
			"KEEP":    {Type: "plain_text", Text: "ok"},
		},
	}, true)
	if err != nil {
		t.Fatalf("BindingInput: %v", err)
	}
	if len(in.RemoveBindings) != 1 || in.RemoveBindings[0] != "DROP_R2" {
		t.Fatalf("expected RemoveBindings=[DROP_R2], got %#v", in.RemoveBindings)
	}
	if _, ok := in.Secrets["DROP_R2"]; ok {
		t.Fatalf("null env entry should use RemoveBindings, not Secrets: %#v", in.Secrets)
	}
	if in.Variables["KEEP"] != "ok" {
		t.Fatalf("unexpected variables: %#v", in.Variables)
	}
}

func TestPreviewDeploymentEnvIncludesAllVersionBindings(t *testing.T) {
	v := domain.WorkerVersion{
		Variables:          map[string]any{"PLAIN": "hello"},
		R2Bindings:         map[string]domain.WorkerR2Binding{"BUCKET": {StoreID: "primary", BucketID: "b1", BucketName: "files"}},
		HyperdriveBindings: map[string]string{"DB": "0123456789abcdef0123456789abcdef"},
		ServiceBindings:    map[string]domain.WorkerServiceBinding{"API": {Worker: "w-2", Service: "api", Environment: "production"}},
		VersionMetadata:    "META",
		AssetsBinding:      "ASSETS",
		SecretVersions:     map[string]string{"TOKEN": "sv-1"},
	}
	env := cfEnvBindings(domain.EnvironmentBindingsFromVersion(v))
	for name, wantType := range map[string]string{
		"PLAIN":  "plain_text",
		"BUCKET": "r2_bucket",
		"DB":     "hyperdrive",
		"API":    "service",
		"META":   "version_metadata",
		"ASSETS": "assets",
		"TOKEN":  "secret_text",
	} {
		entry, ok := env[name].(map[string]any)
		if !ok || entry["type"] != wantType {
			t.Fatalf("binding %s=%#v, want type %s", name, env[name], wantType)
		}
	}
}

func TestPreviewViewUsesInstanceIDWithNameFallback(t *testing.T) {
	srv := &Server{Config: &appconfig.Config{}}
	svc := domain.Worker{Worker: "w-1"}
	withID := srv.cfPreviewView(svc, domain.WorkerEnvironment{Name: "pr-1", InstanceID: "inst-uuid-1"})
	if withID["id"] != "inst-uuid-1" || withID["name"] != "pr-1" {
		t.Fatalf("expected instance_id in id field, got %#v", withID)
	}
	fallback := srv.cfPreviewView(svc, domain.WorkerEnvironment{Name: "pr-legacy"})
	if fallback["id"] != "pr-legacy" || fallback["name"] != "pr-legacy" {
		t.Fatalf("expected fallback name in id field, got %#v", fallback)
	}
}
