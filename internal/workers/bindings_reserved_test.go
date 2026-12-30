package workers

import (
	"testing"

	"github.com/krun-dev/krun/internal/artifact"
	"github.com/krun-dev/krun/internal/authorization"
	appconfig "github.com/krun-dev/krun/internal/config"
	"github.com/krun-dev/krun/internal/domain"
)

func TestReservedBindingNamesRejected(t *testing.T) {
	for _, name := range []string{"POOL_COORDINATOR", "PLATFORM", "STATIC_DOMAINS"} {
		t.Run(name, func(t *testing.T) {
			environments := map[string]domain.WorkerEnvironment{
				"r2": {R2Bindings: map[string]domain.WorkerR2Binding{
					name: {BucketID: "bucket-id", BucketName: "example-bucket"},
				}},
				"assets":   {AssetsBinding: name},
				"metadata": {VersionMetadata: name},
			}
			for kind, env := range environments {
				t.Run(kind, func(t *testing.T) {
					if err := ValidateWorkerBindings(env); err == nil {
						t.Fatalf("accepted reserved %s binding %q", kind, name)
					}
				})
			}
			assets := domain.WorkerAssetsConfig{Directory: "public", Binding: name}
			if err := artifact.ValidateWorkerAssets(&assets); err == nil {
				t.Fatalf("accepted reserved asset configuration %q", name)
			}
		})
	}
}

func TestStageBindingsRemoveBindingsClearsEveryKind(t *testing.T) {
	st := domain.NewState()
	st.Organizations["org-a"] = domain.Organization{ID: "org-a", Name: "Org A"}
	st.Workspaces["ws-a"] = domain.Workspace{ID: "ws-a", Organization: "org-a", Name: "WS A"}
	st.Resources["w-1"] = domain.Resource{ID: "w-1", Kind: "worker", Organization: "org-a", Workspace: "ws-a", Locator: "svc-a"}
	grant := domain.WorkerActor{User: "u-1"}
	base := domain.WorkerEnvironment{
		Name:    domain.PreviewBaseName,
		Enabled: true,
		Variables: map[string]any{
			"DROP_TEXT": "v",
			"KEEP_TEXT": "ok",
			"DROP_JSON": map[string]any{"x": 1},
		},
		SecretVersions: map[string]string{
			"DROP_SECRET": "sv-1",
			"KEEP_SECRET": "sv-2",
		},
		R2Bindings: map[string]domain.WorkerR2Binding{
			"DROP_R2": {StoreID: "primary", BucketID: "b1", BucketName: "drop"},
			"KEEP_R2": {StoreID: "primary", BucketID: "b2", BucketName: "keep"},
		},
		HyperdriveBindings: map[string]string{
			"DROP_HD": "0123456789abcdef0123456789abcdef",
			"KEEP_HD": "fedcba9876543210fedcba9876543210",
		},
		ServiceBindings: map[string]domain.WorkerServiceBinding{
			"DROP_SVC": {Worker: "w-2", Service: "svc-2", Environment: "production", GrantedBy: &grant},
			"KEEP_SVC": {Worker: "w-3", Service: "svc-3", Environment: "production", GrantedBy: &grant},
		},
		VersionMetadata: "DROP_META",
		AssetsBinding:   "DROP_ASSETS",
	}
	st.Workers.Workers["w-1"] = domain.Worker{
		Worker:       "w-1",
		Organization: "ws-a",
		AddressName:  "svc-a",
		PreviewBase:  &base,
		Environments: map[string]domain.WorkerEnvironment{
			"production": {Name: "production", Enabled: true, Variables: map[string]any{}, SecretVersions: map[string]string{}},
		},
	}

	svc := &Service{
		Config: &appconfig.Config{Workers: &appconfig.WorkersConfig{}},
		Require: func(*domain.State, authorization.Principal, string, authorization.Target) error {
			return nil
		},
	}
	p := authorization.Principal{User: domain.User{ID: "u-1", Status: "active"}}
	ref := WorkerRef{Organization: "org-a", Workspace: "ws-a", Worker: "w-1", Environment: domain.PreviewBaseName}

	created, _, err := svc.WorkerEnvironmentCreate(t.Context(), st, p, ref, WorkerEnvironmentCreateInput{Name: "pr-1"})
	if err != nil {
		t.Fatalf("WorkerEnvironmentCreate: %v", err)
	}
	preview := created.(domain.WorkerEnvironment)
	if preview.AssetsBinding != "DROP_ASSETS" || preview.VersionMetadata != "DROP_META" {
		t.Fatalf("preview did not inherit assets/metadata from PreviewBase: %+v", preview)
	}
	if preview.ServiceBindings["KEEP_SVC"].GrantedBy == base.ServiceBindings["KEEP_SVC"].GrantedBy {
		t.Fatalf("preview ServiceBindings GrantedBy shares pointer with PreviewBase")
	}

	err = svc.StageBindings(t.Context(), st, p, ref, BindingsInput{
		KeepSecrets: true,
		RemoveBindings: []string{
			"DROP_TEXT", "DROP_JSON", "DROP_SECRET", "DROP_R2", "DROP_HD", "DROP_SVC", "DROP_META", "DROP_ASSETS",
		},
	})
	if err != nil {
		t.Fatalf("StageBindings: %v", err)
	}
	got := st.Workers.Workers["w-1"].PreviewBase
	if _, ok := got.Variables["DROP_TEXT"]; ok || got.Variables["KEEP_TEXT"] != "ok" {
		t.Fatalf("unexpected Variables: %#v", got.Variables)
	}
	if _, ok := got.Variables["DROP_JSON"]; ok {
		t.Fatalf("DROP_JSON survived: %#v", got.Variables)
	}
	if _, ok := got.SecretVersions["DROP_SECRET"]; ok || got.SecretVersions["KEEP_SECRET"] != "sv-2" {
		t.Fatalf("unexpected SecretVersions: %#v", got.SecretVersions)
	}
	if _, ok := got.R2Bindings["DROP_R2"]; ok || got.R2Bindings["KEEP_R2"].BucketName != "keep" {
		t.Fatalf("unexpected R2Bindings: %#v", got.R2Bindings)
	}
	if _, ok := got.HyperdriveBindings["DROP_HD"]; ok || got.HyperdriveBindings["KEEP_HD"] != "fedcba9876543210fedcba9876543210" {
		t.Fatalf("unexpected HyperdriveBindings: %#v", got.HyperdriveBindings)
	}
	if _, ok := got.ServiceBindings["DROP_SVC"]; ok || got.ServiceBindings["KEEP_SVC"].Service != "svc-3" {
		t.Fatalf("unexpected ServiceBindings: %#v", got.ServiceBindings)
	}
	if got.VersionMetadata != "" || got.AssetsBinding != "" {
		t.Fatalf("expected VersionMetadata and AssetsBinding cleared, got %q / %q", got.VersionMetadata, got.AssetsBinding)
	}
}

