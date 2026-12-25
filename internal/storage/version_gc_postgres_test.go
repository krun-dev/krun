package storage

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/krun-dev/krun/internal/domain"
)

func TestWriteVersionsPinsArtifactAgainstGCClaim(t *testing.T) {
	store := postgresTestStore(t)
	ctx := context.Background()
	oldTime := time.Now().UTC().Add(-40 * 24 * time.Hour)
	digest := strings.Repeat("a", 64)
	artID := "art-" + digest

	_, err := store.pool.Exec(ctx, `INSERT INTO krun_worker_artifacts
		(artifact_id, org_id, state, profile, archive_digest, manifest_digest, module_digest, compatibility_date, compatibility_flags, size_bytes, object_key, storage_location, bucket, created_at)
		VALUES ($1,'ws-1','finalized','workerd-bundle-v2',$2,'m1','mod1','2026-01-01','[]'::jsonb,128,$3,'loc-1','bucket-1',$4)`,
		artID, digest, "v1/ws-1/sha256/"+digest+"/bundle.tar.gz", oldTime)
	if err != nil {
		t.Fatal(err)
	}
	// Seed one old build referencing artID plus 100 newer completed builds so
	// retainWorkerScopes prunes the old build.
	_, err = store.pool.Exec(ctx, `INSERT INTO krun_worker_builds
		(build_id, org_id, worker_id, env_name, state, artifact_id, created_at, finished_at)
		VALUES ('bld-old','ws-1','w-1','production','succeeded',$1,$2,$2)`, artID, oldTime)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < WorkerBuildRetainPerWorker; i++ {
		ts := time.Now().UTC().Add(-time.Duration(WorkerBuildRetainPerWorker-i) * time.Minute)
		_, err = store.pool.Exec(ctx, `INSERT INTO krun_worker_builds
			(build_id, org_id, worker_id, env_name, state, artifact_id, created_at, finished_at)
			VALUES ($1,'ws-1','w-1','production','succeeded','art-other',$2,$2)`, fmt.Sprintf("bld-new-%03d", i), ts)
		if err != nil {
			t.Fatal(err)
		}
	}

	// Case A: Transaction A writes a new version referencing artID, holds the
	// transaction open while retainWorkerScopes prunes bld-old and GC tries to
	// claim artID. Because writeVersions bumps use_revision inside tx A, GC must
	// block until tx A commits and then fail to claim.
	txA, err := store.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer txA.Rollback(ctx)

	before := domain.NewWorkerState()
	after := domain.NewWorkerState()
	after.Versions["rel-overlap-1"] = domain.WorkerVersion{
		ID:                 "rel-overlap-1",
		Organization:       "ws-1",
		Worker:             "w-1",
		Environment:        "production",
		Artifact:           artID,
		Profile:            "workerd-bundle-v2",
		ArchiveDigest:      digest,
		ModuleDigest:       "mod1",
		CompatibilityDate:  "2026-01-01",
		CompatibilityFlags: []string{},
		Variables:          map[string]any{},
		Created:            time.Now().UTC(),
	}
	if err := writeVersions(ctx, txA, before, after); err != nil {
		t.Fatalf("writeVersions failed: %v", err)
	}

	if err := store.retainWorkerScopes(ctx); err != nil {
		t.Fatalf("retainWorkerScopes failed: %v", err)
	}

	type claimResult struct {
		claimed bool
		err     error
	}
	claimCh := make(chan claimResult, 1)
	go func() {
		claimed, err := store.ClaimGarbageArtifact(ctx, artID, "gc-replica-1", 0)
		claimCh <- claimResult{claimed: claimed, err: err}
	}()

	// Give GC a brief window to hit the row lock held by txA.
	select {
	case res := <-claimCh:
		t.Fatalf("ClaimGarbageArtifact returned before txA committed (claimed=%v err=%v); artifact row was not locked", res.claimed, res.err)
	case <-time.After(150 * time.Millisecond):
	}

	if err := txA.Commit(ctx); err != nil {
		t.Fatalf("txA commit failed: %v", err)
	}

	res := <-claimCh
	if res.err != nil {
		t.Fatalf("ClaimGarbageArtifact error: %v", res.err)
	}
	if res.claimed {
		t.Fatal("GC claimed artifact after version creation committed")
	}

	var state string
	var useRev int64
	if err := store.pool.QueryRow(ctx, `SELECT state, use_revision FROM krun_worker_artifacts WHERE artifact_id=$1`, artID).Scan(&state, &useRev); err != nil {
		t.Fatal(err)
	}
	if state != "finalized" || useRev != 1 {
		t.Fatalf("expected artifact finalized with use_revision=1, got state=%q use_revision=%d", state, useRev)
	}

	// Case B: If GC claims another unreferenced artifact first, writeVersions
	// must reject version creation with ARTIFACT_UNAVAILABLE.
	digest2 := strings.Repeat("b", 64)
	artID2 := "art-" + digest2
	_, err = store.pool.Exec(ctx, `INSERT INTO krun_worker_artifacts
		(artifact_id, org_id, state, profile, archive_digest, manifest_digest, module_digest, compatibility_date, compatibility_flags, size_bytes, object_key, storage_location, bucket, created_at)
		VALUES ($1,'ws-1','finalized','workerd-bundle-v2',$2,'m2','mod2','2026-01-01','[]'::jsonb,128,$3,'loc-1','bucket-1',$4)`,
		artID2, digest2, "v1/ws-1/sha256/"+digest2+"/bundle.tar.gz", oldTime)
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := store.ClaimGarbageArtifact(ctx, artID2, "gc-replica-1", 0)
	if err != nil || !claimed {
		t.Fatalf("expected GC claim on artID2 to succeed: claimed=%v err=%v", claimed, err)
	}

	txB, err := store.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer txB.Rollback(ctx)
	afterB := domain.NewWorkerState()
	afterB.Versions["rel-overlap-2"] = domain.WorkerVersion{
		ID:                 "rel-overlap-2",
		Organization:       "ws-1",
		Worker:             "w-1",
		Environment:        "production",
		Artifact:           artID2,
		Profile:            "workerd-bundle-v2",
		ArchiveDigest:      digest2,
		ModuleDigest:       "mod2",
		CompatibilityDate:  "2026-01-01",
		CompatibilityFlags: []string{},
		Variables:          map[string]any{},
		Created:            time.Now().UTC(),
	}
	err = writeVersions(ctx, txB, before, afterB)
	var apiErr *domain.APIError
	if !errors.As(err, &apiErr) || apiErr.Code != "ARTIFACT_UNAVAILABLE" {
		t.Fatalf("expected ARTIFACT_UNAVAILABLE when GC already claimed artifact, got %v", err)
	}
}

