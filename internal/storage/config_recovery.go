package storage

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

// RotateConfigEpoch prepares a restored database for serving. Control planes
// and runtimes must be stopped before the restored database is opened.
func RotateConfigEpoch(ctx context.Context, dsn string) (string, error) {
	pool, err := openPostgresPool(ctx, dsn)
	if err != nil {
		return "", err
	}
	defer pool.Close()
	tx, err := pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	if _, err := scopeMaintenanceSchema(ctx, tx); err != nil {
		return "", err
	}
	migrations, err := sqlMigrations()
	if err != nil {
		return "", err
	}
	if err := checkCurrentSchema(ctx, tx, migrations); err != nil {
		return "", err
	}
	var epoch string
	err = tx.QueryRow(ctx, `UPDATE krun_meta SET value=replace(gen_random_uuid()::text,'-','')
		WHERE key='worker_config_epoch' RETURNING value`).Scan(&epoch)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", errors.New("runtime recovery requires the current schema baseline and configuration epoch")
	}
	if err != nil {
		return "", err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM worker_runtime_resource_acks;
		DELETE FROM worker_runtime_sessions;
		UPDATE krun_worker_operations SET resource_generation=0,resource_epoch='',resource_pool='' WHERE state='committed' AND resource_generation<>0`); err != nil {
		return "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	return epoch, nil
}
