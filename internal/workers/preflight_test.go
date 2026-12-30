package workers

import (
	"strings"
	"testing"

	"github.com/krun-dev/krun/internal/artifact"
	"github.com/krun-dev/krun/internal/domain"
)

func TestWranglerPreflight(t *testing.T) {
	req := []artifact.BindingRequirement{
		{Kind: "vars", Name: "MODE"}, {Kind: "vars", Name: "TOKEN"}, {Kind: "r2_buckets", Name: "FILES"},
		{Kind: "services", Name: "ORDERS"}, {Kind: "hyperdrive", Name: "DB"}, {Kind: "version_metadata", Name: "META"}, {Kind: "env", Name: "environments"},
	}
	env := domain.WorkerEnvironment{
		Variables:          domain.WorkerVariables{"MODE": false},
		SecretVersions:     map[string]string{"TOKEN": "v1"},
		ServiceBindings:    map[string]domain.WorkerServiceBinding{"ORDERS": {}},
		R2Bindings:         map[string]domain.WorkerR2Binding{"FILES": {}},
		HyperdriveBindings: map[string]string{"DB": "id"},
		VersionMetadata:    "META",
	}
	if got := Preflight(req, env); !got.Ready || got.Checks[6].Status != "manual" {
		t.Fatal(got)
	}
	got := Preflight(append(req, artifact.BindingRequirement{Kind: "d1_databases", Name: "OTHER"}), env)
	if got.Ready || got.Checks[7].Status != "unsupported" {
		t.Fatal(got)
	}
	if err := checkVersionBindings(artifact.WorkerCode{Requirements: req}, domain.WorkerVersion{}); err == nil || !strings.Contains(err.Error(), "services.ORDERS (missing)") {
		t.Fatal(err)
	}
	if err := checkVersionBindings(artifact.WorkerCode{}, domain.WorkerVersion{}); err != nil {
		t.Fatal(err)
	}
}
