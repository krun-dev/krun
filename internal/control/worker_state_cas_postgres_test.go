package control

import (
	"context"
	"strings"
	"testing"

	"github.com/krun-dev/krun/internal/storage"
)

func confirmOperationAtCurrentEpoch(store *Store, ctx context.Context, id, pool string, revision int64) error {
	epoch, _, err := store.RuntimeGenerations(ctx, nil)
	if err != nil {
		return err
	}
	return store.ConfirmOperation(ctx, id, pool, storage.RuntimeOperationTarget{Epoch: epoch, Generation: revision})
}

func addOperationTestPlacement(st *State, op WorkerOperation) {
	st.Workers.Placements[workerPlacementKey(op.Worker, "default")] = WorkerPlacement{
		Worker: op.Worker, Organization: op.Organization, Pool: "default",
		NetworkProfile: "default", Role: "primary", State: "active",
		Revision: 1, Created: op.Created, Updated: op.Created,
	}
}

func TestPostgresOperationRejectsExpiredClaimAfterTakeover(t *testing.T) {
	store := postgresTestStore(t)
	ctx := t.Context()
	pool := postgresTestPool(store)
	op := WorkerOperation{
		ID: "op-fenced", Organization: "org-fenced", Worker: "svc-fenced",
		Environment: "production", Version: "rel-next", Kind: "publish", State: "queued",
		Created: now(), Steps: []WorkerStep{{Name: "artifact"}, {Name: "candidate"}, {Name: "commit"}, {Name: "synchronize"}},
	}
	if err := store.Update(ctx, PartitionWorkers, func(st *State) error {
		st.Workers.Workers[op.Worker] = Worker{Worker: op.Worker, Organization: op.Organization,
			Environments: map[string]WorkerEnvironment{"production": {Name: "production", Enabled: true}}}
		st.Workers.Operations[op.ID] = op
		addOperationTestPlacement(st, op)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	first, ok, err := store.ClaimOperation(ctx, op.ID, "replica-a")
	if !ok || err != nil {
		t.Fatalf("first claim: ok=%t err=%v", ok, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE krun_worker_operations SET claimed_at=now()-interval '61 seconds',
		reconcile_after=now() WHERE operation_id=$1`, op.ID); err != nil {
		t.Fatal(err)
	}
	if ok, err := store.RenewOperationClaim(ctx, first); ok || err != nil {
		t.Fatalf("expired claim renewed before takeover: ok=%t err=%v", ok, err)
	}
	second, ok, err := store.ClaimOperation(ctx, op.ID, "replica-b")
	if !ok || err != nil {
		t.Fatalf("takeover: ok=%t err=%v", ok, err)
	}
	if ok, err := store.CommitOperation(ctx, first); ok || err != nil {
		t.Fatalf("previous executor committed after takeover: ok=%t err=%v", ok, err)
	}
	if err := store.NoteClaimedOperation(ctx, first, "stale progress"); err != nil {
		t.Fatal(err)
	}
	if err := store.FailClaimedOperation(ctx, first, "stale failure"); err != nil {
		t.Fatal(err)
	}
	var state, message string
	if err := pool.QueryRow(ctx, `SELECT state,error FROM krun_worker_operations WHERE operation_id=$1`, op.ID).Scan(&state, &message); err != nil {
		t.Fatal(err)
	}
	if state != "validating" || message != "" {
		t.Fatalf("previous executor changed state or progress: %q %q", state, message)
	}
	if ok, err := store.RenewOperationClaim(ctx, second); !ok || err != nil {
		t.Fatalf("current claim could not renew: ok=%t err=%v", ok, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE krun_worker_operations SET reconcile_after=now()
		WHERE operation_id=$1`, op.ID); err != nil {
		t.Fatal(err)
	}
	third, ok, err := store.ClaimOperation(ctx, op.ID, "replica-b")
	if !ok || err != nil {
		t.Fatalf("same replica next attempt: ok=%t err=%v", ok, err)
	}
	if !third.StartedAt.Equal(first.StartedAt) {
		t.Fatal("a retry reset the validation deadline")
	}
	if ok, err := store.CommitOperation(ctx, second); ok || err != nil {
		t.Fatalf("stale attempt on the same replica committed: ok=%t err=%v", ok, err)
	}
	if ok, err := store.CommitOperation(ctx, third); !ok || err != nil {
		t.Fatalf("current attempt did not commit: ok=%t err=%v", ok, err)
	}
	if ok, err := store.CommitOperation(ctx, third); ok || err != nil {
		t.Fatalf("repeated commit changed state: ok=%t err=%v", ok, err)
	}
	if err := store.FailClaimedOperation(ctx, third, "late failure after commit"); err != nil {
		t.Fatal(err)
	}
	const edge = 5
	if _, err := pool.Exec(ctx, `UPDATE krun_worker_operations SET resource_generation=$2,resource_pool='default',resource_epoch=(SELECT value FROM krun_meta WHERE key='worker_config_epoch') WHERE operation_id=$1`, op.ID, edge); err != nil {
		t.Fatal(err)
	}
	if err := confirmOperationAtCurrentEpoch(store, ctx, op.ID, "default", 4); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT state FROM krun_worker_operations WHERE operation_id=$1`, op.ID).Scan(&state); err != nil || state != "committed" {
		t.Fatalf("wrong edge revision or late failure changed state: state=%q err=%v", state, err)
	}
	for range 2 {
		if err := confirmOperationAtCurrentEpoch(store, ctx, op.ID, "default", edge); err != nil {
			t.Fatal(err)
		}
	}
	var version string
	var revision, history int
	if err := pool.QueryRow(ctx, `SELECT confirmed_version_id,deployment_revision,
		(SELECT count(*) FROM krun_worker_history WHERE operation_id=$2)
		FROM krun_worker_environments WHERE worker_id=$1 AND env_name='production'`, op.Worker, op.ID).
		Scan(&version, &revision, &history); err != nil {
		t.Fatal(err)
	}
	if version != op.Version || revision != 1 || history != 1 {
		t.Fatalf("unexpected convergence: version=%q revision=%d history=%d", version, revision, history)
	}
}

func TestPostgresOperationConfirmationRequiresCurrentDeployment(t *testing.T) {
	store := postgresTestStore(t)
	ctx := t.Context()
	pool := postgresTestPool(store)
	op := WorkerOperation{ID: "op-ack", Worker: "svc-ack", Organization: "org-ack", Environment: "production",
		Version: "rel-ack", State: "committed", Kind: "publish", DeploymentRevision: 1, Created: now(),
		Steps: []WorkerStep{{Name: "artifact"}, {Name: "candidate"}, {Name: "commit"}, {Name: "synchronize"}}}
	if err := store.Update(ctx, PartitionWorkers, func(st *State) error {
		st.Workers.Workers[op.Worker] = Worker{Worker: op.Worker, Organization: op.Organization,
			Environments: map[string]WorkerEnvironment{"production": {Name: "production", Enabled: true, Version: op.Version, Revision: 2}}}
		st.Workers.Operations[op.ID] = op
		addOperationTestPlacement(st, op)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE krun_worker_operations SET resource_generation=5,resource_pool='default',resource_epoch=(SELECT value FROM krun_meta WHERE key='worker_config_epoch') WHERE operation_id=$1`, op.ID); err != nil {
		t.Fatal(err)
	}
	if err := confirmOperationAtCurrentEpoch(store, ctx, op.ID, "default", 5); err != nil {
		t.Fatal(err)
	}
	var state string
	if err := pool.QueryRow(ctx, `SELECT state FROM krun_worker_operations WHERE operation_id=$1`, op.ID).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if state != "committed" {
		t.Fatalf("stale deployment was confirmed: state=%q", state)
	}
}

func TestPostgresRollbackSupersedesUnconfirmedPublish(t *testing.T) {
	store := postgresTestStore(t)
	ctx := t.Context()
	pool := postgresTestPool(store)
	steps := []WorkerStep{{Name: "artifact"}, {Name: "candidate"}, {Name: "commit"}, {Name: "synchronize"}}
	publish := WorkerOperation{ID: "op-publish", Worker: "svc-rollback", Organization: "org-rollback",
		Environment: "production", Version: "rel-new", State: "queued", Kind: "publish", Steps: steps, Created: now()}
	if err := store.Update(ctx, PartitionWorkers, func(st *State) error {
		st.Workers.Workers[publish.Worker] = Worker{Worker: publish.Worker, Organization: publish.Organization,
			Environments: map[string]WorkerEnvironment{"production": {Name: "production", Enabled: true, Version: "rel-stable", Confirmed: "rel-stable"}}}
		st.Workers.Operations[publish.ID] = publish
		addOperationTestPlacement(st, publish)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	commit := func(id, replica string, edge int64) {
		t.Helper()
		claim, ok, err := store.ClaimOperation(ctx, id, replica)
		if err != nil || !ok {
			t.Fatalf("claim %s: ok=%t err=%v", id, ok, err)
		}
		if ok, err := store.CommitOperation(ctx, claim); err != nil || !ok {
			t.Fatalf("commit %s: ok=%t err=%v", id, ok, err)
		}
		if _, err := pool.Exec(ctx, `UPDATE krun_worker_operations SET resource_generation=$2,resource_pool='default',resource_epoch=(SELECT value FROM krun_meta WHERE key='worker_config_epoch') WHERE operation_id=$1`, id, edge); err != nil {
			t.Fatal(err)
		}
	}
	commit(publish.ID, "replica-a", 11)

	rollback := WorkerOperation{ID: "op-rollback", Worker: publish.Worker, Organization: publish.Organization,
		Environment: publish.Environment, Version: "rel-stable", ExpectedRevision: 1,
		State: "queued", Kind: "rollback", Steps: steps, Created: now()}
	if err := store.Update(ctx, PartitionWorkers, func(st *State) error {
		st.Workers.Operations[rollback.ID] = rollback
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	commit(rollback.ID, "replica-b", 12)

	// A restarted observer can resume the committed operation without a claim.
	if _, err := pool.Exec(ctx, `UPDATE krun_worker_operations SET reconcile_after=now()
		WHERE operation_id=$1`, rollback.ID); err != nil {
		t.Fatal(err)
	}
	if scheduled, err := store.ScheduleCommittedOperation(ctx, rollback.ID); err != nil || !scheduled {
		t.Fatalf("resume committed rollback: scheduled=%t err=%v", scheduled, err)
	}
	if err := confirmOperationAtCurrentEpoch(store, ctx, publish.ID, "default", 11); err != nil {
		t.Fatal(err)
	}
	if err := confirmOperationAtCurrentEpoch(store, ctx, rollback.ID, "default", 12); err != nil {
		t.Fatal(err)
	}
	snapshot, err := store.Open(ctx, PartitionWorkers)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Workers.Operations[publish.ID].State != "superseded" ||
		snapshot.Workers.Operations[rollback.ID].State != "available" {
		t.Fatal("late publish ACK changed the state after rollback")
	}
	env := snapshot.Workers.Workers[publish.Worker].Environments[publish.Environment]
	history := snapshot.Workers.Histories[publish.Worker+"/"+publish.Environment]
	if env.Confirmed != rollback.Version || env.Revision != 2 || len(history) != 1 || history[0].Operation != rollback.ID {
		t.Fatalf("unexpected rollback result: version=%q revision=%d history=%+v", env.Confirmed, env.Revision, history)
	}
}

func TestPostgresEnvironmentRemovalSupersedesCommittedDeployment(t *testing.T) {
	for _, mode := range []string{"disable and re-enable", "delete"} {
		t.Run(mode, func(t *testing.T) {
			store := postgresTestStore(t)
			ctx := t.Context()
			if _, err := postgresTestPool(store).Exec(ctx, `INSERT INTO krun_resources(resource_id,kind,org_id,name,locator) VALUES('svc-preview','worker','org-preview','svc-preview','svc-preview')`); err != nil {
				t.Fatal(err)
			}
			op := WorkerOperation{ID: "op-preview", Worker: "svc-preview", Organization: "org-preview",
				Environment: "preview", Version: "rel-preview", State: "committed", Kind: "publish",
				DeploymentRevision: 1, Created: now()}
			if err := store.Update(ctx, PartitionWorkers, func(st *State) error {
				st.Workers.Workers[op.Worker] = Worker{Worker: op.Worker, Organization: op.Organization,
					Environments: map[string]WorkerEnvironment{
						"preview": {Name: "preview", Enabled: true, Version: op.Version, Revision: 1},
					}}
				st.Workers.Operations[op.ID] = op
				addOperationTestPlacement(st, op)
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			setEnabled := func(enabled bool) {
				t.Helper()
				if err := store.Update(ctx, PartitionWorkers, func(st *State) error {
					worker := st.Workers.Workers[op.Worker]
					env := worker.Environments[op.Environment]
					env.Enabled = enabled
					env.ConfigRevision++
					worker.Environments[op.Environment] = env
					st.Workers.Workers[op.Worker] = worker
					return nil
				}); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "delete" {
				if err := store.Update(ctx, PartitionWorkers, func(st *State) error {
					worker := st.Workers.Workers[op.Worker]
					delete(worker.Environments, op.Environment)
					worker.PreviewRevision++
					st.Workers.Workers[op.Worker] = worker
					return nil
				}); err != nil {
					t.Fatal(err)
				}
			} else {
				setEnabled(false)
				setEnabled(true)
			}
			if err := confirmOperationAtCurrentEpoch(store, ctx, op.ID, "default", 5); err != nil {
				t.Fatal(err)
			}
			state, err := store.Open(ctx, PartitionWorkers)
			if err != nil {
				t.Fatal(err)
			}
			got := state.Workers.Operations[op.ID]
			if got.State != "superseded" || got.Finished == nil || len(state.Workers.Histories[op.Worker+"/"+op.Environment]) != 0 {
				t.Fatalf("retired environment deployment accepted a late ACK: %+v", got)
			}
		})
	}
}

func TestPostgresStaleSnapshotCannotReviveFinishedBuild(t *testing.T) {
	store := postgresTestStore(t)
	ctx := context.Background()
	if _, err := postgresTestPool(store).Exec(ctx, `INSERT INTO krun_workers
		(worker_id, org_id) VALUES ('svc-cas','org-cas')`); err != nil {
		t.Fatal(err)
	}
	if err := store.Update(ctx, PartitionWorkers, func(st *State) error {
		st.Workers.Builds["build-cas"] = WorkerBuild{
			ID: "build-cas", Organization: "org-cas", Worker: "svc-cas",
			Environment: "production", State: "queued", Created: now(),
		}
		st.Workers.BuildPrivate["build-cas"] = WorkerBuildPrivate{Actor: WorkerActor{User: "user", AuthVersion: 1}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if claimed, err := store.ClaimBuild(ctx, "build-cas", "replica-a"); err != nil || !claimed {
		t.Fatalf("claim: claimed=%t err=%v", claimed, err)
	}

	loaded := make(chan struct{})
	resume := make(chan struct{})
	staleResult := make(chan error, 1)
	go func() {
		staleResult <- store.Update(ctx, PartitionWorkers, func(st *State) error {
			build := st.Workers.Builds["build-cas"]
			close(loaded)
			<-resume
			build.Repository = &WorkerBuildRepository{WorkerRepositorySource: WorkerRepositorySource{ProviderID: "github", Repository: "owner/repo"}}
			st.Workers.Builds[build.ID] = build
			return nil
		})
	}()
	<-loaded
	if err := store.FinishBuild(ctx, "build-cas", "failed", "finished elsewhere", "", "log"); err != nil {
		t.Fatal(err)
	}
	close(resume)
	if err := <-staleResult; err == nil || !strings.Contains(err.Error(), "build changed") {
		t.Fatalf("stale snapshot write = %v, want CAS conflict", err)
	}

	var state string
	var active int
	if err := postgresTestPool(store).QueryRow(ctx, `SELECT state FROM krun_worker_builds WHERE build_id='build-cas'`).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if err := postgresTestPool(store).QueryRow(ctx, `SELECT active_build_count FROM krun_workers WHERE worker_id='svc-cas'`).Scan(&active); err != nil {
		t.Fatal(err)
	}
	if state != "failed" || active != 0 {
		t.Fatalf("stale snapshot revived build: state=%q active_build_count=%d", state, active)
	}
}

func TestPostgresStaleBuildOwnerCannotFinishAfterTakeover(t *testing.T) {
	store := postgresTestStore(t)
	ctx := context.Background()
	if _, err := postgresTestPool(store).Exec(ctx, `INSERT INTO krun_workers
		(worker_id, org_id) VALUES ('svc-owner','org-owner')`); err != nil {
		t.Fatal(err)
	}
	if err := store.Update(ctx, PartitionWorkers, func(st *State) error {
		st.Workers.Builds["build-owner"] = WorkerBuild{
			ID: "build-owner", Organization: "org-owner", Worker: "svc-owner",
			Environment: "production", State: "queued", Created: now(),
		}
		st.Workers.BuildPrivate["build-owner"] = WorkerBuildPrivate{Actor: WorkerActor{User: "user", AuthVersion: 1}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if claimed, err := store.ClaimBuild(ctx, "build-owner", "replica-old"); err != nil || !claimed {
		t.Fatalf("old claim: claimed=%t err=%v", claimed, err)
	}
	if _, err := postgresTestPool(store).Exec(ctx, `UPDATE krun_worker_builds SET claimed_at=now()-interval '2 minutes'
		WHERE build_id='build-owner'`); err != nil {
		t.Fatal(err)
	}
	if claimed, err := store.ClaimBuild(ctx, "build-owner", "replica-new"); err != nil || !claimed {
		t.Fatalf("takeover: claimed=%t err=%v", claimed, err)
	}
	if err := store.SetClaimedBuildLogKey(ctx, "build-owner", "replica-old", "stale-log"); err == nil {
		t.Fatal("stale owner published log")
	}
	if err := store.SetClaimedBuildLogKey(ctx, "build-owner", "replica-new", "live-log"); err != nil {
		t.Fatal(err)
	}
	if err := store.FinishClaimedBuild(ctx, "build-owner", "replica-old", "failed", "stale", "", "stale"); err != nil {
		t.Fatal(err)
	}
	var state, owner string
	var active int
	if err := postgresTestPool(store).QueryRow(ctx, `SELECT state, claimed_by FROM krun_worker_builds WHERE build_id='build-owner'`).Scan(&state, &owner); err != nil {
		t.Fatal(err)
	}
	if err := postgresTestPool(store).QueryRow(ctx, `SELECT active_build_count FROM krun_workers WHERE worker_id='svc-owner'`).Scan(&active); err != nil {
		t.Fatal(err)
	}
	if state != "building" || owner != "replica-new" || active != 1 {
		t.Fatalf("stale owner finished build: state=%q owner=%q active=%d", state, owner, active)
	}
	if err := store.FinishClaimedBuild(ctx, "build-owner", "replica-new", "failed", "expected", "", "new"); err != nil {
		t.Fatal(err)
	}
	if err := postgresTestPool(store).QueryRow(ctx, `SELECT state FROM krun_worker_builds WHERE build_id='build-owner'`).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if err := postgresTestPool(store).QueryRow(ctx, `SELECT active_build_count FROM krun_workers WHERE worker_id='svc-owner'`).Scan(&active); err != nil {
		t.Fatal(err)
	}
	if state != "failed" || active != 0 {
		t.Fatalf("current owner did not finish: state=%q active=%d", state, active)
	}
}
