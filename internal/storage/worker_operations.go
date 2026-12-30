package storage

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/krun-dev/krun/internal/storage/models"
	"github.com/uptrace/bun"
)

const workerClaimLease = "60 seconds"

type OperationClaim struct {
	id         string
	replica    string
	generation int64
	StartedAt  time.Time
}

// ClaimOperation starts one validation attempt, including when the previous
// attempt belonged to the same replica. Generation zero predates this lease.
func (s *Store) ClaimOperation(ctx context.Context, id, replica string) (OperationClaim, bool, error) {
	claim := OperationClaim{id: id, replica: replica}
	err := s.orm.NewUpdate().Model((*models.Operation)(nil)).
		Set("state = 'validating'").
		Set("claimed_by = ?", replica).
		Set("claimed_at = clock_timestamp()").
		Set("claim_generation = claim_generation + 1").
		Set("started_at = COALESCE(started_at, now())").
		Set("reconcile_after = now() + interval '2 seconds'").
		Where("operation_id = ?", id).
		Where("reconcile_after <= now()").
		Where("(state = 'queued' OR (state = 'validating' AND (claim_generation = 0 OR claimed_by = ? OR claimed_at IS NULL OR claimed_at <= clock_timestamp() - ?::interval)))", replica, workerClaimLease).
		Returning("claim_generation, started_at").
		Scan(ctx, &claim.generation, &claim.StartedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return OperationClaim{}, false, nil
	}
	return claim, err == nil, err
}

const activeOperationClaim = `operation_id=$1 AND state='validating' AND claimed_by=$2
	AND claim_generation=$3 AND claimed_at>clock_timestamp()-$4::interval`

func whereActiveOperationClaim(q *bun.UpdateQuery, claim OperationClaim) *bun.UpdateQuery {
	return q.
		Where("operation_id = ?", claim.id).
		Where("state = 'validating'").
		Where("claimed_by = ?", claim.replica).
		Where("claim_generation = ?", claim.generation).
		Where("claimed_at > clock_timestamp() - ?::interval", workerClaimLease)
}

func (s *Store) RenewOperationClaim(ctx context.Context, claim OperationClaim) (bool, error) {
	result, err := whereActiveOperationClaim(
		s.orm.NewUpdate().Model((*models.Operation)(nil)).Set("claimed_at = clock_timestamp()"),
		claim,
	).Exec(ctx)
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	return count == 1, err
}

