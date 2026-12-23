package storage

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/krun-dev/krun/internal/testpgx"
)

func TestInitialSQLMigrationIsImmutable(t *testing.T) {
	migrations, err := sqlMigrations()
	if err != nil {
		t.Fatal(err)
	}
	if migrations[0].checksum != "0169beefea4d6e73fbc82b73b7bb3d97be8cfe85c17b69d0742bb42f81bc53bc" {
		t.Fatal("initial migration was modified")
	}
}

func TestBaseSchemaMatchesCurrentSnapshot(t *testing.T) {
	migrations, err := sqlMigrations()
	if err != nil {
		t.Fatal(err)
	}
	if len(migrations) == 1 && migrations[0].sql != schemaSQL {
		t.Fatal("schema snapshot and base SQL differ at the same version")
	}
}

func TestValidateMigrationSQL(t *testing.T) {
	allowed := []string{
		`-- DROP TABLE example
		ALTER TABLE example ADD COLUMN "delete" text DEFAULT 'do not DELETE; it''s a label';`,
		`/* old /* DROP TABLE example; */ note */ CREATE UNIQUE INDEX example_id ON example(id);`,
		`INSERT INTO example VALUES (1, 'TRUNCATE'); UPDATE example SET "delete" = 'drop';`,
	}
	for _, sql := range allowed {
		if err := validateMigrationSQL(sql); err != nil {
			t.Errorf("rejected %q: %v", sql, err)
		}
	}
	rejected := []string{
		`DrOp TABLE example`,
		`ALTER TABLE example ADD COLUMN code text, DROP /* column */ COLUMN title`,
		`TRUNCATE TABLE example`,
		`CREATE TABLE extra (id int); DELETE FROM example`,
		`WITH removed AS (DELETE FROM example RETURNING id) INSERT INTO extra SELECT id FROM removed`,
		`DO $$ BEGIN EXECUTE 'DROP TABLE example'; END $$`,
		`CREATE FUNCTION cleanup() RETURNS void LANGUAGE sql AS 'DELETE FROM example'`,
		`/* unterminated DROP TABLE example`,
	}
	for _, sql := range rejected {
		if err := validateMigrationSQL(sql); err == nil {
			t.Errorf("accepted %q", sql)
		}
	}
}

