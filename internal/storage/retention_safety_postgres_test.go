package storage

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/krun-dev/krun/internal/domain"
)

func TestVersionPinProtectsDeploymentFromConcurrentRetention(t *testing.T) {
	store := postgresTestStore(t)
	ctx := context.Background()
	oldTime := time.Now().UTC().Add(-40 * 24 * time.Hour)
	digest := strings.Repeat("d", 64)
	artID := "art-" + digest
	verID := "rel-old-version-1"

	_, err := store.pool.Exec(ctx, `INSERT INTO krun_resources (resource_id, org_id, kind, name, locator)
		VALUES ('w-pin','ws-1','worker','pin-worker','pin-worker')`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.pool.Exec(ctx, `INSERT INTO krun_workers (worker_id, org_id) VALUES ('w-pin','ws-1')`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.pool.Exec(ctx, `INSERT INTO krun_worker_environments (worker_id, env_name, enabled) VALUES ('w-pin','production',true)`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.pool.Exec(ctx, `INSERT INTO krun_worker_artifacts
		(artifact_id, org_id, state, profile, archive_digest, manifest_digest, module_digest, compatibility_date, compatibility_flags, size_bytes, object_key, storage_location, bucket, created_at)
		VALUES ($1,'ws-1','finalized','workerd-bundle-v2',$2,'m1','mod1','2026-01-01','[]'::jsonb,128,$3,'loc-1','bucket-1',$4)`,
		artID, digest, "v1/ws-1/sha256/"+digest+"/bundle.tar.gz", oldTime)
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.pool.Exec(ctx, `INSERT INTO krun_worker_versions
		(version_id, org_id, worker_id, env_name, artifact_id, created_at)
		VALUES ($1,'ws-1','w-pin','production',$2,$3)`, verID, artID, oldTime)
	if err != nil {
		t.Fatal(err)
	}

	// Case 1: Publish transaction pins version first and stays open while
	// RetainExpired runs concurrently. Retention must wait on the version row
	// lock and skip deleting it once publish commits.
	tx, err := store.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)

	before := domain.NewState()
	after := domain.NewState()
	nowTS := time.Now().UTC()
	after.Workers.Deployments["dep-pin-1"] = domain.WorkerDeployment{
		ID:           "dep-pin-1",
		Organization: "ws-1",
		Worker:       "w-pin",
		Environment:  "production",
		Version:      verID,
		Operation:    "op-pin-1",
		Created:      nowTS,
		Expires:      nowTS.Add(24 * time.Hour),
	}
	after.Workers.Operations["op-pin-1"] = domain.WorkerOperation{
		ID:           "op-pin-1",
		Kind:         "publish",
		Organization: "ws-1",
		Worker:       "w-pin",
		Environment:  "production",
		State:        "queued",
		Version:      verID,
		Created:      nowTS,
	}
	if err := writeWorkersDiff(ctx, tx, before, after); err != nil {
		t.Fatalf("writeWorkersDiff failed: %v", err)
	}

	retCh := make(chan error, 1)
	go func() {
		retCh <- store.RetainExpired(ctx)
	}()

	select {
	case err := <-retCh:
		t.Fatalf("RetainExpired finished before publish tx committed (err=%v); version row was not locked", err)
	case <-time.After(150 * time.Millisecond):
	}

	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("publish tx commit failed: %v", err)
	}
	if err := <-retCh; err != nil {
		t.Fatalf("RetainExpired error: %v", err)
	}

	var versionCount int
	var useRev int64
	if err := store.pool.QueryRow(ctx, `SELECT count(*), COALESCE(max(use_revision), 0) FROM krun_worker_versions WHERE version_id=$1`, verID).Scan(&versionCount, &useRev); err != nil {
		t.Fatal(err)
	}
	if versionCount != 1 || useRev == 0 {
		t.Fatalf("expected version to survive with bumped use_revision, got count=%d use_revision=%d", versionCount, useRev)
	}
	claimed, err := store.ClaimGarbageArtifact(ctx, artID, "gc-1", 0)
	if err != nil {
		t.Fatal(err)
	}
	if claimed {
		t.Fatal("ClaimGarbageArtifact succeeded while pinned version still exists")
	}

	// Case 2: If RetainExpired deletes an expired unreferenced version first,
	// a subsequent publish referencing it must fail with VERSION_UNAVAILABLE.
	verID2 := "rel-old-version-2"
	_, err = store.pool.Exec(ctx, `INSERT INTO krun_worker_versions
		(version_id, org_id, worker_id, env_name, artifact_id, created_at)
		VALUES ($1,'ws-1','w-pin','production',$2,$3)`, verID2, artID, oldTime)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.RetainExpired(ctx); err != nil {
		t.Fatalf("RetainExpired failed: %v", err)
	}

	tx2, err := store.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx2.Rollback(ctx)
	after2 := domain.NewState()
	after2.Workers.Deployments["dep-pin-2"] = domain.WorkerDeployment{
		ID:           "dep-pin-2",
		Organization: "ws-1",
		Worker:       "w-pin",
		Environment:  "production",
		Version:      verID2,
		Operation:    "op-pin-2",
		Created:      nowTS,
		Expires:      nowTS.Add(24 * time.Hour),
	}
	err = writeWorkersDiff(ctx, tx2, before, after2)
	var apiErr *domain.APIError
	if !errors.As(err, &apiErr) || apiErr.Code != "VERSION_UNAVAILABLE" {
		t.Fatalf("expected VERSION_UNAVAILABLE when version was already collected, got %v", err)
	}
}

func TestRetentionDoesNotDeleteConcurrentlyRenewedRecords(t *testing.T) {
	store := postgresTestStore(t)
	ctx := context.Background()
	past := time.Now().UTC().Add(-10 * time.Minute)
	future := time.Now().UTC().Add(24 * time.Hour)

	_, err := store.pool.Exec(ctx, `INSERT INTO krun_worker_environments (worker_id, env_name, enabled) VALUES ('w-renew','production',true)`)
	if err != nil {
		t.Fatal(err)
	}
	// Seed expired rows to be renewed concurrently plus one truly expired row per table.
	_, err = store.pool.Exec(ctx, `INSERT INTO krun_worker_address_claims (label, owner_kind, owner_id, expires_at)
		VALUES ('renew-label','worker','w-old',$1), ('expired-label','worker','w-gone',$1)`, past)
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.pool.Exec(ctx, `INSERT INTO krun_directory_grants (namespace, kind, target_id, user_id, role, expires_at)
		VALUES ('ns1','organization','t1','u-renew','member',$1), ('ns1','organization','t1','u-expired','member',$1)`, past)
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.pool.Exec(ctx, `INSERT INTO krun_worker_retained_assets (worker_id, env_name, version_id, expires_at, pending_seconds)
		VALUES ('w-renew','production','v-renew',$1,0), ('w-renew','production','v-expired',$1,0)`, past)
	if err != nil {
		t.Fatal(err)
	}

	tx, err := store.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)

	if err := claimWorkerAddress(ctx, tx, "renew-label", "worker", "w-new"); err != nil {
		t.Fatalf("claimWorkerAddress renew failed: %v", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO krun_directory_grants (namespace, kind, target_id, user_id, role, expires_at)
		VALUES ('ns1','organization','t1','u-renew','member',$1)
		ON CONFLICT (namespace,kind,target_id,user_id) DO UPDATE
		SET expires_at = GREATEST(krun_directory_grants.expires_at, EXCLUDED.expires_at)`, future); err != nil {
		t.Fatalf("directory grant renew failed: %v", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO krun_worker_retained_assets (worker_id, env_name, version_id, expires_at, pending_seconds)
		VALUES ('w-renew','production','v-renew', TIMESTAMPTZ '9999-12-31 00:00:00+00', 86401)
		ON CONFLICT (worker_id,env_name,version_id) DO UPDATE
		SET expires_at=excluded.expires_at, pending_seconds=excluded.pending_seconds`); err != nil {
		t.Fatalf("retained asset renew failed: %v", err)
	}

	retCh := make(chan error, 1)
	go func() {
		retCh <- store.RetainExpired(ctx)
	}()

	select {
	case err := <-retCh:
		t.Fatalf("RetainExpired finished before renewal tx committed (err=%v)", err)
	case <-time.After(150 * time.Millisecond):
	}

	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("renewal tx commit failed: %v", err)
	}
	if err := <-retCh; err != nil {
		t.Fatalf("RetainExpired failed: %v", err)
	}

	var addrKeep, addrDrop, grantKeep, grantDrop, assetKeep, assetDrop int
	_ = store.pool.QueryRow(ctx, `SELECT count(*) FROM krun_worker_address_claims WHERE label='renew-label' AND owner_id='w-new'`).Scan(&addrKeep)
	_ = store.pool.QueryRow(ctx, `SELECT count(*) FROM krun_worker_address_claims WHERE label='expired-label'`).Scan(&addrDrop)
	_ = store.pool.QueryRow(ctx, `SELECT count(*) FROM krun_directory_grants WHERE user_id='u-renew'`).Scan(&grantKeep)
	_ = store.pool.QueryRow(ctx, `SELECT count(*) FROM krun_directory_grants WHERE user_id='u-expired'`).Scan(&grantDrop)
	_ = store.pool.QueryRow(ctx, `SELECT count(*) FROM krun_worker_retained_assets WHERE version_id='v-renew'`).Scan(&assetKeep)
	_ = store.pool.QueryRow(ctx, `SELECT count(*) FROM krun_worker_retained_assets WHERE version_id='v-expired'`).Scan(&assetDrop)

	if addrKeep != 1 || addrDrop != 0 {
		t.Fatalf("address claims mismatch: keep=%d drop=%d", addrKeep, addrDrop)
	}
	if grantKeep != 1 || grantDrop != 0 {
		t.Fatalf("directory grants mismatch: keep=%d drop=%d", grantKeep, grantDrop)
	}
	if assetKeep != 1 || assetDrop != 0 {
		t.Fatalf("retained assets mismatch: keep=%d drop=%d", assetKeep, assetDrop)
	}
}