// commitOperation publishes a validated version. The environment row must still
// carry the revision the operation validated against, so a configuration edit
// that landed in between makes this a no-op instead of an overwrite.
func (s *Store) CommitOperation(ctx context.Context, claim OperationClaim, retention ...time.Duration) (bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)

	// Win this operation before changing the environment. The transient state
	// is visible only inside this transaction, so a crash rolls it back and a
	// concurrent committer cannot publish a version for an operation it lost.
	var worker, environment, version, candidate string
	var expectedRevision, candidateWeight int
	err = tx.QueryRow(ctx, `UPDATE krun_worker_operations SET state='committing'
		WHERE `+activeOperationClaim+`
		RETURNING worker_id, env_name, version_id, expected_revision, candidate_version_id, candidate_weight`,
		claim.id, claim.replica, claim.generation, workerClaimLease).Scan(&worker, &environment, &version, &expectedRevision, &candidate, &candidateWeight)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if _, err = tx.Exec(ctx, "SAVEPOINT retain_assets"); err != nil {
		return false, err
	}
	window := 24 * time.Hour
	if len(retention) != 0 {
		window = retention[0]
	}
	if window >= 0 {
		_, err = tx.Exec(ctx, `INSERT INTO krun_worker_retained_assets(worker_id,env_name,version_id,expires_at,pending_seconds)
			SELECT e.worker_id,e.env_name,old.version_id, TIMESTAMPTZ '9999-12-31 00:00:00+00',
			       COALESCE(e.gradual_asset_retention_seconds,$7)+1
			FROM krun_worker_environments e
			CROSS JOIN LATERAL (VALUES (e.version_id,100000-e.candidate_weight),
				(e.candidate_version_id,e.candidate_weight)) old(version_id,weight)
			WHERE e.worker_id=$1 AND e.env_name=$2 AND e.deployment_revision=$3 AND e.enabled
			  AND old.version_id<>'' AND old.weight>0 AND COALESCE(e.gradual_asset_retention_seconds,$7)>0
			  AND NOT ((old.version_id=$4 AND $6<100000) OR (old.version_id=$5 AND $6>0))
			ON CONFLICT (worker_id,env_name,version_id) DO UPDATE
			SET expires_at=excluded.expires_at,pending_seconds=excluded.pending_seconds`,
			worker, environment, expectedRevision, version, candidate, candidateWeight, int(window.Seconds()))
		if err != nil {
			return false, err
		}
	}
	// A Preview can be deleted and recreated at the same revision while a
	// claim is validating. Its old versions disappear on deletion, so require
	// both targets to exist and belong to the current instance at commit.
	// Production keeps its legacy behavior for versions without instance IDs.
	var revision int
	err = tx.QueryRow(ctx, `UPDATE krun_worker_environments e
		SET version_id=$4, candidate_version_id=$5, candidate_weight=$6, deployment_revision=deployment_revision+1, updated_at=now()
		WHERE e.worker_id=$1 AND e.env_name=$2 AND e.deployment_revision=$3 AND e.enabled
		  AND CASE WHEN e.env_name='production' THEN
			NOT EXISTS (
				SELECT 1 FROM krun_worker_versions v
				WHERE v.version_id IN ($4, NULLIF($5,''))
				  AND v.env_instance_id<>'' AND v.env_instance_id<>e.instance_id
			)
		  ELSE
			EXISTS (
				SELECT 1 FROM krun_worker_versions v
				WHERE v.version_id=$4 AND v.worker_id=e.worker_id AND v.env_name=e.env_name
				  AND v.env_instance_id=e.instance_id
			)
			AND ($5='' OR EXISTS (
				SELECT 1 FROM krun_worker_versions v
				WHERE v.version_id=$5 AND v.worker_id=e.worker_id AND v.env_name=e.env_name
				  AND v.env_instance_id=e.instance_id
			))
		  END
		RETURNING e.deployment_revision`, worker, environment, expectedRevision, version, candidate, candidateWeight).Scan(&revision)
	if errors.Is(err, pgx.ErrNoRows) {
		if _, err = tx.Exec(ctx, "ROLLBACK TO SAVEPOINT retain_assets"); err != nil {
			return false, err
		}
		// The environment moved on: fail the operation, which is what the
		// previous single-writer version also did on a revision conflict.
		if _, err = tx.Exec(ctx, `UPDATE krun_worker_operations
			SET state='failed', error='Version or configuration revision conflict', finished_at=now()
			WHERE operation_id=$1 AND state='committing'`, claim.id); err != nil {
			return false, err
		}
		return false, tx.Commit(ctx)
	}
	if err != nil {
		return false, err
	}
	if _, err = tx.Exec(ctx, `UPDATE krun_worker_deployments SET committed_at=COALESCE(committed_at,now()) WHERE operation_id=$1`, claim.id); err != nil {
		return false, err
	}
	// Supersede an earlier committed operation only after this version has won
	// the environment CAS. A stale operation must not cancel live convergence.
	if _, err = tx.Exec(ctx, `UPDATE krun_worker_operations
		SET state='superseded', error='Replaced by '||$3, finished_at=now()
		WHERE worker_id=$1 AND env_name=$2 AND operation_id<>$3 AND state='committed' AND kind<>'version-url'`,
		worker, environment, claim.id); err != nil {
		return false, err
	}
	// Steps 0-2 (artifact, candidate, commit) are finished by the time the
	// version is durable; step 3 waits for the serving confirmation policy.
	_, err = tx.Exec(ctx, `UPDATE krun_worker_operations
		SET state='committed', error='', deployment_revision=$2, resource_generation=0, resource_pool='', resource_epoch='', finished_at=NULL,
		    reconcile_after=now()+interval '2 seconds',
		    steps = (SELECT COALESCE(jsonb_agg(
		        CASE step->>'name'
		            WHEN 'artifact'    THEN jsonb_set(step, '{state}', '"done"')
		            WHEN 'candidate'   THEN jsonb_set(step, '{state}', '"done"')
		            WHEN 'commit'      THEN jsonb_set(step, '{state}', '"done"')
		            WHEN 'synchronize' THEN jsonb_set(step, '{state}', '"running"')
		            ELSE step END), steps)
		        FROM jsonb_array_elements(steps) AS step)
		WHERE operation_id=$1 AND state='committing'`, claim.id, revision)
	if err != nil {
		return false, err
	}
	return true, tx.Commit(ctx)
}

