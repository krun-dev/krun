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
	if migrations[0].checksum != "c1e65e3bcc0c5e35326319c43ae534e63b18fd0f74e91aefafdeba73118af78f" {
		t.Fatal("initial migration was modified")
	}
}

func TestBaseSchemaMatchesCurrentSnapshot(t *testing.T) {
	migrations, err := sqlMigrations()
	if err != nil {
		t.Fatal(err)
	}
	if len(migrations) > baseSchemaVersion {
		return
	}
	base, err := migrationFiles.ReadFile(fmt.Sprintf("migrations/base/%04d.sql", baseSchemaVersion))
	if err != nil {
		t.Fatal(err)
	}
	if string(base) != schemaSQL {
		t.Fatal("schema snapshot and base SQL differ at the same version")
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
	if err = applyPendingMigrations(ctx, tx, []sqlMigration{second, {version: len(migrations) + 2, name: "bad.sql", sql: `INVALID SQL`, checksum: "bad"}}); err == nil {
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

func TestPostgresRemoveUnusedColumns(t *testing.T) {
	ctx := t.Context()
	schema := testpgx.NewSchema(t, "krun_unused_columns")
	pool, err := openPostgresPool(ctx, schema.DSN)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	migrations, err := sqlMigrations()
	if err != nil {
		t.Fatal(err)
	}
	before := migrations[:10]
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if err := createMigrationLedger(ctx, tx); err != nil {
		t.Fatal(err)
	}
	if err := applyPendingMigrations(ctx, tx, before); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO krun_users(user_id, source, subject, name) VALUES ('user', 'local', 'subject', 'Saved user');
		INSERT INTO krun_members(org_id, user_id) VALUES ('org', 'user');
		INSERT INTO krun_org_invitation_redemptions(invitation_id, user_id, joined_at) VALUES ('invite', 'user', now());
		INSERT INTO worker_asset_objects(object_key, artifact_id) VALUES ('asset', 'artifact');
		SELECT krun_runtime_touch('version', 'saved-version');
		CREATE VIEW generation_timestamp AS SELECT changed_at FROM worker_runtime_generations;
	`); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if store, err := Open(ctx, schema.DSN, RepositoryTokenKeys{}); err == nil {
		store.Close()
		t.Fatal("opened a database with pending maintenance")
	}
	if applied, err := MigrateSchemaOnline(ctx, schema.DSN); applied || err == nil || !strings.Contains(err.Error(), "requires a maintenance window") {
		t.Fatalf("automatic migration must stop for pending maintenance: applied=%v err=%v", applied, err)
	}
	if applied, err := MigrateSchema(ctx, schema.DSN); err == nil || applied {
		t.Fatalf("migration removed a column required by a view: applied=%v err=%v", applied, err)
	}
	var stamp time.Time
	if err := pool.QueryRow(ctx, `SELECT updated_at FROM krun_users WHERE user_id='user'`).Scan(&stamp); err != nil || stamp.IsZero() {
		t.Fatalf("failed migration altered user metadata: timestamp=%v err=%v", stamp, err)
	}
	if _, err := pool.Exec(ctx, `DROP VIEW generation_timestamp`); err != nil {
		t.Fatal(err)
	}
	if applied, err := MigrateSchema(ctx, schema.DSN); err != nil || !applied {
		t.Fatalf("migration: applied=%v err=%v", applied, err)
	}

	store, err := Open(ctx, schema.DSN, RepositoryTokenKeys{})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err := pool.Exec(ctx, `SELECT krun_runtime_touch('version', 'saved-version')`); err != nil {
		t.Fatal(err)
	}
	var name, member, redemption, artifact string
	var generation int
	err = pool.QueryRow(ctx, `
		SELECT u.name, m.user_id, r.invitation_id, a.artifact_id, g.generation
		FROM krun_users u
		JOIN krun_members m ON m.user_id=u.user_id AND m.org_id='org'
		JOIN krun_org_invitation_redemptions r ON r.user_id=u.user_id
		JOIN worker_asset_objects a ON a.object_key='asset'
		JOIN worker_runtime_generations g ON g.kind='version' AND g.resource_id='saved-version'
		WHERE u.user_id='user'`).Scan(&name, &member, &redemption, &artifact, &generation)
	if err != nil || name != "Saved user" || member != "user" || redemption != "invite" || artifact != "artifact" || generation != 3 {
		t.Fatalf("stored data after migration: user=%q member=%q invitation=%q artifact=%q generation=%d err=%v",
			name, member, redemption, artifact, generation, err)
	}
	tx, err = pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if err := checkServingMigrationLedger(ctx, tx, before); err == nil {
		t.Fatal("maintenance migration accepted by the previous schema baseline")
	}
}

func TestPostgresMergeAPIKeyCredentials(t *testing.T) {
	ctx := t.Context()
	schema := testpgx.NewSchema(t, "krun_merge_key_credentials")
	pool, err := openPostgresPool(ctx, schema.DSN)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	migrations, err := sqlMigrations()
	if err != nil {
		t.Fatal(err)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if err := createMigrationLedger(ctx, tx); err != nil {
		t.Fatal(err)
	}
	if err := applyPendingMigrations(ctx, tx, migrations[:12]); err != nil {
		t.Fatal(err)
	}
	until := time.Now().UTC().Truncate(time.Microsecond).Add(time.Hour)
	if _, err := tx.Exec(ctx, `INSERT INTO krun_api_keys(key_id,owner_user_id,scope_kind,name,prefix,policy,revision)
		VALUES ('key','user','personal','fixture','prefix','{}',7);
		INSERT INTO krun_api_key_hashes(key_id,hash) VALUES ('key','current');
	`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO krun_previous_key_credentials(key_id,hash,expires_at)
		VALUES ('key','previous',$1), ('key','current',$1), ('key','expired',now()-interval '1 hour')`, until); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if applied, err := MigrateSchema(ctx, schema.DSN); err != nil || !applied {
		t.Fatalf("migration: applied=%v err=%v", applied, err)
	}

	store, err := Open(ctx, schema.DSN, RepositoryTokenKeys{})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	for _, hash := range []string{"current", "previous"} {
		id, revision, found, err := store.APIKeyCredential(ctx, hash)
		if err != nil || !found || id != "key" || revision != 7 {
			t.Fatalf("%s lookup: key=%q revision=%d found=%v err=%v", hash, id, revision, found, err)
		}
	}
	if _, _, found, err := store.APIKeyCredential(ctx, "expired"); err != nil || found {
		t.Fatalf("expired lookup: found=%v err=%v", found, err)
	}
	var current, historical int
	var expiry time.Time
	if err := pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE expires_at IS NULL),
		count(*) FILTER (WHERE expires_at IS NOT NULL), max(expires_at) FILTER (WHERE hash='previous')
		FROM krun_api_key_credentials WHERE key_id='key'`).Scan(&current, &historical, &expiry); err != nil ||
		current != 1 || historical != 2 || !expiry.Equal(until) {
		t.Fatalf("credential migration: current=%d history=%d expiry=%v err=%v", current, historical, expiry, err)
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
