package storage

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/testpgx"
)

func TestTrafficAcrossScriptSettingsMigration(t *testing.T) {
	ctx := t.Context()
	dsn := testpgx.NewSchema(t, "krun_traffic_settings").DSN
	ms, err := sqlMigrations()
	if err != nil {
		t.Fatal(err)
	}
	pool, err := openPostgresPool(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if err := createMigrationLedger(ctx, tx); err != nil {
		t.Fatal(err)
	}
	if err := applyPendingMigrations(ctx, tx, ms[:10]); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO krun_organizations(org_id,name) VALUES ('org','org');
		INSERT INTO krun_workspaces(workspace_id,org_id,name) VALUES ('ws','org','ws');
		INSERT INTO krun_resources(resource_id,workspace_id,kind,org_id,name) VALUES ('w','ws','worker','org','w');
		INSERT INTO krun_workers(worker_id,org_id) VALUES ('w','ws');
		INSERT INTO krun_worker_placements(worker_id,pool_id,org_id,network_profile,role,state,revision,created_at,updated_at)
		VALUES ('w','default','ws','default','primary','active',1,now(),now())`); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if writer, err := Open(ctx, dsn, RepositoryTokenKeys{}); err == nil {
		writer.Close()
		t.Fatal("management opened 0010 before script settings migration")
	} else if !strings.Contains(err.Error(), "pending schema migrations") {
		t.Fatal(err)
	}
	traffic, err := OpenTraffic(ctx, dsn, RepositoryTokenKeys{})
	if err != nil {
		t.Fatal(err)
	}
	defer traffic.Close()
	check := func(store *Store, rate *float64) string {
		t.Helper()
		want, err := json.Marshal(domain.RuntimeScope{Allowed: true, LogRate: rate})
		if err != nil {
			t.Fatal(err)
		}
		ref := domain.ResourceRef{Kind: "scope", ID: "w"}
		epoch, batch, err := store.RuntimeResources(ctx, "default", []domain.ResourceRef{ref})
		if err != nil || epoch == "" {
			t.Fatalf("read scope: epoch=%q err=%v", epoch, err)
		}
		for _, r := range batch {
			if r.Key() == ref.Key() && !r.Deleted && string(r.Payload) == string(want) {
				return epoch
			}
		}
		t.Fatalf("missing scope %s", want)
		return ""
	}
	before := check(traffic, nil)
	if applied, err := MigrateSchemaOnline(ctx, dsn); err != nil || !applied {
		t.Fatalf("online migration: applied=%v err=%v", applied, err)
	}
	writer, err := Open(ctx, dsn, RepositoryTokenKeys{})
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	if check(traffic, nil) != before || check(writer, nil) != before {
		t.Fatal("online migration changed the runtime epoch")
	}
	if _, err := writer.pool.Exec(ctx, `UPDATE krun_workers SET script_settings='{"enabled":false}' WHERE worker_id='w'`); err != nil {
		t.Fatal(err)
	}
	zero := 0.0
	check(traffic, &zero)
	check(writer, &zero)
}