func TestRecreatedPreviewEnvironmentHistoryDoesNotCollide(t *testing.T) {
	store := postgresTestStore(t)
	ctx := context.Background()

	_, err := store.pool.Exec(ctx, `INSERT INTO krun_resources (resource_id, org_id, kind, name, locator)
		VALUES ('w-hist','ws-1','worker','hist-worker','hist-worker')`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.pool.Exec(ctx, `INSERT INTO krun_workers (worker_id, org_id) VALUES ('w-hist','ws-1')`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.pool.Exec(ctx, `INSERT INTO krun_worker_placements (worker_id, pool_id, org_id, network_profile, role, state)
		VALUES ('w-hist','pool-1','ws-1','default','primary','active')`)
	if err != nil {
		t.Fatal(err)
	}
	// Seed existing history from a deleted preview environment "pr-1" at revision 1.
	_, err = store.pool.Exec(ctx, `INSERT INTO krun_worker_history (worker_id, env_name, revision, version_id, operation_id, kind)
		VALUES ('w-hist','pr-1',1,'ver-old','op-old','publish')`)
	if err != nil {
		t.Fatal(err)
	}

	// Recreate preview environment "pr-1" with zero Revision; storage must
	// initialize deployment_revision and min_history_revision above existing history.
	before := domain.NewWorkerState()
	before.Workers["w-hist"] = domain.Worker{Worker: "w-hist", Organization: "ws-1", Environments: map[string]domain.WorkerEnvironment{}}
	after := domain.NewWorkerState()
	after.Workers["w-hist"] = domain.Worker{
		Worker:          "w-hist",
		Organization:    "ws-1",
		PreviewRevision: 1,
		Environments: map[string]domain.WorkerEnvironment{
			"pr-1": {Name: "pr-1", Enabled: true, ConfigRevision: 1, Variables: map[string]any{}, SecretVersions: map[string]string{}},
		},
	}
	tx, err := store.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeWorkers(ctx, tx, before, after); err != nil {
		tx.Rollback(ctx)
		t.Fatalf("writeWorkers failed: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	var depRev, minHistRev int
	if err := store.pool.QueryRow(ctx, `SELECT deployment_revision, min_history_revision FROM krun_worker_environments WHERE worker_id='w-hist' AND env_name='pr-1'`).Scan(&depRev, &minHistRev); err != nil {
		t.Fatal(err)
	}
	if depRev != 1 || minHistRev != 1 {
		t.Fatalf("expected deployment_revision=1 min_history_revision=1, got %d, %d", depRev, minHistRev)
	}

	_, err = store.pool.Exec(ctx, `INSERT INTO krun_worker_versions(version_id,org_id,worker_id,env_name,env_instance_id,artifact_id)
		SELECT 'ver-new','ws-1',worker_id,env_name,instance_id,'art-new'
		FROM krun_worker_environments WHERE worker_id='w-hist' AND env_name='pr-1'`)
	if err != nil {
		t.Fatal(err)
	}

	// Publish and confirm a new version on the recreated environment: revision
	// advances to 2 and records ver-new without colliding with ver-old at rev 1.
	_, err = store.pool.Exec(ctx, `INSERT INTO krun_worker_operations
		(operation_id, kind, org_id, worker_id, env_name, state, version_id, expected_revision, steps)
		VALUES ('op-new','publish','ws-1','w-hist','pr-1','queued','ver-new',1,'[{"name":"artifact","state":"pending"},{"name":"candidate","state":"pending"},{"name":"commit","state":"pending"},{"name":"synchronize","state":"pending"}]'::jsonb)`)
	if err != nil {
		t.Fatal(err)
	}
	claim, ok, err := store.ClaimOperation(ctx, "op-new", "replica-1")
	if err != nil || !ok {
		t.Fatalf("ClaimOperation failed: ok=%v err=%v", ok, err)
	}
	committed, err := store.CommitOperation(ctx, claim)
	if err != nil || !committed {
		t.Fatalf("CommitOperation failed: committed=%v err=%v", committed, err)
	}
	var epoch string
	if err := store.pool.QueryRow(ctx, `SELECT value FROM krun_meta WHERE key='worker_config_epoch'`).Scan(&epoch); err != nil {
		t.Fatal(err)
	}
	_, err = store.pool.Exec(ctx, `UPDATE krun_worker_operations SET resource_pool='pool-1', resource_generation=1, resource_epoch=$1 WHERE operation_id='op-new'`, epoch)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.ConfirmOperation(ctx, "op-new", "pool-1", RuntimeOperationTarget{Generation: 1, Epoch: epoch}); err != nil {
		t.Fatalf("ConfirmOperation failed: %v", err)
	}

	var confirmed, histVersion string
	if err := store.pool.QueryRow(ctx, `SELECT confirmed_version_id FROM krun_worker_environments WHERE worker_id='w-hist' AND env_name='pr-1'`).Scan(&confirmed); err != nil {
		t.Fatal(err)
	}
	if err := store.pool.QueryRow(ctx, `SELECT version_id FROM krun_worker_history WHERE worker_id='w-hist' AND env_name='pr-1' AND revision=2`).Scan(&histVersion); err != nil {
		t.Fatal(err)
	}
	if confirmed != "ver-new" || histVersion != "ver-new" {
		t.Fatalf("expected confirmed=ver-new and history rev 2=ver-new, got confirmed=%q hist=%q", confirmed, histVersion)
	}
}

func TestRetainWorkerScopesCleansAccessPoliciesAndTokens(t *testing.T) {
	store := postgresTestStore(t)
	ctx := context.Background()
	future := time.Now().UTC().Add(24 * time.Hour)

	_, err := store.pool.Exec(ctx, `INSERT INTO krun_resources (resource_id, org_id, kind, name, locator)
		VALUES ('w-access','ws-1','worker','access-worker','access-worker')`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.pool.Exec(ctx, `INSERT INTO krun_workers (worker_id, org_id) VALUES ('w-access','ws-1')`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.pool.Exec(ctx, `INSERT INTO krun_worker_environments (worker_id, env_name, enabled) VALUES ('w-access','production',true)`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.pool.Exec(ctx, `INSERT INTO krun_access_policies
		(worker_id, env_name, aud, mode, providers, allow_rules, exclude_rules, bypass_paths, identity_delivery, identity_fields, session_duration, policy_version)
		VALUES ('w-access','production','aud-1','authenticated','{}','[]'::jsonb,'[]'::jsonb,'{}','none','{}','1h',1)`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.pool.Exec(ctx, `INSERT INTO krun_access_service_tokens (client_id, worker_id, env_name, name, secret_hash, expires_at)
		VALUES ('cid-1','w-access','production','tok-1','hash-1',$1)`, future)
	if err != nil {
		t.Fatal(err)
	}

	// Simulate cfDeleteScript deleting only the IAM resource row.
	_, err = store.pool.Exec(ctx, `DELETE FROM krun_resources WHERE resource_id='w-access'`)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.retainWorkerScopes(ctx); err != nil {
		t.Fatalf("retainWorkerScopes failed: %v", err)
	}

	var policies, tokens int
	_ = store.pool.QueryRow(ctx, `SELECT count(*) FROM krun_access_policies WHERE worker_id='w-access'`).Scan(&policies)
	_ = store.pool.QueryRow(ctx, `SELECT count(*) FROM krun_access_service_tokens WHERE worker_id='w-access'`).Scan(&tokens)
	protected, err := store.HasProtectedEnvironments(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if policies != 0 || tokens != 0 || protected {
		t.Fatalf("expected access cleanup after worker deletion, got policies=%d tokens=%d protected=%v", policies, tokens, protected)
	}
}

func TestVersionPinProtectsServiceBindingFromConcurrentRetention(t *testing.T) {
	store := postgresTestStore(t)
	ctx := context.Background()
	oldTime := time.Now().UTC().Add(-40 * 24 * time.Hour)

	_, err := store.pool.Exec(ctx, `INSERT INTO krun_workers (worker_id, org_id) VALUES ('w-caller','ws-1'), ('w-target','ws-1')`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.pool.Exec(ctx, `INSERT INTO krun_worker_environments (worker_id, env_name, instance_id, enabled, config_revision)
		VALUES ('w-caller','production','prv_caller0000000000000000000001',true,1), ('w-target','production','prv_target0000000000000000000001',true,1)`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.pool.Exec(ctx, `INSERT INTO krun_worker_versions
		(version_id, org_id, worker_id, env_name, artifact_id, created_at)
		VALUES ('rel-bound-1','ws-1','w-target','production','art-1',$1)`, oldTime)
	if err != nil {
		t.Fatal(err)
	}

	tx, err := store.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)

	before := domain.NewState()
	before.Workers.Workers["w-caller"] = domain.Worker{
		Worker: "w-caller", Organization: "ws-1",
		Environments: map[string]domain.WorkerEnvironment{
			"production": {Name: "production", InstanceID: "prv_caller0000000000000000000001", Enabled: true, ConfigRevision: 1, Variables: map[string]any{}, SecretVersions: map[string]string{}},
		},
	}
	after := domain.NewState()
	after.Workers.Workers["w-caller"] = domain.Worker{
		Worker: "w-caller", Organization: "ws-1",
		Environments: map[string]domain.WorkerEnvironment{
			"production": {
				Name: "production", InstanceID: "prv_caller0000000000000000000001", Enabled: true, ConfigRevision: 2,
				Variables:      map[string]any{},
				SecretVersions: map[string]string{},
				ServiceBindings: map[string]domain.WorkerServiceBinding{
					"SVC": {Worker: "w-target", Environment: "production", Version: "rel-bound-1"},
				},
			},
		},
	}
	if err := writeWorkersDiff(ctx, tx, before, after); err != nil {
		t.Fatalf("writeWorkersDiff failed: %v", err)
	}

	retCh := make(chan error, 1)
	go func() {
		retCh <- store.RetainExpired(ctx)
	}()

	select {
	case err := <-retCh:
		t.Fatalf("RetainExpired finished before service binding tx committed (err=%v)", err)
	case <-time.After(150 * time.Millisecond):
	}

	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-retCh; err != nil {
		t.Fatal(err)
	}

	var count int
	if err := store.pool.QueryRow(ctx, `SELECT count(*) FROM krun_worker_versions WHERE version_id='rel-bound-1'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("expected service-bound version to survive concurrent retention, got count=%d", count)
	}
}
