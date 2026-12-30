package storage

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/securetoken"
	"github.com/krun-dev/krun/internal/testpgx"
)

func seedInstanceTestStore(t *testing.T) *Store {
	t.Helper()
	s := postgresTestStore(t)
	ctx := t.Context()

	if err := s.Update(ctx, PartitionIAM, func(st *domain.State) error {
		st.Organizations["org-inst"] = domain.Organization{ID: "org-inst", Name: "Org Inst"}
		st.Workspaces["ws-inst"] = domain.Workspace{ID: "ws-inst", Organization: "org-inst", Name: "WS Inst"}
		st.Resources["w-inst"] = domain.Resource{ID: "w-inst", Kind: "worker", Organization: "org-inst", Workspace: "ws-inst", Name: "Worker", Locator: "w-inst"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	ts := time.Now().UTC()
	if err := s.Update(ctx, PartitionWorkers, func(st *domain.State) error {
		st.Workers.Artifacts["art-1"] = domain.WorkerArtifact{
			ID: "art-1", Organization: "ws-inst", State: "finalized", Profile: "default",
			ArchiveDigest: "a", ManifestDigest: "m", ModuleDigest: "d", CompatibilityDate: "2026-09-28", Created: ts,
		}
		st.Workers.Workers["w-inst"] = domain.Worker{
			Worker: "w-inst", Organization: "ws-inst", NetworkProfile: "default",
			Environments: map[string]domain.WorkerEnvironment{
				"production": {
					Name: "production", InstanceID: "prv_prod000000000000000000000001", Enabled: true, ConfigRevision: 1, Revision: 1,
					Variables: map[string]any{}, SecretVersions: map[string]string{},
				},
				"pr-1": {
					Name: "pr-1", InstanceID: "prv_prev000000000000000000000001", Enabled: true, ConfigRevision: 1, Revision: 1,
					Variables: map[string]any{}, SecretVersions: map[string]string{},
				},
			},
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestEnvironmentInstanceDefaultsAndConstraints(t *testing.T) {
	s := seedInstanceTestStore(t)
	ctx := t.Context()

	// Inserting an environment without instance_id receives a prv_-prefixed default.
	if _, err := s.pool.Exec(ctx, `INSERT INTO krun_worker_environments(worker_id,env_name) VALUES ('w-inst','default-id')`); err != nil {
		t.Fatal(err)
	}
	var inst string
	if err := s.pool.QueryRow(ctx, `SELECT instance_id FROM krun_worker_environments WHERE worker_id='w-inst' AND env_name='default-id'`).Scan(&inst); err != nil {
		t.Fatal(err)
	}
	if !securetoken.IsEnvInstanceID(inst) || len(inst) <= len(securetoken.EnvInstanceIDPrefix) {
		t.Fatalf("new environment must receive prv_-prefixed instance_id, got %q", inst)
	}

	// CHECK constraint rejects empty or non-prv_ instance_id on non-template environments.
	if _, err := s.pool.Exec(ctx, `INSERT INTO krun_worker_environments(worker_id,env_name,instance_id) VALUES ('w-inst','bad-empty','')`); err == nil {
		t.Fatal("expected CHECK constraint to reject empty instance_id on preview")
	}
	if _, err := s.pool.Exec(ctx, `INSERT INTO krun_worker_environments(worker_id,env_name,instance_id) VALUES ('w-inst','@previews-base','prv_shouldnotexist')`); err == nil {
		t.Fatal("expected CHECK constraint to reject non-empty instance_id on @previews-base")
	}
	// CHECK constraint rejects Preview versions without a valid prv_ env_instance_id.
	if _, err := s.pool.Exec(ctx, `INSERT INTO krun_worker_versions(version_id,org_id,worker_id,env_name,env_instance_id,artifact_id) VALUES ('v-bad-pr','ws-inst','w-inst','pr-1','','art-1')`); err == nil {
		t.Fatal("expected CHECK constraint to reject empty env_instance_id on preview version")
	}
}

func TestEnvironmentInstanceLookupDisjointNamespace(t *testing.T) {
	s := seedInstanceTestStore(t)
	ctx := t.Context()

	if name, ok, err := s.WorkerEnvironmentName(ctx, "w-inst", "prv_prev000000000000000000000001"); err != nil || !ok || name != "pr-1" {
		t.Fatalf("expected prv_ instance_id lookup to resolve pr-1, got name=%q ok=%v err=%v", name, ok, err)
	}
	if name, ok, err := s.WorkerEnvironmentName(ctx, "w-inst", "pr-1"); err != nil || !ok || name != "pr-1" {
		t.Fatalf("expected legacy preview name lookup to resolve pr-1, got name=%q ok=%v err=%v", name, ok, err)
	}
	if _, ok, err := s.WorkerEnvironmentName(ctx, "w-inst", "prv_nonexistent"); err != nil || ok {
		t.Fatalf("expected unknown prv_ lookup to miss, got ok=%v err=%v", ok, err)
	}
}

func TestEnvironmentInstanceCAS(t *testing.T) {
	s := seedInstanceTestStore(t)
	ctx := t.Context()

	var before *domain.State
	if err := s.View(ctx, PartitionWorkers, func(st *domain.State) error {
		before = st
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Concurrently replace pr-1 in DB with a newly recreated instance_id having
	// identical config_revision/deployment_revision/version_id.
	if _, err := s.pool.Exec(ctx, `UPDATE krun_worker_environments SET instance_id='prv_recreated0000000000000000002' WHERE worker_id='w-inst' AND env_name='pr-1'`); err != nil {
		t.Fatal(err)
	}

	afterDelete, err := domain.CloneState(before)
	if err != nil {
		t.Fatal(err)
	}
	wDel := afterDelete.Workers.Workers["w-inst"]
	delete(wDel.Environments, "pr-1")
	wDel.PreviewRevision++
	afterDelete.Workers.Workers["w-inst"] = wDel
	err = s.persistWorkers(ctx, before, afterDelete, nil)
	var prob *domain.APIError
	if !errors.As(err, &prob) || prob.HTTPStatus() != 409 {
		t.Fatalf("stale DELETE against recreated instance_id should fail with 409, got %v", err)
	}

	afterUpdate, err := domain.CloneState(before)
	if err != nil {
		t.Fatal(err)
	}
	wUpd := afterUpdate.Workers.Workers["w-inst"]
	envUpd := wUpd.Environments["pr-1"]
	envUpd.ConfigRevision++
	wUpd.Environments["pr-1"] = envUpd
	afterUpdate.Workers.Workers["w-inst"] = wUpd
	err = s.persistWorkers(ctx, before, afterUpdate, nil)
	if !errors.As(err, &prob) || prob.HTTPStatus() != 409 {
		t.Fatalf("stale UPDATE against recreated instance_id should fail with 409, got %v", err)
	}

	var inst string
	if err := s.pool.QueryRow(ctx, `SELECT instance_id FROM krun_worker_environments WHERE worker_id='w-inst' AND env_name='pr-1'`).Scan(&inst); err != nil {
		t.Fatal(err)
	}
	if inst != "prv_recreated0000000000000000002" {
		t.Fatalf("recreated preview row was altered: instance_id=%q", inst)
	}
}

func TestMigration0009To0010MaintenanceBoundary(t *testing.T) {
	ctx := t.Context()
	schema := testpgx.NewSchema(t, "krun_mig_0010_inst")
	pool, err := openPostgresPool(ctx, schema.DSN)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	ms, err := sqlMigrations()
	if err != nil {
		t.Fatal(err)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if err = createMigrationLedger(ctx, tx); err != nil {
		t.Fatal(err)
	}
	if err = applyPendingMigrations(ctx, tx, ms[:9]); err != nil {
		t.Fatalf("apply 0001..0009: %v", err)
	}
	if _, err = tx.Exec(ctx, `
		INSERT INTO krun_organizations(org_id,name) VALUES ('org-m','Org M');
		INSERT INTO krun_workspaces(workspace_id,org_id,name) VALUES ('ws-m','org-m','WS M');
		INSERT INTO krun_resources(resource_id,workspace_id,kind,org_id,name) VALUES ('w-m','ws-m','worker','org-m','W M');
		INSERT INTO krun_workers(worker_id,org_id) VALUES ('w-m','ws-m');
		INSERT INTO krun_worker_environments(worker_id,env_name,version_id,confirmed_version_id) VALUES
			('w-m','production','v-prod','v-prod'),
			('w-m','pr-1','v-pr-live','v-pr-live'),
			('w-m','@previews-base','','');
		INSERT INTO krun_worker_versions(version_id,org_id,worker_id,env_name,artifact_id) VALUES
			('v-prod','ws-m','w-m','production','art-1'),
			('v-prod-old','ws-m','w-m','production','art-1'),
			('v-pr-live','ws-m','w-m','pr-1','art-1');
		INSERT INTO krun_worker_configurations(configuration_id,org_id,worker_id,env_name,name) VALUES
			('cfg-pr-1','ws-m','w-m','pr-1','saved-pr');
	`); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	for _, traffic := range []bool{false, true} {
		s, err := openStore(ctx, schema.DSN, RepositoryTokenKeys{}, traffic)
		if err == nil {
			s.Close()
			t.Fatalf("opened 0009 with traffic=%t", traffic)
		}
		if !strings.Contains(err.Error(), "pending schema migrations") {
			t.Fatalf("unexpected 0009 startup error: %v", err)
		}
	}

	// 1. Online-only migration must reject 0010_maintenance_*.
	if applied, err := MigrateSchemaOnline(ctx, schema.DSN); applied || err == nil || !strings.Contains(err.Error(), "requires a maintenance window") {
		t.Fatalf("MigrateSchemaOnline must reject 0010 maintenance migration: applied=%t err=%v", applied, err)
	}

	// 2. Maintenance migration must refuse while any legacy Preview environment,
	// orphaned Preview version, or orphaned Preview configuration remains.
	if applied, err := MigrateSchema(ctx, schema.DSN); applied || err == nil || !strings.Contains(err.Error(), "clearing legacy preview data") {
		t.Fatalf("MigrateSchema must reject surviving preview environment: applied=%t err=%v", applied, err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM krun_worker_environments WHERE env_name='pr-1'`); err != nil {
		t.Fatal(err)
	}
	if applied, err := MigrateSchema(ctx, schema.DSN); applied || err == nil || !strings.Contains(err.Error(), "clearing legacy preview data") {
		t.Fatalf("MigrateSchema must reject orphaned preview version/config: applied=%t err=%v", applied, err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM krun_worker_versions WHERE env_name='pr-1'`); err != nil {
		t.Fatal(err)
	}
	if applied, err := MigrateSchema(ctx, schema.DSN); applied || err == nil || !strings.Contains(err.Error(), "clearing legacy preview data") {
		t.Fatalf("MigrateSchema must reject orphaned preview configuration: applied=%t err=%v", applied, err)
	}

	// 3. After clearing legacy Preview data, MigrateSchema succeeds and preserves
	// production + @previews-base intact.
	if _, err := pool.Exec(ctx, `DELETE FROM krun_worker_configurations WHERE env_name='pr-1'`); err != nil {
		t.Fatal(err)
	}
	if applied, err := MigrateSchema(ctx, schema.DSN); err != nil || !applied {
		t.Fatalf("MigrateSchema after clearing legacy previews: applied=%t err=%v", applied, err)
	}

	// 4. Older 0009 binaries must refuse to serve against 0010_maintenance_*.
	checkTx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer checkTx.Rollback(ctx)
	if err := checkServingMigrationLedger(ctx, checkTx, ms[:9]); err == nil {
		t.Fatal("expected 0009 binary ledger check to reject 0010 maintenance migration")
	}

	var prodInst, baseInst string
	if err := pool.QueryRow(ctx, `SELECT instance_id FROM krun_worker_environments WHERE worker_id='w-m' AND env_name='production'`).Scan(&prodInst); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT instance_id FROM krun_worker_environments WHERE worker_id='w-m' AND env_name='@previews-base'`).Scan(&baseInst); err != nil {
		t.Fatal(err)
	}
	if !securetoken.IsEnvInstanceID(prodInst) {
		t.Fatalf("expected prv_ instance_id on production, got %q", prodInst)
	}
	if baseInst != "" {
		t.Fatalf("expected @previews-base instance_id to remain empty, got %q", baseInst)
	}

	for _, versionID := range []string{"v-prod", "v-prod-old"} {
		var got string
		if err := pool.QueryRow(ctx, `SELECT env_instance_id FROM krun_worker_versions WHERE version_id=$1`, versionID).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != prodInst {
			t.Fatalf("version %s env_instance_id=%q, want %q", versionID, got, prodInst)
		}
	}
}

func TestCommitOperationRequiresPreviewTargets(t *testing.T) {
	const current = "prv_prev000000000000000000000001"
	const stale = "prv_deleted"
	for _, tc := range []struct {
		name       string
		primary    string
		candidate  string
		wantCommit bool
	}{
		{"both current", current, current, true},
		{"stale primary", stale, current, false},
		{"stale candidate", current, stale, false},
		{"missing primary", "", current, false},
		{"missing candidate", current, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := seedInstanceTestStore(t)
			ctx := t.Context()
			_, err := s.pool.Exec(ctx, `INSERT INTO krun_worker_versions
				(version_id, org_id, worker_id, env_name, env_instance_id, artifact_id)
				SELECT id, 'ws-inst', 'w-inst', 'pr-1', owner, 'art-1'
				FROM (VALUES ('primary', $1::text), ('candidate', $2::text)) AS targets(id, owner)
				WHERE owner <> ''`, tc.primary, tc.candidate)
			if err != nil {
				t.Fatal(err)
			}
			_, err = s.pool.Exec(ctx, `INSERT INTO krun_worker_operations
				(operation_id, kind, org_id, worker_id, env_name, state, version_id,
				 expected_revision, candidate_version_id, candidate_weight)
				VALUES ('op', 'publish', 'ws-inst', 'w-inst', 'pr-1', 'queued', 'primary', 1, 'candidate', 10000)`)
			if err != nil {
				t.Fatal(err)
			}

			claim, ok, err := s.ClaimOperation(ctx, "op", "replica")
			if err != nil || !ok {
				t.Fatalf("claim: ok=%t err=%v", ok, err)
			}
			committed, err := s.CommitOperation(ctx, claim)
			if err != nil || committed != tc.wantCommit {
				t.Fatalf("commit: got %t, want %t, err=%v", committed, tc.wantCommit, err)
			}

			var primary, candidate, state string
			var revision int
			err = s.pool.QueryRow(ctx, `SELECT e.version_id, e.candidate_version_id, e.deployment_revision, o.state
				FROM krun_worker_environments e JOIN krun_worker_operations o USING (worker_id, env_name)
				WHERE o.operation_id='op'`).Scan(&primary, &candidate, &revision, &state)
			if err != nil {
				t.Fatal(err)
			}
			if tc.wantCommit {
				if primary != "primary" || candidate != "candidate" || revision != 2 || state != "committed" {
					t.Fatalf("unexpected committed state: %q %q revision=%d state=%q", primary, candidate, revision, state)
				}
			} else if primary != "" || candidate != "" || revision != 1 || state != "failed" {
				t.Fatalf("unexpected rejected state: %q %q revision=%d state=%q", primary, candidate, revision, state)
			}
		})
	}
}

func TestTrafficRequiresInitializedCompatibleSchema(t *testing.T) {
	ctx := t.Context()
	dsn := testpgx.NewSchema(t, "krun_traffic").DSN
	requireRejected := func(reason string) {
		t.Helper()
		s, err := OpenTraffic(ctx, dsn, RepositoryTokenKeys{})
		if err == nil {
			s.Close()
			t.Fatalf("traffic listener started despite %q", reason)
		}
		if !strings.Contains(err.Error(), reason) {
			t.Fatalf("expected %q, got %v", reason, err)
		}
	}
	requireRejected("require an initialized database")
	admin, err := Open(ctx, dsn, RepositoryTokenKeys{})
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	traffic, err := OpenTraffic(ctx, dsn, RepositoryTokenKeys{})
	if err != nil {
		t.Fatal(err)
	}
	traffic.Close()
	if _, err := admin.pool.Exec(ctx, "UPDATE krun_schema_migrations SET checksum='bad' WHERE version=1"); err != nil {
		t.Fatal(err)
	}
	requireRejected("migration history does not match")
}

func TestRuntimeVersionOmitsEnvironmentInstanceID(t *testing.T) {
	s := seedInstanceTestStore(t)
	ctx := t.Context()
	if _, err := s.pool.Exec(ctx, `
		INSERT INTO krun_worker_placements(worker_id,pool_id,org_id,network_profile,role,state,revision,created_at,updated_at)
		VALUES('w-inst','default','ws-inst','default','primary','active',1,now(),now());
		INSERT INTO krun_worker_versions(version_id,org_id,worker_id,env_name,env_instance_id,artifact_id)
		SELECT 'v-pr','ws-inst',worker_id,env_name,instance_id,'art-1' FROM krun_worker_environments
		WHERE worker_id='w-inst' AND env_name='pr-1'`); err != nil {
		t.Fatal(err)
	}
	row := s.pool.QueryRow(ctx, "SELECT "+workerVersionColumns+" FROM krun_worker_versions WHERE version_id='v-pr'")
	managed, err := scanWorkerVersion(row)
	if err != nil || managed.EnvInstanceID == "" {
		t.Fatalf("management version missing instance ID: %v", err)
	}
	v, a, err := s.RuntimeVersion(ctx, managed.ID, "default")
	if err != nil || v.ID != managed.ID || v.EnvInstanceID != "" || a.ID != "art-1" {
		t.Fatalf("unexpected Runtime version %q instance %q artifact %q: %v", v.ID, v.EnvInstanceID, a.ID, err)
	}
	ref := domain.ResourceRef{Kind: "version", ID: managed.ID}
	_, resources, err := s.RuntimeResources(ctx, "default", []domain.ResourceRef{ref})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range resources {
		if r.Key() == ref.Key() && !r.Deleted {
			var descriptor domain.WorkerVersion
			if err := json.Unmarshal(r.Payload, &descriptor); err != nil {
				t.Fatal(err)
			}
			if descriptor.ID != managed.ID || descriptor.EnvInstanceID != "" || strings.Contains(string(r.Payload), "env_instance_id") {
				t.Fatal("invalid Runtime version descriptor")
			}
			return
		}
	}
	t.Fatal("missing Runtime version descriptor")
}
