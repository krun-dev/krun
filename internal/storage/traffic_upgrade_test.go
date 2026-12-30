package storage

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/krun-dev/krun/internal/domain"
)

// The production session interlock is database-wide. A schema shared with
// concurrent tests would make unrelated clients look like old publishers.
func trafficDatabase(t *testing.T) string {
	t.Helper()
	raw := os.Getenv("KRUN_TEST_POSTGRES_URL")
	if raw == "" {
		t.Skip("set KRUN_TEST_POSTGRES_URL for PostgreSQL integration")
	}
	ctx := t.Context()
	admin, err := pgx.Connect(ctx, raw)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { admin.Close(context.Background()) })
	var allowed bool
	if err = admin.QueryRow(ctx, "SELECT rolcreatedb OR rolsuper FROM pg_roles WHERE rolname=current_user").Scan(&allowed); err != nil {
		t.Fatal(err)
	}
	if !allowed {
		t.Skip("dedicated traffic migration database requires CREATEDB")
	}
	db := fmt.Sprintf("krun_traffic_%d", time.Now().UnixNano())
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + db
	u.RawPath = ""
	q := u.Query()
	q.Del("dbname")
	q.Del("database")
	q.Del("search_path")
	u.RawQuery = q.Encode()
	cfg, err := pgx.ParseConfig(u.String())
	if err != nil || cfg.Database != db {
		t.Fatal("unable to isolate migration fixture")
	}
	if _, err = admin.Exec(ctx, "CREATE DATABASE "+db); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := admin.Exec(context.Background(), "DROP DATABASE "+db); err != nil {
			t.Error(err)
		}
	})
	return u.String()
}

