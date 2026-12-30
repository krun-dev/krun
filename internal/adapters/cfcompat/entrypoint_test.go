package cfcompat

import (
	"testing"

	"github.com/krun-dev/krun/internal/domain"
)

func TestServiceEntrypoint(t *testing.T) {
	meta := UploadMetadata{Bindings: []Binding{{Type: "service", Name: "BILLING", Service: "orders", Entrypoint: "Billing"}}}
	input, err := BindingInput(meta, false)
	if err != nil {
		t.Fatal(err)
	}
	out := Bindings(domain.WorkerEnvironment{ServiceBindings: *input.ServiceBindings})
	if out[0].(map[string]any)["entrypoint"] != "Billing" {
		t.Fatal(out)
	}
	for _, entry := range []string{"KrunValidation", "__proto__", "bad name"} {
		meta.Bindings[0].Entrypoint = entry
		if _, err := BindingInput(meta, false); err == nil {
			t.Fatal(entry)
		}
	}
}
