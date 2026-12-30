package storage

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// MigrateWithTraffic is deliberately limited to the immutable 0009 -> 0010
// transition. Management writers must be drained, not the Runtime/Access
// listeners. The normal online migrator must never infer this from the schema.
func MigrateWithTraffic(ctx context.Context, dsn string) (bool, error) {
	ms, err := sqlMigrations()
	if err != nil {
		return false, err
	}
	// The execution plan below references individual statements of this exact
	// migration. It is not a SQL parser or a general maintenance override.
	if len(ms) != 11 || ms[9].checksum != "083176bd1af1768945e05b6fcf81c9341b4146bfe83a4e5c36fc59816bee8cf6" {
		return false, errors.New("unsupported traffic migration")
	}
	pool, err := openPostgresPool(ctx, dsn)
	if err != nil {
		return false, err
	}
	defer pool.Close()
	tx, err := pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	schema, err := scopeMaintenanceSchema(ctx, tx)
	if err != nil {
		return false, err
	}
	if _, err = tx.Exec(ctx, "LOCK TABLE krun_schema_migrations IN SHARE ROW EXCLUSIVE MODE NOWAIT"); err != nil {
		return false, err
	}
	n, err := validateMigrationLedger(ctx, tx, ms)
	if err != nil {
		return false, err
	}
	if n != 9 && n != 10 {
		return false, fmt.Errorf("expected schema 0009 or 0010, got %04d", n)
	}
	// A separate session commits the additive steps in bounded transactions.
	// Never put a backfill or validation scan behind an ACCESS EXCLUSIVE lock.
	conn, err := pgx.ConnectConfig(ctx, pool.Config().ConnConfig)
	if err != nil {
		return false, err
	}
	defer conn.Close(context.Background())
	if _, err = conn.Exec(ctx, "SET search_path TO "+pgx.Identifier{schema}.Sanitize()+", pg_temp; SET lock_timeout='20ms'"); err != nil {
		return false, err
	}
	if n == 9 {
		if err = checkDrained(ctx, tx, conn.PgConn().PID()); err != nil {
			return false, err
		}
		if err = expandInstances(ctx, conn, ms[9]); err != nil {
			return false, err
		}
		if err = sealInstances(ctx, tx, conn.PgConn().PID(), ms[9]); err != nil {
			return false, err
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return false, err
	}
	// NOT VALID already enforces new writes. Validation only needs a
	// SHARE UPDATE EXCLUSIVE lock and is safe to resume after a disconnect.
	for _, q := range []string{
		"ALTER TABLE krun_worker_environments VALIDATE CONSTRAINT krun_worker_environments_instance_id_check",
		"ALTER TABLE krun_worker_versions VALIDATE CONSTRAINT krun_worker_versions_preview_instance_id_check",
	} {
		if _, err = conn.Exec(ctx, q); err != nil {
			return n == 9, fmt.Errorf("0010 committed, retry --writers-drained to finish validation: %w", err)
		}
	}
	return n == 9, nil
}

// Dedicated database login, direct connections. This is an additional
// interlock, not a substitute for draining replicas at the orchestrator.
func checkDrained(ctx context.Context, tx pgx.Tx, helper uint32) error {
	if _, err := tx.Exec(ctx, "SELECT pg_stat_clear_snapshot()"); err != nil {
		return err
	}
	var unsafe int
	err := tx.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity
 WHERE datname=current_database() AND usename=session_user AND backend_type='client backend'
 AND pid<>pg_backend_pid() AND pid<>$1 AND application_name IS DISTINCT FROM $2`, int(helper), trafficApplication).Scan(&unsafe)
	if err != nil {
		return err
	}
	if unsafe > 0 {
		return fmt.Errorf("writers not drained: %d other connections for this database login; leave only runtime and access roles", unsafe)
	}
	return nil
}

// Extract the DDL verbatim from the checksum-pinned migration above.
// Only the execution order, CHECK validation and data backfill differ.
type instancePlan struct{ addEnv, addVersion, setDefault, checkEnv, checkVersion, index string }

func instanceDDL(m sqlMigration) instancePlan {
	raw := m.sql[strings.Index(m.sql, "ALTER TABLE"):]
	q := strings.Split(raw, ";\n")
	return instancePlan{addEnv: q[0], addVersion: q[6], setDefault: q[3], checkEnv: q[4], checkVersion: q[8], index: q[5]}
}

func expandInstances(ctx context.Context, c *pgx.Conn, m sqlMigration) error {
	if err := validateMigrationSQL(m.sql); err != nil {
		return err
	}
	var busy, ambiguous bool
	err := c.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM krun_worker_builds WHERE state NOT IN ('succeeded','failed'))
 OR EXISTS(SELECT 1 FROM krun_worker_operations WHERE state NOT IN ('succeeded','failed','available','superseded')),
 EXISTS(SELECT 1 FROM krun_worker_environments WHERE starts_with(env_name,'prv_'))
 OR EXISTS(SELECT 1 FROM krun_worker_versions v WHERE v.env_name<>'production' AND NOT EXISTS
 (SELECT 1 FROM krun_worker_environments e WHERE e.worker_id=v.worker_id AND e.env_name=v.env_name AND e.env_name<>'@previews-base'))
 OR EXISTS(SELECT 1 FROM krun_worker_configurations c WHERE c.env_name<>'production' AND NOT EXISTS
 (SELECT 1 FROM krun_worker_environments e WHERE e.worker_id=c.worker_id AND e.env_name=c.env_name AND e.env_name<>'@previews-base'))`).Scan(&busy, &ambiguous)
	if err != nil {
		return err
	}
	if busy {
		return errors.New("drain unfinished builds and deployments on 0009 before switching writers")
	}
	if ambiguous {
		return errors.New("resolve orphan Preview data or reserved prv_ names on 0009 before upgrading")
	}
	ddl := instanceDDL(m)

	// Only constant defaults are added here. A volatile UUID default on
	// ADD COLUMN would rewrite the entire heap with readers locked out.
	for _, q := range []string{ddl.addEnv, ddl.addVersion} {
		if err := retryTrafficDDL(ctx, 100*time.Millisecond, func() error { _, err := c.Exec(ctx, q); return err }); err != nil {
			return err
		}
	}
	// The original production-only updates are generalized to live Previews
	// while names cannot be reused. Seek by PK instead of rescanning old rows.
	var worker, env string
	for {
		err = c.QueryRow(ctx, `WITH batch AS (
   SELECT worker_id,env_name FROM krun_worker_environments
   WHERE (worker_id,env_name)>($1,$2) AND env_name<>'@previews-base' AND instance_id=''
   ORDER BY worker_id,env_name LIMIT 500
  ), changed AS (
   UPDATE krun_worker_environments e SET instance_id='prv_'||replace(gen_random_uuid()::text,'-','')
   FROM batch b WHERE (e.worker_id,e.env_name)=(b.worker_id,b.env_name) AND e.instance_id=''
   RETURNING e.worker_id,e.env_name
  ) SELECT worker_id,env_name FROM changed ORDER BY worker_id DESC,env_name DESC LIMIT 1`, worker, env).Scan(&worker, &env)
		if errors.Is(err, pgx.ErrNoRows) {
			break
		}
		if err != nil {
			return err
		}
	}
	var last string
	for {
		err = c.QueryRow(ctx, `WITH batch AS (
   SELECT v.version_id,e.instance_id FROM krun_worker_versions v
   JOIN krun_worker_environments e USING(worker_id,env_name)
   WHERE v.version_id>$1 AND v.env_instance_id=''
   ORDER BY v.version_id LIMIT 500
  ), changed AS (
   UPDATE krun_worker_versions v SET env_instance_id=b.instance_id
   FROM batch b WHERE v.version_id=b.version_id AND v.env_instance_id=''
   RETURNING v.version_id
  ) SELECT version_id FROM changed ORDER BY version_id DESC LIMIT 1`, last).Scan(&last)
		if errors.Is(err, pgx.ErrNoRows) {
			break
		}
		if err != nil {
			return err
		}
	}
	// No management writers. A normal index build allows all traffic reads.
	if _, err = c.Exec(ctx, ddl.index); err != nil {
		return err
	}
	var invalid bool
	err = c.QueryRow(ctx, `SELECT EXISTS(SELECT FROM krun_worker_environments WHERE
 (env_name='@previews-base' AND instance_id<>'') OR
 (env_name<>'@previews-base' AND (NOT starts_with(instance_id,'prv_') OR length(instance_id)<=4)))
 OR EXISTS(SELECT FROM krun_worker_versions v LEFT JOIN krun_worker_environments e USING(worker_id,env_name)
 WHERE (e.instance_id IS NULL AND v.env_name<>'production') OR (e.instance_id IS NOT NULL AND v.env_instance_id<>e.instance_id))`).Scan(&invalid)
	if err != nil {
		return err
	}
	if invalid {
		return errors.New("incomplete environment instance backfill")
	}
	return nil
}

