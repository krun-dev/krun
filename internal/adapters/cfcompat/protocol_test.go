package cfcompat

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/krun-dev/krun/internal/adapters/workerlog"
	"github.com/krun-dev/krun/internal/domain"
)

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
	if _, err := parseTailFilters([]json.RawMessage{json.RawMessage(`{"client_ip":["1.2.3.4"]}`)}); err == nil {
		t.Fatalf("expected unsupported client_ip filter to fail")
	}
	if _, err := parseTailFilters([]json.RawMessage{json.RawMessage(`{"sampling_rate":1.5}`)}); err == nil {
		t.Fatalf("expected out-of-range sampling_rate to fail")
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