func TestRecreatedPreviewGetsDistinctInstanceIDAndVersionSnapshot(t *testing.T) {
	st := domain.NewState()
	st.Organizations["org-a"] = domain.Organization{ID: "org-a", Name: "Org A"}
	st.Workspaces["ws-a"] = domain.Workspace{ID: "ws-a", Organization: "org-a", Name: "WS A"}
	st.Resources["w-1"] = domain.Resource{ID: "w-1", Kind: "worker", Organization: "org-a", Workspace: "ws-a", Locator: "svc-a"}
	st.Workers.Workers["w-1"] = domain.Worker{
		Worker:       "w-1",
		Organization: "ws-a",
		AddressName:  "svc-a",
		Environments: map[string]domain.WorkerEnvironment{
			"production": {Name: "production", Enabled: true, Variables: map[string]any{}, SecretVersions: map[string]string{}},
		},
	}
	svc := &Service{
		Config: &appconfig.Config{Workers: &appconfig.WorkersConfig{}},
		Require: func(*domain.State, authorization.Principal, string, authorization.Target) error {
			return nil
		},
	}
	p := authorization.Principal{User: domain.User{ID: "u-1", Status: "active"}}
	ref := WorkerRef{Organization: "org-a", Workspace: "ws-a", Worker: "w-1", Environment: "pr-dup"}

	firstRaw, _, err := svc.WorkerEnvironmentCreate(t.Context(), st, p, ref, WorkerEnvironmentCreateInput{Name: "pr-dup"})
	if err != nil {
		t.Fatalf("first create: %v", err)
	}
	first := firstRaw.(domain.WorkerEnvironment)
	if first.InstanceID == "" || first.InstanceID == first.Name {
		t.Fatalf("expected non-empty opaque instance_id, got %q", first.InstanceID)
	}
	v1 := versionSnapshot("ws-a", "w-1", "pr-dup", domain.WorkerArtifact{ID: "art-1"}, first)

	if _, _, err := svc.WorkerEnvironmentDelete(t.Context(), st, p, ref); err != nil {
		t.Fatalf("delete: %v", err)
	}
	secondRaw, _, err := svc.WorkerEnvironmentCreate(t.Context(), st, p, ref, WorkerEnvironmentCreateInput{Name: "pr-dup"})
	if err != nil {
		t.Fatalf("second create: %v", err)
	}
	second := secondRaw.(domain.WorkerEnvironment)
	if second.InstanceID == "" || second.InstanceID == first.InstanceID {
		t.Fatalf("recreated preview reused instance_id: first=%q second=%q", first.InstanceID, second.InstanceID)
	}
	v2 := versionSnapshot("ws-a", "w-1", "pr-dup", domain.WorkerArtifact{ID: "art-1"}, second)
	if v1.EnvInstanceID != first.InstanceID || v2.EnvInstanceID != second.InstanceID || v1.EnvInstanceID == v2.EnvInstanceID {
		t.Fatalf("version snapshots did not record distinct env_instance_id: v1=%q v2=%q", v1.EnvInstanceID, v2.EnvInstanceID)
	}
}