func sealInstances(ctx context.Context, tx pgx.Tx, helper uint32, m sqlMigration) error {
	ddl := instanceDDL(m)
	// Exclude concurrent 0009 startup during the last session check and
	// ledger switch. Bound waiting for readers; never queue behind a long read.
	if _, err := tx.Exec(ctx, "SET LOCAL lock_timeout='20ms'; LOCK TABLE krun_schema_migrations IN ACCESS EXCLUSIVE MODE NOWAIT"); err != nil {
		return err
	}
	if err := checkDrained(ctx, tx, helper); err != nil {
		return err
	}
	// Take both metadata locks before changing either table. On contention
	// release the first lock at the savepoint and give readers priority.
	// NOWAIT needs to catch a gap between traffic reads. Poll more often
	// than the blocking ADD COLUMN step without extending the retry window.
	if err := retryTrafficDDL(ctx, 10*time.Millisecond, func() error {
		sub, err := tx.Begin(ctx)
		if err != nil {
			return err
		}
		defer sub.Rollback(ctx)
		if _, err = sub.Exec(ctx, "LOCK TABLE krun_worker_environments, krun_worker_versions IN ACCESS EXCLUSIVE MODE NOWAIT"); err != nil {
			return err
		}
		return sub.Commit(ctx)
	}); err != nil {
		return err
	}
	for _, q := range []string{ddl.setDefault, ddl.checkEnv + " NOT VALID", ddl.checkVersion + " NOT VALID"} {
		if _, err := tx.Exec(ctx, q); err != nil {
			return err
		}
	}
	return recordMigration(ctx, tx, m)
}

func retryTrafficDDL(ctx context.Context, interval time.Duration, run func() error) error {
	deadline := time.Now().Add(400 * time.Millisecond)
	for {
		err := run()
		var pg *pgconn.PgError
		if !errors.As(err, &pg) || pg.Code != "55P03" || !time.Now().Before(deadline) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(min(interval, time.Until(deadline))):
		}
	}
}