// ConfirmOperation records convergence after a successful serving probe and appends the version history entry.
func (s *Store) ConfirmOperation(ctx context.Context, id, pool string, target RuntimeOperationTarget) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var epoch string
	if err := tx.QueryRow(ctx, `SELECT value FROM krun_meta WHERE key='worker_config_epoch' FOR SHARE`).Scan(&epoch); err != nil {
		return err
	}
	if epoch != target.Epoch {
		return nil
	}
	// Acquire the environment row before the committed operation row, matching
	// the order in which a replacement commit locks these two rows.
	tag, err := tx.Exec(ctx, `UPDATE krun_worker_environments e
		SET confirmed_version_id=o.version_id, updated_at=now()
		FROM krun_worker_operations o
		WHERE o.operation_id=$1 AND o.state='committed' AND o.resource_pool=$2 AND o.resource_generation=$3 AND o.resource_generation>0 AND o.resource_epoch=$4
			AND e.worker_id=o.worker_id AND e.env_name=o.env_name AND e.enabled
			AND e.deployment_revision=o.deployment_revision AND e.version_id=o.version_id
			AND e.candidate_version_id=o.candidate_version_id AND e.candidate_weight=o.candidate_weight
			AND `+activeOperationPool, id, pool, target.Generation, target.Epoch)
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	// Hold the placement used for the ACK through commit. A concurrent move
	// can change the primary placement without writing the environment row.
	tag, err = tx.Exec(ctx, `SELECT 1 FROM krun_worker_operations o
		JOIN krun_worker_placements p ON p.worker_id=o.worker_id AND p.org_id=o.org_id
		WHERE o.operation_id=$1 AND p.pool_id=$2 AND p.role='primary' AND p.state='active'
		FOR SHARE OF p`, id, pool)
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	tag, err = tx.Exec(ctx, `UPDATE krun_worker_operations
		SET state='available', error='', finished_at=now(),
		    steps = jsonb_set(steps, '{3,state}', '"done"')
		WHERE operation_id=$1 AND state='committed' AND resource_pool=$2 AND resource_generation=$3 AND resource_generation>0 AND resource_epoch=$4`, id, pool, target.Generation, target.Epoch)
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	tag, err = tx.Exec(ctx, `INSERT INTO krun_worker_history (worker_id, env_name, revision, version_id, operation_id, kind, created_at)
		SELECT worker_id, env_name, deployment_revision, version_id, operation_id, kind, now()
		FROM krun_worker_operations WHERE operation_id=$1
		ON CONFLICT (worker_id, env_name, revision) DO NOTHING`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		var matches bool
		if err = tx.QueryRow(ctx, `SELECT EXISTS (
			SELECT 1 FROM krun_worker_history h
			JOIN krun_worker_operations o ON o.operation_id=$1
			WHERE h.worker_id=o.worker_id AND h.env_name=o.env_name AND h.revision=o.deployment_revision
			  AND h.version_id=o.version_id AND h.operation_id=o.operation_id
		)`, id).Scan(&matches); err != nil {
			return err
		}
		if !matches {
			return errors.New("worker history revision conflict: existing entry points to a different version")
		}
	}
	// Keep retiring manifests readable through convergence and a bounded
	// request drain. An intervening publish carries pending refs forward.
	if _, err = tx.Exec(ctx, `UPDATE krun_worker_retained_assets a
		SET expires_at=now()+(a.pending_seconds-1)*interval '1 second'+interval '30 seconds', pending_seconds=0
		FROM krun_worker_operations o WHERE o.operation_id=$1
		AND a.worker_id=o.worker_id AND a.env_name=o.env_name AND a.pending_seconds>0`, id); err != nil {
		return err
	}

	return tx.Commit(ctx)
}

const activeOperationPool = `EXISTS (
	SELECT 1 FROM krun_worker_placements p
	WHERE p.worker_id=o.worker_id AND p.org_id=o.org_id AND p.pool_id=$2 AND p.role='primary' AND p.state='active'
)`

func (s *Store) ScheduleCommittedOperation(ctx context.Context, id string) (bool, error) {
	result, err := s.orm.NewUpdate().Model((*models.Operation)(nil)).
		Set("reconcile_after = now() + interval '2 seconds'").
		Where("operation_id = ?", id).
		Where("state = 'committed'").
		Where("reconcile_after <= now()").
		Exec(ctx)
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	return count == 1, err
}

func supersedeEnvironmentOperations(ctx context.Context, tx pgx.Tx, worker, environment, message string) error {
	_, err := tx.Exec(ctx, `UPDATE krun_worker_operations SET state='superseded',error=$3,finished_at=now()
		WHERE worker_id=$1 AND ($2='' OR env_name=$2) AND state='committed'`, worker, environment, message)
	return err
}

func (s *Store) NoteClaimedOperation(ctx context.Context, claim OperationClaim, message string) error {
	_, err := whereActiveOperationClaim(
		s.orm.NewUpdate().Model((*models.Operation)(nil)).Set("error = ?", message),
		claim,
	).Exec(ctx)
	return err
}