func TestTrafficUpgrade(t *testing.T) {
	ctx := t.Context()
	dsn := trafficDatabase(t)
	ms, err := sqlMigrations()
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer legacy.Close(ctx)
	tx, err := legacy.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if err = createMigrationLedger(ctx, tx); err != nil {
		t.Fatal(err)
	}
	if err = applyPendingMigrations(ctx, tx, ms[:9]); err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(ctx, `
 INSERT INTO krun_organizations(org_id,name) VALUES('org','org');
 INSERT INTO krun_workspaces(workspace_id,org_id,name) VALUES ('ws','org','ws');
 INSERT INTO krun_resources(resource_id,workspace_id,kind,org_id,name) VALUES ('w','ws','worker','org','w');
 INSERT INTO krun_workers(worker_id,org_id) VALUES('w','ws');
 INSERT INTO krun_worker_placements(worker_id,pool_id,org_id,network_profile,role,state,revision,created_at,updated_at)
 VALUES('w','default','ws','default','primary','active',1,now(),now());
 INSERT INTO krun_worker_environments(worker_id,env_name,version_id,confirmed_version_id) VALUES
 ('w','production','v','v'),('w','pr','p','p'),('w','@previews-base','','');
 INSERT INTO krun_worker_artifacts(artifact_id,org_id,state) VALUES('a','ws','finalized');
 INSERT INTO krun_worker_versions(version_id,org_id,worker_id,env_name,artifact_id)
 VALUES ('v','ws','w','production','a'),('p','ws','w','pr','a');
 INSERT INTO krun_worker_versions(version_id,org_id,worker_id,env_name,artifact_id)
 SELECT 'bulk-'||i,'ws','w','production','a' FROM generate_series(1,1001) i;
 INSERT INTO krun_worker_configurations(configuration_id,org_id,worker_id,env_name,name)
 VALUES('config','ws','w','pr','config');
 INSERT INTO krun_worker_idempotency(idem_key,digest,target_id) VALUES('ws/w/u/build/production/key','digest','existing');
 INSERT INTO worker_runtime_bindings(host,pool,worker_id,env_name,enabled,public)
 VALUES ('site.test','default','w','production',true,true)`); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if store, e := Open(ctx, dsn, RepositoryTokenKeys{}); e == nil {
		store.Close()
		t.Fatal("writer opened 0009")
	}
	if _, err = legacy.Exec(ctx, "UPDATE krun_schema_migrations SET checksum='bad' WHERE version=9"); err != nil {
		t.Fatal(err)
	}
	if store, e := OpenTraffic(ctx, dsn, RepositoryTokenKeys{}); e == nil {
		store.Close()
		t.Fatal("invalid old checksum accepted")
	}
	if _, err = legacy.Exec(ctx, "UPDATE krun_schema_migrations SET checksum=$1 WHERE version=9", ms[8].checksum); err != nil {
		t.Fatal(err)
	}
	s, err := OpenTraffic(ctx, dsn, RepositoryTokenKeys{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err = MigrateWithTraffic(ctx, dsn); err == nil || !strings.Contains(err.Error(), "writers not drained") {
		t.Fatalf("old writer not detected: %v", err)
	}
	// A final legacy write after a traffic replica has already started.
	if _, err = legacy.Exec(ctx, `INSERT INTO krun_worker_versions(version_id,org_id,worker_id,env_name,artifact_id) VALUES('last','ws','w','pr','a')`); err != nil {
		t.Fatal(err)
	}
	legacy.Close(ctx)
	refs := []domain.ResourceRef{{Kind: "route", ID: "default/site.test"}}
	epoch, resources, err := s.RuntimeResources(ctx, "default", refs)
	if err != nil || epoch == "" || len(resources) < 3 {
		t.Fatalf("legacy route: %v %v", resources, err)
	}
	checkScope := func(store *Store, expected string) {
		t.Helper()
		_, batch, err := store.RuntimeResources(ctx, "default", []domain.ResourceRef{{Kind: "scope", ID: "w"}})
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range batch {
			if r.Kind == "scope" && r.ID == "w" {
				if string(r.Payload) != expected {
					t.Fatalf("unexpected scope %s, want %s", r.Payload, expected)
				}
				return
			}
		}
		t.Fatal("missing worker scope")
	}
	original, _ := json.Marshal(domain.RuntimeScope{Allowed: true})
	checkScope(s, string(original))
	read := func() error {
		version, a, e := s.RuntimeVersion(ctx, "v", "default")
		if e != nil || version.ID != "v" || a.ID != "a" {
			return fmt.Errorf("runtime version: %v %q %q", e, version.ID, a.ID)
		}
		current, batch, e := s.RuntimeResources(ctx, "default", refs)
		if e != nil || epoch != current || len(batch) != len(resources) {
			return fmt.Errorf("route changed: %v %q %d", e, current, len(batch))
		}
		for i, r := range batch {
			if r.ResourceRef != resources[i].ResourceRef || r.Deleted != resources[i].Deleted || string(r.Payload) != string(resources[i].Payload) {
				return fmt.Errorf("generation changed: %v", r)
			}
		}
		return nil
	}
	if err = read(); err != nil {
		t.Fatal(err)
	}
	// Hold a reader on the second table so expansion commits only its first
	// step. Existing reads must continue; retry must resume without new IDs.
	reader, err := s.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Rollback(ctx)
	if _, err = reader.Exec(ctx, "SELECT version_id FROM krun_worker_versions LIMIT 1"); err != nil {
		t.Fatal(err)
	}
	if _, err = MigrateWithTraffic(ctx, dsn); err == nil {
		t.Fatal("long reader did not prevent DDL")
	}
	if err = reader.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if err = read(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		applied, e := MigrateWithTraffic(ctx, dsn)
		if e == nil && !applied {
			e = fmt.Errorf("did not upgrade")
		}
		done <- e
	}()
	reads := 0
	var failed error
loop:
	for {
		select {
		case err = <-done:
			break loop
		default:
			if e := read(); e != nil {
				failed = e
			}
			reads++
		}
	}
	if err != nil || failed != nil || reads == 0 {
		t.Fatalf("migration=%v traffic=%v reads=%d", err, failed, reads)
	}
	if err = read(); err != nil {
		t.Fatal(err)
	}
	if applied, e := MigrateWithTraffic(ctx, dsn); applied || e != nil {
		t.Fatal(applied, e)
	}
	// Draining writers upgrades only to 0010. Traffic may restart here,
	// but the new management writer still requires the online migration.
	if w, e := Open(ctx, dsn, RepositoryTokenKeys{}); e == nil {
		w.Close()
		t.Fatal("writer opened 0010")
	}
	restarted, err := OpenTraffic(ctx, dsn, RepositoryTokenKeys{})
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	checkScope(restarted, string(original))
	if applied, e := MigrateSchemaOnline(ctx, dsn); !applied || e != nil {
		t.Fatalf("0011 online migration: applied=%v err=%v", applied, e)
	}
	if err = read(); err != nil {
		t.Fatal(err)
	}
	writer, err := Open(ctx, dsn, RepositoryTokenKeys{})
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	if _, err = writer.pool.Exec(ctx, `UPDATE krun_workers SET script_settings='{"enabled":false}' WHERE worker_id='w'`); err != nil {
		t.Fatal(err)
	}
	rate := 0.0
	disabled, _ := json.Marshal(domain.RuntimeScope{Allowed: true, LogRate: &rate})
	checkScope(s, string(disabled))
	checkScope(restarted, string(disabled))
	var ok bool
	err = writer.pool.QueryRow(ctx, `SELECT
 (SELECT count(*) FROM krun_worker_versions v JOIN krun_worker_environments e USING(worker_id,env_name)
 WHERE e.instance_id=v.env_instance_id AND starts_with(e.instance_id,'prv_'))=1004 AND
 (SELECT instance_id='' FROM krun_worker_environments WHERE env_name='@previews-base') AND
 EXISTS(SELECT FROM krun_worker_configurations WHERE configuration_id='config') AND
 EXISTS(SELECT FROM krun_worker_idempotency WHERE idem_key='ws/w/u/build/production/key' AND target_id='existing') AND
 (SELECT count(*) FROM pg_constraint WHERE convalidated AND conname IN ('krun_worker_environments_instance_id_check','krun_worker_versions_preview_instance_id_check'))=2`).Scan(&ok)
	if err != nil || !ok {
		t.Fatalf("lost existing state: %v", err)
	}
}

func TestTrafficDDLRetryWindow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		busy := &pgconn.PgError{Code: "55P03"}
		start := time.Now()
		err := retryTrafficDDL(t.Context(), 10*time.Millisecond, func() error {
			// Model a brief gap between continuously arriving traffic reads.
			elapsed := time.Since(start)
			if elapsed >= 65*time.Millisecond && elapsed < 85*time.Millisecond {
				return nil
			}
			return busy
		})
		if err != nil {
			t.Fatalf("missed gap between readers: %v", err)
		}
		start = time.Now()
		err = retryTrafficDDL(t.Context(), 10*time.Millisecond, func() error {
			time.Sleep(3 * time.Millisecond)
			return busy
		})
		if elapsed := time.Since(start); err != busy || elapsed > 403*time.Millisecond {
			t.Fatalf("long reader: err=%v elapsed=%v", err, elapsed)
		}
	})
}
