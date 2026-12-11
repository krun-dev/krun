package control

import (
	"context"

	"testing"
	"time"

	"github.com/krun-dev/krun/internal/securetoken"
	workerapp "github.com/krun-dev/krun/internal/workers"
)

func TestPostgresAssetUploadCapabilityAndRetention(t *testing.T) {
	store := postgresTestStore(t)
	ctx := context.Background()
	controller := &workerapp.Controller{Service: &workerapp.Service{Store: store}}
	raw := []byte("fixture")
	hash := workerapp.AssetUploadHash("fixture.txt", raw)
	out, err := controller.StartAssetUpload(ctx, workerapp.WorkerRef{Organization: "tenant", Worker: "worker"}, map[string]workerapp.AssetUploadFile{"/fixture.txt": {Hash: hash, Size: len(raw)}, "/copy.txt": {Hash: hash, Size: len(raw)}})
	if err != nil {
		t.Fatal(err)
	}
	a, err := store.WorkerAssetSession(ctx, "tenant", securetoken.Digest(out.Token), false)
	if err != nil || len(a.Files) != 2 {
		t.Fatal(a, err)
	}
	if err = store.MarkWorkerAssetUploaded(ctx, a.ID, hash, "text/plain"); err != nil {
		t.Fatal(err)
	}
	complete, err := controller.CompleteAssetUpload(ctx, "tenant", out.Token)
	if err != nil || complete == "" {
		t.Fatal("upload did not complete", err)
	}
	loaded, err := store.WorkerAssetSession(ctx, "tenant", securetoken.Digest(complete), true)
	if err != nil || !loaded.Files[0].Uploaded || !loaded.Files[1].Uploaded {
		t.Fatal(loaded, err)
	}
	pool := postgresTestPool(store)
	if _, err = pool.Exec(ctx, `UPDATE krun_worker_asset_sessions SET created_at=now()-interval '2 hours',expires_at=now()-interval '1 hour'`); err != nil {
		t.Fatal(err)
	}
	if _, err = store.WorkerAssetSession(ctx, "tenant", securetoken.Digest(out.Token), false); err == nil {
		t.Fatal("expired session accepted")
	}
	if err = store.RetainExpired(ctx); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"krun_worker_asset_sessions", "krun_worker_asset_session_files"} {
		var n int
		if err = pool.QueryRow(ctx, "SELECT count(*) FROM "+table).Scan(&n); err != nil || n != 0 {
			t.Fatal(table, n, err)
		}
	}
	// Staging objects retain their own cleanup inventory after session expiry.
	if _, err = pool.Exec(ctx, `UPDATE krun_worker_source_uploads SET created_at=now()-interval '25 hours'`); err != nil {
		t.Fatal(err)
	}
	garbage, err := store.GarbageWorkerSourceUploads(ctx, time.Now().Add(-24*time.Hour), 100)
	if err != nil || len(garbage) != 1 || garbage[0].Key != a.Files[0].ObjectKey {
		t.Fatal("staging GC inventory lost", garbage, err)
	}
}
