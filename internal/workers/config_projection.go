package workers

import (
	"context"
	"encoding/json"

	workerartifact "github.com/krun-dev/krun/internal/artifact"
	appconfig "github.com/krun-dev/krun/internal/config"
	storage "github.com/krun-dev/krun/internal/storage"
)

func EnsureWorkerConfigCatalogue(ctx context.Context, store *storage.Store, config *appconfig.WorkersConfig) error {
	// Include the routing rule in the digest to invalidate pre-workspace
	// bindings even when no pool or domain settings changed during upgrade.
	raw, err := json.Marshal(struct {
		WorkspaceOnly bool
		Pools         []appconfig.WorkerRuntimePool
		Domains       []appconfig.WorkerDomain
		Profiles      []appconfig.WorkerNetworkProfile
	}{true, config.RuntimePools, config.Domains, config.NetworkProfiles})
	if err != nil {
		return err
	}
	return store.EnsureRuntimeCatalogue(ctx, workerartifact.BytesDigest(raw))
}