// failOperation marks an in-flight operation failed and stamps whichever step
// was running.
func (s *Store) FailClaimedOperation(ctx context.Context, claim OperationClaim, message string) error {
	_, err := s.pool.Exec(ctx, `UPDATE krun_worker_operations
		SET state='failed', error=$5, finished_at=now(),
		    steps = COALESCE((
		        SELECT jsonb_agg(CASE WHEN step->>'state' = 'running'
		            THEN jsonb_set(step, '{state}', '"failed"') || jsonb_build_object('detail', $5::text)
		            ELSE step END)
		        FROM jsonb_array_elements(steps) AS step
		    ), steps)
		WHERE `+activeOperationClaim, claim.id, claim.replica, claim.generation, workerClaimLease, message)
	return err
}

// CommitVersionURL publishes only the validated immutable upload. It doesn't
// update the deployment revision, traffic weights, or environment bindings.
func (s *Store) CommitVersionURL(ctx context.Context, claim OperationClaim) (bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)

	var worker, organization, environment, version string
	err = tx.QueryRow(ctx, `SELECT worker_id, org_id, env_name, version_id
		FROM krun_worker_operations WHERE `+activeOperationClaim+` FOR UPDATE`,
		claim.id, claim.replica, claim.generation, workerClaimLease).Scan(&worker, &organization, &environment, &version)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var locator string
	if err = tx.QueryRow(ctx, `SELECT locator FROM krun_resources WHERE resource_id=$1 AND kind='worker'`, worker).Scan(&locator); err != nil {
		return false, err
	}
	if len(version) < 8 || len(locator)+9 > 63 {
		_ = tx.Rollback(ctx)
		return false, s.FailClaimedOperation(ctx, claim, "Version URL cannot fit in a DNS label")
	}
	label := version[:8] + "-" + locator
	if err = claimWorkerAddress(ctx, tx, label, "version", version); err != nil {
		_ = tx.Rollback(ctx)
		return false, s.FailClaimedOperation(ctx, claim, "Version URL conflicts with another address; upload again")
	}
	if _, err = tx.Exec(ctx, `UPDATE krun_worker_address_claims SET expires_at=(SELECT created_at + interval '30 days' FROM krun_worker_versions WHERE version_id=$2) WHERE label=$1 AND owner_kind='version' AND owner_id=$2`, label, version); err != nil {
		return false, err
	}
	var previewAlias string
	if err = tx.QueryRow(ctx, `SELECT preview_alias FROM krun_worker_versions WHERE version_id=$1`, version).Scan(&previewAlias); err != nil {
		return false, err
	}
	if previewAlias != "" {
		aliasLabel := previewAlias + "-" + locator
		if len(aliasLabel) > 63 {
			_ = tx.Rollback(ctx)
			return false, s.FailClaimedOperation(ctx, claim, "Version URL alias cannot fit in a DNS label")
		}
		aliasOwner := worker + ":" + environment + ":" + previewAlias
		if err = claimWorkerAddress(ctx, tx, aliasLabel, "version-alias", aliasOwner); err != nil {
			_ = tx.Rollback(ctx)
			return false, s.FailClaimedOperation(ctx, claim, "Version URL alias conflicts with another address")
		}
		if _, err = tx.Exec(ctx, `UPDATE krun_worker_address_claims SET expires_at=(SELECT created_at + interval '30 days' FROM krun_worker_versions WHERE version_id=$2) WHERE label=$1 AND owner_kind='version-alias' AND owner_id=$3`, aliasLabel, version, aliasOwner); err != nil {
			return false, err
		}
	}
	tag, err := tx.Exec(ctx, `UPDATE krun_worker_versions v SET version_url=true
		WHERE version_id=$1 AND worker_id=$2 AND org_id=$3 AND env_name=$4
		  AND EXISTS (SELECT 1 FROM krun_worker_environments e WHERE e.worker_id=$2 AND e.env_name=$4 AND e.enabled)`, version, worker, organization, environment)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.ConstraintName == "krun_worker_versions_url_prefix" {
		_ = tx.Rollback(ctx)
		return false, s.FailClaimedOperation(ctx, claim, "Version URL prefix conflicts with another version; upload again")
	}
	if err != nil {
		return false, err
	}
	if tag.RowsAffected() == 0 {
		_ = tx.Rollback(ctx)
		return false, s.FailClaimedOperation(ctx, claim, "Version or environment unavailable")
	}
	if _, err = tx.Exec(ctx, `UPDATE krun_worker_operations SET state='committed',finished_at=NULL,error='',
		steps=(SELECT jsonb_agg(jsonb_set(step, '{state}',CASE WHEN step->>'name'='synchronize' THEN '"running"'::jsonb ELSE '"done"'::jsonb END)) FROM jsonb_array_elements(steps) AS step)
		WHERE operation_id=$1`, claim.id); err != nil {
		return false, err
	}
	if err = tx.Commit(ctx); err != nil {
		return false, err
	}
	return true, nil
}