func TestRegisterAssetObjectsRejectsInvalidPrefixAndWrongOwner(t *testing.T) {
	store := postgresTestStore(t)
	ctx := context.Background()
	digest := strings.Repeat("c", 64)

	for _, bad := range []string{
		"",
		"pub/ws-1/w-1/",
		"pub/ws-1/w-1/" + digest,
		"pub/ws-1/w-1/" + digest + "/index.html",
		"v1/ws-1/w-1/" + digest + "/",
		"pub/ws-1/../" + digest + "/",
		"pub/ws-1/w-1/not-a-sha256/",
	} {
		if err := store.RegisterAssetObjects(ctx, "art-1", []string{bad}); err == nil {
			t.Fatalf("expected invalid asset prefix %q to be rejected", bad)
		}
	}

	valid := []string{
		"pub/ws-1/w-1/" + digest + "/",
		"int/ws-1/w-1/" + digest + "/",
	}
	if err := store.RegisterAssetObjects(ctx, "art-1", valid); err != nil {
		t.Fatalf("valid RegisterAssetObjects failed: %v", err)
	}
	// Idempotent re-registration for the same artifact succeeds.
	if err := store.RegisterAssetObjects(ctx, "art-1", valid); err != nil {
		t.Fatalf("idempotent RegisterAssetObjects failed: %v", err)
	}
	// Registering an already-owned prefix under a different artifact fails.
	if err := store.RegisterAssetObjects(ctx, "art-2", []string{valid[0]}); err == nil {
		t.Fatal("expected ownership conflict when another artifact registers an existing prefix")
	}
}
