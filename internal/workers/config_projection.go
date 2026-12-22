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
	mode := config.PreviewMode()
	if mode == appconfig.PreviewSubdomain {
		mode = ""
	} // Preserve the catalogue digest on default upgrades.
	raw, err := json.Marshal(struct {
		WorkspaceOnly     bool
		Pools             []appconfig.WorkerRuntimePool
		Domains           []appconfig.WorkerDomain
		Profiles          []appconfig.WorkerNetworkProfile
		CustomPreviewMode string `json:",omitempty"`
	}{
		WorkspaceOnly: true, Pools: config.RuntimePools, Domains: config.Domains, Profiles: config.NetworkProfiles,
		CustomPreviewMode: mode,
	})
	if err != nil {
		return err
	}
	return store.EnsureRuntimeCatalogue(ctx, workerartifact.BytesDigest(raw))
}
