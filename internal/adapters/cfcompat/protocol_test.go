package cfcompat

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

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
