package workers

import (
	"context"
	"time"

	"github.com/krun-dev/krun/internal/adapters/objectstore"
	workerartifact "github.com/krun-dev/krun/internal/artifact"
	"github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/securetoken"
)

func (w *Controller) ImportModules(ctx context.Context, ref WorkerRef, actor domain.WorkerActor, raw []byte) (domain.WorkerBuild, error) {
	return w.ImportModulesWithAssets(ctx, ref, actor, raw, nil)
}

func (w *Controller) ImportModulesWithAssets(ctx context.Context, ref WorkerRef, actor domain.WorkerActor, raw []byte, sources map[string]AssetSourceRef) (domain.WorkerBuild, error) {
	code, _, err := workerartifact.ParseWorkerArchiveWithLimits(raw, w.ArchiveLimits())
	if err != nil {
		return domain.WorkerBuild{}, err
	}
	at := time.Now().UTC()
	owner := "upload-" + securetoken.UUID()
	b := domain.WorkerBuild{ID: securetoken.NewID("bld"), Organization: ref.RuntimeNamespace(), Worker: ref.Worker, Environment: ref.Environment, State: "building", Assets: code.Assets, Entrypoint: code.MainModule, Profile: code.Profile, CompatibilityDate: code.CompatibilityDate, CompatibilityFlags: code.CompatibilityFlags, Created: at, ClaimedBy: owner, ClaimedAt: &at}
	if err = w.Service.Store.StartUploadedBuild(ctx, b, actor); err != nil {
		return b, err
	}
	defer func() {
		if err != nil {
			cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = w.Service.Store.FinishClaimedBuild(cleanup, b.ID, owner, "failed", "Module upload failed", "", "")
		}
	}()
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = w.S3.RemoveObject(cleanup, w.Config.ArtifactStorage.Bucket, WorkerUploadKey(b), objectstore.RemoveObjectOptions{})
	}()
	if err = w.EnsureBucket(ctx); err != nil {
		return b, err
	}
	if err = w.PutBytes(ctx, WorkerUploadKey(b), raw, objectstore.PutObjectOptions{ContentType: "application/gzip"}); err != nil {
		return b, err
	}
	artifact, err := w.FinalizeUploadedBuildWithAssets(ctx, b, owner, sources)
	if err != nil {
		return b, err
	}
	if err = w.FinishBuildArtifact(ctx, b, owner, artifact, "Bundled module upload accepted"); err != nil {
		return b, err
	}
	b.State = "succeeded"
	b.Artifact = artifact.ID
	return b, nil
}