func TestPostgresMigrationHistoryAndRollback(t *testing.T) {
	ctx := context.Background()
	schema := testpgx.NewSchema(t, "krun_migration_history")
	store, err := Open(ctx, schema.DSN, RepositoryTokenKeys{})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	migrations, err := sqlMigrations()
	if err != nil {
		t.Fatal(err)
	}
	second := sqlMigration{len(migrations) + 1, "test.sql", `CREATE TABLE migration_test (value text); INSERT INTO migration_test VALUES ('preserved')`, "test-checksum"}
	tx, err := store.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err = applyPendingMigrations(ctx, tx, []sqlMigration{second, {version: len(migrations) + 2, name: "bad.sql", sql: `CREATE TABLE invalid (`, checksum: "bad"}}); err == nil {
		t.Fatal("invalid SQL succeeded")
	}
	_ = tx.Rollback(ctx)
	var exists bool
	if err := store.pool.QueryRow(ctx, `SELECT to_regclass('migration_test') IS NOT NULL`).Scan(&exists); err != nil || exists {
		t.Fatalf("failed migration was not rolled back: %v %v", exists, err)
	}
	tx, err = store.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := applyPendingMigrations(ctx, tx, []sqlMigration{second}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if reopened, err := Open(ctx, schema.DSN, RepositoryTokenKeys{}); err == nil {
		reopened.Close()
		t.Fatal("unknown migration accepted by older binary")
	}
	tx, err = store.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if count, err := validateMigrationLedger(ctx, tx, append(migrations, second)); err != nil || count != len(migrations)+1 {
		t.Fatalf("valid history: count=%d err=%v", count, err)
	}
	if err := checkCurrentSchema(ctx, tx, append(migrations, second)); err != nil {
		t.Fatal(err)
	}
	second.checksum = "modified"
	if _, err := validateMigrationLedger(ctx, tx, append(migrations, second)); err == nil {
		t.Fatal("modified migration accepted")
	}
	_ = tx.Rollback(ctx)
}

func TestPostgresOnlineMigrationCompatibility(t *testing.T) {
	ctx := context.Background()
	schema := testpgx.NewSchema(t, "krun_online_compat")
	store, err := Open(ctx, schema.DSN, RepositoryTokenKeys{})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	migrations, err := sqlMigrations()
	if err != nil {
		t.Fatal(err)
	}
	next := len(migrations) + 1
	name := fmt.Sprintf("%04d_online_from_%04d_add_example.sql", next, len(migrations))
	checksum := strings.Repeat("a", 64)
	if _, err := store.pool.Exec(ctx, `CREATE TABLE online_migration_example (value text)`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.pool.Exec(ctx, `INSERT INTO krun_schema_migrations(version,name,checksum) VALUES($1,$2,$3)`, next, name, checksum); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(ctx, schema.DSN, RepositoryTokenKeys{})
	if err != nil {
		t.Fatalf("compatible newer schema: %v", err)
	}
	reopened.Close()
	tx, err := store.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	newVersion := append(append([]sqlMigration(nil), migrations...), sqlMigration{version: next, name: name, checksum: checksum})
	if err := checkCurrentSchema(ctx, tx, newVersion); err != nil {
		t.Fatalf("new version rejected migrated schema: %v", err)
	}
	_ = tx.Rollback(ctx)
	if _, err := store.pool.Exec(ctx, `INSERT INTO online_migration_example(value) VALUES('old instance still writing')`); err != nil {
		t.Fatal(err)
	}

	cases := []struct{ name, checksum string }{
		{fmt.Sprintf("%04d_online_from_%04d_breaking.sql", next, next), checksum},
		{fmt.Sprintf("%04d_unmarked.sql", next), checksum},
		{name, "bad-checksum"},
		{fmt.Sprintf("%04d_online_from_0001_wrong.sql", next+1), checksum},
	}
	for _, tc := range cases {
		if _, err := store.pool.Exec(ctx, `UPDATE krun_schema_migrations SET name=$1, checksum=$2 WHERE version=$3`, tc.name, tc.checksum, next); err != nil {
			t.Fatal(err)
		}
		if old, err := Open(ctx, schema.DSN, RepositoryTokenKeys{}); err == nil {
			old.Close()
			t.Fatalf("accepted incompatible migration %q", tc.name)
		}
	}
	if _, err := store.pool.Exec(ctx, `UPDATE krun_schema_migrations SET name=$1, checksum=$2 WHERE version=$3`, name, checksum, next); err != nil {
		t.Fatal(err)
	}
	if _, err := store.pool.Exec(ctx, `UPDATE krun_schema_migrations SET checksum='modified' WHERE version=1`); err != nil {
		t.Fatal(err)
	}
	if old, err := Open(ctx, schema.DSN, RepositoryTokenKeys{}); err == nil {
		old.Close()
		t.Fatal("accepted modified known migration")
	}
}

func TestPostgresMigrationLockDoesNotBlockMetadataWrites(t *testing.T) {
	ctx := context.Background()
	schema := testpgx.NewSchema(t, "krun_migration_lock")
	store, err := Open(ctx, schema.DSN, RepositoryTokenKeys{})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	tx, err := store.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `LOCK TABLE krun_schema_migrations IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	writeCtx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	if _, err := store.pool.Exec(writeCtx, `INSERT INTO krun_meta(key,value) VALUES('online-test','ok')`); err != nil {
		t.Fatalf("metadata write blocked by migration lock: %v", err)
	}
}

func TestPostgresMigrateCurrentOrMissingLedger(t *testing.T) {
	ctx := context.Background()
	schema := testpgx.NewSchema(t, "krun_migration_explicit")
	store, err := Open(ctx, schema.DSN, RepositoryTokenKeys{})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if applied, err := MigrateSchema(ctx, schema.DSN); err != nil || applied {
		t.Fatalf("current migration: applied=%v err=%v", applied, err)
	}
	if _, err := store.pool.Exec(ctx, `DROP TABLE krun_schema_migrations`); err != nil {
		t.Fatal(err)
	}
	if applied, err := MigrateSchema(ctx, schema.DSN); err == nil || applied {
		t.Fatalf("missing ledger accepted: applied=%v err=%v", applied, err)
	}
}

func TestPostgresAutomaticOnlineMigration(t *testing.T) {
	ctx := t.Context()
	schema := testpgx.NewSchema(t, "krun_auto_migrate")
	if applied, err := MigrateSchemaOnline(ctx, schema.DSN); err != nil || applied {
		t.Fatalf("empty schema preflight: applied=%v err=%v", applied, err)
	}
	store, err := Open(ctx, schema.DSN, RepositoryTokenKeys{})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	migrations, err := sqlMigrations()
	if err != nil {
		t.Fatal(err)
	}
	current := len(migrations)
	next := sqlMigration{
		version: current + 1, name: fmt.Sprintf("%04d_online_from_%04d_add_example.sql", current+1, current),
		sql: "CREATE TABLE online_migration_example (value text)", checksum: strings.Repeat("a", 64),
	}
	later := sqlMigration{
		version: current + 2, name: fmt.Sprintf("%04d_online_from_%04d_requires_next_release.sql", current+2, current+1),
		sql: "CREATE TABLE next_release_example (value text)", checksum: strings.Repeat("b", 64),
	}
	tx, err := store.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if applied, err := migratePendingSchema(ctx, tx, append(migrations, next, later), true); applied || err == nil || !strings.Contains(err.Error(), "before continuing") {
		t.Fatalf("automatic migration must reject skipping a required release: applied=%v err=%v", applied, err)
	}
	later.name = fmt.Sprintf("%04d_maintenance_change_example.sql", later.version)
	if applied, err := migratePendingSchema(ctx, tx, append(migrations, next, later), true); applied || err == nil || !strings.Contains(err.Error(), "requires a maintenance window") {
		t.Fatalf("automatic migration must reject the entire batch before pending maintenance: applied=%v err=%v", applied, err)
	}
	for _, onlineOnly := range []bool{true, false} {
		destructive := later
		if onlineOnly {
			destructive.name = fmt.Sprintf("%04d_online_from_%04d_drop_example.sql", later.version, current)
		}
		destructive.sql = "DROP TABLE krun_meta"
		if applied, err := migratePendingSchema(ctx, tx, append(migrations, next, destructive), onlineOnly); applied || err == nil || !strings.Contains(err.Error(), "executed separately") {
			t.Fatalf("unsafe batch was not rejected (online-only=%v): applied=%v err=%v", onlineOnly, applied, err)
		}
	}
	var created bool
	if err := tx.QueryRow(ctx, `SELECT to_regclass('online_migration_example') IS NOT NULL`).Scan(&created); err != nil || created {
		t.Fatalf("preflight changed schema: created=%v err=%v", created, err)
	}
	if applied, err := migratePendingSchema(ctx, tx, append(migrations, next), true); err != nil || !applied {
		t.Fatalf("apply compatible migration: applied=%v err=%v", applied, err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if applied, err := MigrateSchemaOnline(ctx, schema.DSN); err != nil || applied {
		t.Fatalf("compatible rollback preflight: applied=%v err=%v", applied, err)
	}
}

func TestOrganizationFullNameMigration(t *testing.T) {
	ctx := t.Context()
	schema := testpgx.NewSchema(t, "krun_org_full_name")
	migrations, err := sqlMigrations()
	if err != nil {
		t.Fatal(err)
	}
	tx, err := schema.Admin.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "SET LOCAL search_path TO "+schema.Name); err != nil {
		t.Fatal(err)
	}
	if err := createMigrationLedger(ctx, tx); err != nil {
		t.Fatal(err)
	}
	if err := applyPendingMigrations(ctx, tx, migrations[:3]); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO krun_organizations(org_id, name, short_name) VALUES ('org', 'Team', 'team')`); err != nil {
		t.Fatal(err)
	}
	if applied, err := migratePendingSchema(ctx, tx, migrations[:4], true); err != nil || !applied {
		t.Fatalf("upgrade from 0003: applied=%v err=%v", applied, err)
	}
	if err := checkServingMigrationLedger(ctx, tx, migrations[:3]); err != nil {
		t.Fatalf("previous release cannot read upgraded schema: %v", err)
	}
	var preserved bool
	if err := tx.QueryRow(ctx, `SELECT name='Team' AND short_name='team' AND full_name='' AND revision=1
		FROM krun_organizations WHERE org_id='org'`).Scan(&preserved); err != nil || !preserved {
		t.Fatalf("existing organization changed: preserved=%v err=%v", preserved, err)
	}
}
