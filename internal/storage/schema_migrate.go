package storage

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/jackc/pgx/v5"
)

// MigrateSchema applies pending non-destructive SQL migrations and reports changes.
// Migrations named _maintenance_ require all running control planes to stop first.
func MigrateSchema(ctx context.Context, dsn string) (bool, error) {
	return migrateSchema(ctx, dsn, false)
}

// MigrateSchemaOnline is the release preflight. It applies only migrations
// compatible with the schema already serving and leaves fresh initialization
// to Open. It also allows a rollback to a binary that can serve a newer schema.
func MigrateSchemaOnline(ctx context.Context, dsn string) (bool, error) {
	return migrateSchema(ctx, dsn, true)
}

func migrateSchema(ctx context.Context, dsn string, onlineOnly bool) (bool, error) {
	pool, err := openPostgresPool(ctx, dsn)
	if err != nil {
		return false, err
	}
	defer pool.Close()

	tx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout = '5s'`); err != nil {
		return false, err
	}

	schema, err := scopeMaintenanceSchema(ctx, tx)
	if err != nil {
		return false, err
	}
	var exists bool
	if err := tx.QueryRow(ctx, `SELECT to_regclass(format('%I.krun_meta', $1::text)) IS NOT NULL`, schema).Scan(&exists); err != nil {
		return false, err
	}
	if !exists {
		if onlineOnly {
			return false, requireEmptySchema(ctx, tx)
		}
		return false, errors.New("schema upgrade requires an existing krun database")
	}

	migrations, err := sqlMigrations()
	if err != nil {
		return false, err
	}
	var ledger bool
	if err := tx.QueryRow(ctx, `SELECT to_regclass(format('%I.krun_schema_migrations', $1::text)) IS NOT NULL`, schema).Scan(&ledger); err != nil {
		return false, err
	}
	if !ledger {
		return false, errors.New("schema migration history is missing; initialize a new database")
	}
	// Serialize migrations without blocking application metadata writes.
	if _, err := tx.Exec(ctx, `LOCK TABLE krun_schema_migrations IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return false, fmt.Errorf("lock schema migration: %w", err)
	}

	applied, err := migratePendingSchema(ctx, tx, migrations, onlineOnly)
	if err != nil {
		return false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("commit schema upgrade: %w", err)
	}
	return applied, nil
}

func migratePendingSchema(ctx context.Context, tx pgx.Tx, migrations []sqlMigration, onlineOnly bool) (bool, error) {
	if onlineOnly && checkServingMigrationLedger(ctx, tx, migrations) == nil {
		return false, nil
	}
	count, err := validateMigrationLedger(ctx, tx, migrations)
	if err != nil {
		return false, err
	}
	pending := migrations[count:]
	if onlineOnly {
		for _, migration := range pending {
			match := onlineMigrationName.FindStringSubmatch(migration.name)
			if match == nil {
				return false, fmt.Errorf("migration %s requires a maintenance window; run krun-server migrate after stopping the old release", migration.name)
			}
			minimum, _ := strconv.Atoi(match[2])
			if minimum > count {
				return false, fmt.Errorf("migration %s requires deploying schema %04d before continuing from %04d", migration.name, minimum, count)
			}
		}
	}
	if err := applyPendingMigrations(ctx, tx, pending); err != nil {
		return false, err
	}
	return len(pending) > 0, nil
}

func scopeMaintenanceSchema(ctx context.Context, tx pgx.Tx) (string, error) {
	var schema string
	if err := tx.QueryRow(ctx, `SELECT COALESCE(current_schema(), '')`).Scan(&schema); err != nil {
		return "", err
	}
	if schema == "" {
		return "", errors.New("PostgreSQL search_path has no existing schema")
	}
	// Keep maintenance statements in the selected schema.
	_, err := tx.Exec(ctx, `SELECT set_config('search_path', quote_ident($1) || ', pg_temp', true)`, schema)
	return schema, err
}
