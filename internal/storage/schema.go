package storage

import (
	"context"
	_ "embed"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// schemaSQL is the current schema snapshot used to generate and verify models.
// New databases are built from a versioned base and any later migrations.
//
// No foreign keys: reference integrity comes from write-path validation,
// explicit cascade deletes in the same statement batch, and reconciliation
// queries for orphans. See AGENTS.md section 9.
//
//go:embed schema.sql
var schemaSQL string

// Existing databases must have the complete expected migration history before serving.
func initializeStoreForRole(ctx context.Context, pool *pgxpool.Pool, traffic bool) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	schema, err := scopeMaintenanceSchema(ctx, tx)
	if err != nil {
		return err
	}
	var exists bool
	if err = tx.QueryRow(ctx, `SELECT to_regclass(format('%I.krun_meta', $1::text)) IS NOT NULL`, schema).Scan(&exists); err != nil {
		return err
	}
	migrations, err := sqlMigrations()
	if err != nil {
		return err
	}
	if exists {
		// Only these listeners use the immutable pre-0010 Runtime projection.
		// Match the entire old ledger, never a prefix of an unknown schema.
		if traffic && len(migrations) == 11 {
			if n, e := validateMigrationLedger(ctx, tx, migrations); e == nil && (n == 9 || n == 10) {
				return tx.Commit(ctx)
			}
		}
		if err := checkCurrentSchema(ctx, tx, migrations); err != nil {
			return err
		}
		return tx.Commit(ctx)
	}
	if traffic {
		return errors.New("traffic listeners require an initialized database")
	}
	if err = requireEmptySchema(ctx, tx); err != nil {
		return err
	}
	if err = createMigrationLedger(ctx, tx); err != nil {
		return err
	}
	if err = applyPendingMigrations(ctx, tx, migrations); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func requireEmptySchema(ctx context.Context, tx pgx.Tx) error {
	var occupied bool
	err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_tables WHERE schemaname=current_schema() AND (tablename LIKE 'krun_%' OR tablename LIKE 'worker_%'))`).Scan(&occupied)
	if err != nil {
		return err
	}
	if occupied {
		return errors.New("application tables exist without a schema baseline; initialize an empty development/test database explicitly")
	}
	return nil
}
