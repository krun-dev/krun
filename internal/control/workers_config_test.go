package control

import (
	"context"
	"github.com/krun-dev/krun/internal/domain"
	"slices"
	"sort"
	"testing"

	appconfig "github.com/krun-dev/krun/internal/config"
	workerapp "github.com/krun-dev/krun/internal/workers"
)

func workerConfigFixture() *State {
	st, _, _ := fixture()
	resource := st.Resources["svc-a"]
	resource.Locator = "svc-a"
	resource.Workspace = workerTestWS
	st.Resources["svc-a"] = resource
	// Hosts are derived from the domain catalog, not stored.
	ws := Worker{Worker: "svc-a", Organization: workerTestWS, Domains: []string{"internal"}, Environments: map[string]WorkerEnvironment{
		"production": {Name: "production", Enabled: true, Version: "rel-1"},
		"preview":    {Name: "preview", Enabled: false, Version: "rel-1"},
		"empty":      {Name: "empty", Enabled: true},
	}}
	st.Workers.Workers["svc-a"] = ws
	placed := now()
	st.Workers.Placements[workerPlacementKey("svc-a", "default")] = WorkerPlacement{Worker: "svc-a", Organization: workerTestWS, NetworkProfile: "default", Pool: "default", Role: "primary", State: "active", Revision: 1, Created: placed, Updated: placed}
	st.Workers.Versions["rel-1"] = WorkerVersion{ID: "rel-1", Worker: "svc-a", Organization: workerTestWS, Environment: "production", Artifact: "art-1", ArchiveDigest: "archive-1", ModuleDigest: "module-1", Variables: map[string]any{"A": "1"}}
	st.Workers.Versions["rel-unused"] = WorkerVersion{ID: "rel-unused", Worker: "svc-a", Organization: workerTestWS, Environment: "production", Artifact: "art-1"}
	st.Workers.Workers["svc-deleted"] = Worker{Worker: "svc-deleted", Organization: workerTestWS, Environments: map[string]WorkerEnvironment{}}
	return st
}

func workerProjectionConfig(domains []appconfig.WorkerDomain) *appconfig.WorkersConfig {
	access := []string{}
	privateEgress, publicEgress := "deny", "deny"
	for i := range domains {
		if domains[i].Access == "" {
			domains[i].Access = "public"
		}
		if !slices.Contains(access, domains[i].Access) {
			access = append(access, domains[i].Access)
		}
		if domains[i].Access == "private" {
			privateEgress = "direct"
		}
		if domains[i].Access == "public" {
			publicEgress = "direct"
		}
	}
	if len(domains) > 0 {
		domains[0].Default = true
	}
	return &appconfig.WorkersConfig{
		Domains: domains,
		RuntimePools: []appconfig.WorkerRuntimePool{{
			ID: "default", Access: access, PrivateEgress: privateEgress, PublicEgress: publicEgress,
			RuntimeService: "runtime-default", ValidatorService: "runtime-validator-default", Default: true,
		}},
		NetworkProfiles: []appconfig.WorkerNetworkProfile{{
			ID: "default", Name: "Default", Default: true,
			Requirements: appconfig.WorkerNetworkRequirements{Ingress: access, PrivateEgress: privateEgress, PublicEgress: publicEgress},
		}},
	}
}

func TestWorkerConfigProjection(t *testing.T) {
	st := workerConfigFixture()
	config := workerProjectionConfig([]appconfig.WorkerDomain{{ID: "internal", Types: []appconfig.WorkerDomainType{appconfig.WorkerDomainDefault}, Domain: "workers.test"}})
	p := workerapp.RuntimeBindingsFromState(st, config)
	if len(p) != 3 {
		t.Fatalf("routes: %+v", p)
	}
	slug := "svc-a"
	wantHosts := []string{appconfig.HostFor(slug, "empty", "workers.test"), appconfig.HostFor(slug, "preview", "workers.test"), appconfig.HostFor(slug, "production", "workers.test")}
	sort.Strings(wantHosts)
	for i, want := range wantHosts {
		if p[i].Host != want {
			t.Fatalf("route %d host = %q, want %q (routes: %+v)", i, p[i].Host, want, p)
		}
	}
	for _, binding := range p {
		if !binding.Enabled || binding.Fixed || binding.Version != "" {
			t.Fatalf("environment binding must leave the deployment selection to Runtime: %+v", binding)
		}
	}
}

func TestRuntimeSkipsOrganizationWorkers(t *testing.T) {
	st := workerConfigFixture()
	resource := st.Resources["svc-a"]
	resource.Workspace = ""
	st.Resources[resource.ID] = resource
	worker := st.Workers.Workers[resource.ID]
	worker.Organization = resource.Organization
	st.Workers.Workers[resource.ID] = worker
	config := workerProjectionConfig([]appconfig.WorkerDomain{{ID: "internal", Types: []appconfig.WorkerDomainType{appconfig.WorkerDomainDefault}, Domain: "workers.test"}})
	if got := workerapp.RuntimeBindingsFromState(st, config); len(got) != 0 {
		t.Fatalf("organization routes still published: %+v", got)
	}
}

func loadRouteProjection(ctx context.Context, store *Store, ids []string, config *appconfig.WorkersConfig) ([]domain.RuntimeRouteBinding, error) {
	state, err := store.EdgeConfigState(ctx, ids)
	if err != nil {
		return nil, err
	}
	return workerapp.RuntimeBindingsFromState(state, config), nil
}
