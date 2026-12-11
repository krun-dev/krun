package workers

import (
	"context"
	"encoding/json"

	workerartifact "github.com/krun-dev/krun/internal/artifact"
	appconfig "github.com/krun-dev/krun/internal/config"
	storage "github.com/krun-dev/krun/internal/storage"
)

func EnsureWorkerConfigCatalogue(ctx context.Context, store *storage.Store, config *appconfig.WorkersConfig) error {
	raw, err := json.Marshal(struct {
		Pools    []appconfig.WorkerRuntimePool
		Domains  []appconfig.WorkerDomain
		Profiles []appconfig.WorkerNetworkProfile
	}{config.RuntimePools, config.Domains, config.NetworkProfiles})
	if err != nil {
		return err
	}
	return store.EnsureRuntimeCatalogue(ctx, workerartifact.BytesDigest(raw))
}
