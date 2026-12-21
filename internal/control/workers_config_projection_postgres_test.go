package control

import (
	"context"

	"testing"

	appconfig "github.com/krun-dev/krun/internal/config"
	workerapp "github.com/krun-dev/krun/internal/workers"
)

func TestPostgresWorkerConfigProjectionUsesCompactReadModel(t *testing.T) {
	store := postgresTestStore(t)
	ctx := context.Background()
	seedPerformanceSites(t, store, 4)
	if _, err := postgresTestPool(store).Exec(ctx, `INSERT INTO krun_worker_operations(operation_id,kind,org_id,worker_id,env_name,state,steps,created_at) VALUES('broken','publish','ws-tenant','site-000002','production','failed','{}'::jsonb,now())`); err != nil {
		t.Fatal(err)
	}
	config := workerProjectionConfig([]appconfig.WorkerDomain{{ID: "internal", Types: []appconfig.WorkerDomainType{appconfig.WorkerDomainDefault}, Domain: "workers.test"}})
	projection, err := loadRouteProjection(ctx, store, []string{"site-000002"}, config)
	if err != nil || len(projection) != 1 || projection[0].Worker != "site-000002" {
		t.Fatalf("projection=%+v err=%v", projection, err)
	}
	// Prove the idle publisher does not read unrelated service data.
	controller := &workerapp.Controller{Service: (&Server{Store: store}).workerApplication(nil), Config: config}
	if _, err = controller.PublishRuntimeResources(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err = postgresTestPool(store).Exec(ctx, `UPDATE krun_worker_environments SET variables='[]'::jsonb`); err != nil {
		t.Fatal(err)
	}
	if _, err = controller.PublishRuntimeResources(ctx); err != nil {
		t.Fatalf("idle publisher read unrelated state: %v", err)
	}
}

func TestPostgresDirtyQueueCoversProjectionChanges(t *testing.T) {
	store := postgresTestStore(t)
	ctx := context.Background()
	seedPerformanceSites(t, store, 4)
	if _, err := postgresTestPool(store).Exec(ctx, `DELETE FROM worker_runtime_route_dirty`); err != nil {
		t.Fatal(err)
	}
	changes := []string{
		`UPDATE krun_workers SET domains='["internal"]'::jsonb WHERE worker_id='site-000002'`,
		`UPDATE krun_worker_placements SET state='draining' WHERE worker_id='site-000002'`,
		`DELETE FROM krun_resources WHERE resource_id='site-000002'`,
	}
	for _, query := range changes {
		if _, err := postgresTestPool(store).Exec(ctx, query); err != nil {
			t.Fatal(err)
		}
		dirty, err := store.RuntimeRouteDirty(ctx, 128)
		if err != nil || len(dirty) != 1 || dirty[0].ID != "site-000002" {
			t.Fatalf("query=%s dirty=%+v err=%v", query, dirty, err)
		}
		if _, err = postgresTestPool(store).Exec(ctx, `DELETE FROM worker_runtime_route_dirty`); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := postgresTestPool(store).Exec(ctx, `UPDATE krun_worker_environments SET variables='{"A":"B"}'::jsonb WHERE worker_id='site-000004'`); err != nil {
		t.Fatal(err)
	}
	if dirty, err := store.RuntimeRouteDirty(ctx, 128); err != nil || len(dirty) != 0 {
		t.Fatalf("unpublished variables affected runtime config: %+v %v", dirty, err)
	}
}
