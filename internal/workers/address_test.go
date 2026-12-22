package workers

import (
	"testing"
	"time"

	"github.com/krun-dev/krun/internal/config"
	"github.com/krun-dev/krun/internal/domain"
)

func TestWorkerVersionAndDeploymentAddresses(t *testing.T) {
	cfg := &config.WorkersConfig{Domains: []config.WorkerDomain{{
		ID: "default", Domain: "workers.test", Types: []config.WorkerDomainType{config.WorkerDomainDefault},
	}}}
	w := domain.Worker{Worker: "worker-id", Organization: "org", AddressName: "orders", Domains: []string{"default"}}
	v := domain.WorkerVersion{ID: "12345678-abcd", VersionURL: true, Created: time.Now()}
	hosts := VersionURLHosts(cfg, w, v, time.Now())
	if len(hosts) != 1 || hosts[0] != "12345678-orders.workers.test" {
		t.Fatalf("Wrangler version URL: %v", hosts)
	}
	deployments := DeploymentHosts(cfg, w, "dep-123")
	if len(deployments) != 1 || deployments[0] != DeploymentEnvironment("dep-123")+"-orders.workers.test" {
		t.Fatalf("deployment URL: %v", deployments)
	}
	vAlias := domain.WorkerVersion{ID: "12345678-abcd", VersionURL: true, PreviewAlias: "staging", Created: time.Now()}
	aliasHosts := VersionURLAliasHosts(cfg, w, vAlias, time.Now())
	if len(aliasHosts) != 1 || aliasHosts[0] != "staging-orders.workers.test" {
		t.Fatalf("alias URL: %v", aliasHosts)
	}
	now := time.Now()
	older := domain.WorkerVersion{ID: "11111111-aaaa", Worker: "worker-id", Environment: "production", VersionURL: true, PreviewAlias: "staging", Created: now.Add(-time.Hour)}
	newer := domain.WorkerVersion{ID: "22222222-bbbb", Worker: "worker-id", Environment: "production", VersionURL: true, PreviewAlias: "staging", Created: now}
	winners := LatestPreviewAliasVersions(map[string]domain.WorkerVersion{older.ID: older, newer.ID: newer}, now)
	if got := winners[PreviewAliasKey("worker-id", "production", "staging")]; got != newer.ID {
		t.Fatalf("latest alias winner: got %q want %q", got, newer.ID)
	}
	for _, valid := range []string{"staging", "pr-42", "a"} {
		if !PreviewAliasValid(valid) {
			t.Errorf("expected valid alias: %q", valid)
		}
	}
	for _, invalid := range []string{"", "UPPER", "-leading", "trailing-", "has.dot", "a b"} {
		if PreviewAliasValid(invalid) {
			t.Errorf("expected invalid alias: %q", invalid)
		}
	}
}
