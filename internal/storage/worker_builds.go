package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/storage/models"
)

var ErrArtifactBeingCollected = errors.New("artifact is being garbage-collected")

var ErrBuildClaimLost = errors.New("build claim is no longer owned")

// claimBuild moves a queued build to building, refreshes the current owner's
// lease, or takes over a lease whose owner stopped making progress. A
// controller calls this before every externally-visible build side effect.
func (s *Store) ClaimBuild(ctx context.Context, id, replica string) (bool, error) {
	result, err := s.orm.NewUpdate().Model((*models.Build)(nil)).
		Set("state = 'building'").
		Set("claimed_by = ?", replica).
		Set("claimed_at = now()").
		Set("started_at = COALESCE(started_at, now())").
		Where("build_id = ?", id).
		Where("NOT EXISTS (SELECT 1 FROM krun_worker_cleanup c WHERE c.worker_id = krun_worker_builds.worker_id)").
		Where("(state = 'queued' OR (state IN ('fetching','building') AND (claimed_by = ? OR claimed_at IS NULL OR claimed_at < now() - ?::interval)))", replica, workerClaimLease).
		Exec(ctx)
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	return count == 1, err
}

func (s *Store) RenewBuildClaim(ctx context.Context, id, replica string) (bool, error) {
	result, err := s.orm.NewUpdate().Model((*models.Build)(nil)).
		Set("claimed_at = now()").
		Where("build_id = ?", id).
		Where("claimed_by = ?", replica).
		Where("state IN ('fetching','building')").
		Where("NOT EXISTS (SELECT 1 FROM krun_worker_cleanup c WHERE c.worker_id = krun_worker_builds.worker_id)").
		Exec(ctx)
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	return count == 1, err
}

// setClaimedBuildState applies a controller transition only while this replica
// still owns the build lease. Generic snapshot writes are intentionally not
// used for controller progress because their read happens before the write
// transaction and can otherwise revive a terminal build.
func (s *Store) SetClaimedBuildState(ctx context.Context, id, replica, from, to string) (bool, error) {
	result, err := s.orm.NewUpdate().Model((*models.Build)(nil)).
		Set("state = ?", to).
		Where("build_id = ?", id).
		Where("claimed_by = ?", replica).
		Where("state = ?", from).
		Exec(ctx)
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	return count == 1, err
}

func (s *Store) SetClaimedBuildRepository(ctx context.Context, id, replica string, source domain.WorkerBuildRepository) (bool, error) {
	raw, err := json.Marshal(source)
	if err != nil {
		return false, err
	}
	result, err := s.orm.NewUpdate().Model((*models.Build)(nil)).
		Set("repository = ?", json.RawMessage(raw)).
		Where("build_id = ?", id).
		Where("claimed_by = ?", replica).
		Where("state IN ('fetching','building')").
		Exec(ctx)
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	return count == 1, err
}

// storeClaimedRepositoryBuild atomically persists the fetched source metadata,
// source reservation while this replica still owns an active
// build. A terminal transition or lease takeover makes the whole write a no-op
// with errBuildClaimLost instead of restoring stale state.
func (s *Store) StoreClaimedRepositoryBuild(ctx context.Context, id, replica string, build domain.WorkerBuild, private domain.WorkerBuildPrivate) error {
	repository, err := json.Marshal(build.Repository)
	if err != nil {
		return err
	}
	var assets []byte
	if build.Assets != nil {
		assets, err = json.Marshal(build.Assets)
		if err != nil {
			return err
		}
	}
	flags, err := json.Marshal(build.CompatibilityFlags)
	if err != nil {
		return err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `UPDATE krun_worker_builds
		SET state=$3, entrypoint=$4, source_digest=$5, profile=$6,
		    compatibility_date=$7, compatibility_flags=$8, job=$9,
		    artifact_id=$10, error=$11, repository=$12, assets=$13, finished_at=$14
		WHERE build_id=$1 AND claimed_by=$2 AND state IN ('fetching','building')`,
		id, replica, build.State, build.Entrypoint, build.SourceDigest, build.Profile,
		build.CompatibilityDate, flags, build.Job, build.Artifact, build.Error, repository, assets, build.Finished)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrBuildClaimLost
	}
	var oldSource string
	if err = tx.QueryRow(ctx, `SELECT source_key FROM krun_worker_build_private WHERE build_id=$1`, id).Scan(&oldSource); err != nil {
		return err
	}
	if private.SourceKey != "" && private.SourceKey != oldSource {
		if err = registerGeneratedBuildSourceTx(ctx, tx, id, build.Organization, private.SourceKey); err != nil {
			return err
		}
	}
	var files []byte
	if private.Files != nil {
		files, err = json.Marshal(private.Files)
		if err != nil {
			return err
		}
	}
	if _, err = tx.Exec(ctx, `UPDATE krun_worker_build_private
		SET actor_user_id=$2, actor_key_id=$3, actor_auth_version=$4,
		    source_key=$5, files=$6 WHERE build_id=$1`, id,
		private.Actor.User, private.Actor.Key, private.Actor.AuthVersion,
		private.SourceKey, files); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// setBuildSource records the object-storage key once inline files have been
// packed into a bundle, and drops the inlined copy.
func (s *Store) SetBuildSource(ctx context.Context, id, key string) error {
	var organization string
	if err := s.orm.NewSelect().Model((*models.Build)(nil)).
		Column("org_id").
		Where("build_id = ?", id).
		Scan(ctx, &organization); err != nil {
		return err
	}
	return s.registerGeneratedBuildSource(ctx, id, organization, key)
}

// finishBuild records a terminal build state together with its final log object key. Only one
// writer wins because the state transition is conditional.
func (s *Store) FinishBuild(ctx context.Context, id, state, message, artifact, logKey string) error {
	return s.finishBuildOwned(ctx, id, "", state, message, artifact, logKey)
}

func (s *Store) FinishClaimedBuild(ctx context.Context, id, replica, state, message, artifact, logKey string) error {
	return s.finishBuildOwned(ctx, id, replica, state, message, artifact, logKey)
}

func (s *Store) finishBuildOwned(ctx context.Context, id, replica, state, message, artifact, logKey string) error {
	if !workerBuildTerminal(state) {
		return errors.New("finishBuild requires a terminal state")
	}

	tx, err := s.beginORMTransaction(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var worker string
	update := tx.orm.NewUpdate().Model((*models.Build)(nil)).
		Set("state = ?", state).
		Set("error = ?", message).
		Set("artifact_id = ?", artifact).
		Set("finished_at = now()").
		Where("build_id = ?", id).
		Where("state NOT IN ('succeeded','failed')")
	if replica != "" {
		update = update.Where("claimed_by = ?", replica)
	}
	err = update.Returning("worker_id").Scan(ctx, &worker)
	if errors.Is(err, sql.ErrNoRows) {
		return tx.Commit(ctx)
	}
	if err != nil {
		return err
	}
	if _, err = tx.orm.NewUpdate().Model((*models.Worker)(nil)).
		Set("active_build_count = GREATEST(active_build_count - 1, 0)").
		Set("updated_at = now()").
		Where("worker_id = ?", worker).
		Exec(ctx); err != nil {
		return err
	}
	if _, err = tx.orm.NewUpdate().Model((*models.BuildPrivate)(nil)).
		Set("log_key = ?", logKey).
		Where("build_id = ?", id).
		Exec(ctx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// reserveBuildArtifact creates a durable build reference before S3 publication.
// Incrementing use_revision on the artifact row races directly with the GC
// claimant's CAS; whichever wins prevents the other side from deleting or
// reusing the same content-addressed object underneath an active build.
func (s *Store) ReserveBuildArtifact(ctx context.Context, id, replica string, artifact *domain.WorkerArtifact, previousID string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	// A content-addressed bundle and its static assets must have one metadata
	// owner so garbage collection cannot remove objects used by another ID.
	var previouslyStored bool
	err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM krun_worker_artifacts WHERE artifact_id=$1)`, previousID).Scan(&previouslyStored)
	if err != nil {
		return err
	}
	if previouslyStored {
		artifact.ID = previousID
	}
	flags, err := json.Marshal(artifact.CompatibilityFlags)
	if err != nil {
		return err
	}
	if !previouslyStored {
		if err := checkCapacity(ctx, tx, artifact.Organization, "artifact_bytes", int64(artifact.Size)); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `INSERT INTO krun_worker_artifacts
		(artifact_id, org_id, state, profile, archive_digest, manifest_digest, module_digest, compatibility_date, compatibility_flags, size_bytes, object_key, storage_location, bucket, created_at)
		VALUES ($1,$2,'staging',$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)
		ON CONFLICT (artifact_id) DO NOTHING`, artifact.ID, artifact.Organization,
			artifact.Profile, artifact.ArchiveDigest, artifact.ManifestDigest, artifact.ModuleDigest,
			artifact.CompatibilityDate, flags, artifact.Size, artifact.ObjectKey, artifact.StorageLocation, artifact.Bucket, artifact.Created); err != nil {
			return err
		}
	}
	var state string
	err = tx.QueryRow(ctx, `UPDATE krun_worker_artifacts SET use_revision=use_revision+1
		WHERE artifact_id=$1 AND state IN ('staging','finalized')
		  AND org_id=$2 AND profile=$3 AND archive_digest=$4 AND manifest_digest=$5 AND module_digest=$6
		  AND compatibility_date=$7 AND compatibility_flags=$8
		  AND size_bytes=$9 AND object_key=$10 AND storage_location=$11 AND bucket=$12
		RETURNING state`, artifact.ID, artifact.Organization, artifact.Profile, artifact.ArchiveDigest,
		artifact.ManifestDigest, artifact.ModuleDigest, artifact.CompatibilityDate, flags, artifact.Size, artifact.ObjectKey,
		artifact.StorageLocation, artifact.Bucket).Scan(&state)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrArtifactBeingCollected
	}
	if err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `UPDATE krun_worker_builds SET artifact_id=$2
		WHERE build_id=$1 AND state NOT IN ('succeeded','failed') AND claimed_by=$3`, id, artifact.ID, replica)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errors.New("build is no longer active")
	}
	return tx.Commit(ctx)
}

func (s *Store) FinishClaimedBuildWithArtifact(ctx context.Context, id, replica, state, message string, artifact domain.WorkerArtifact, logKey string) error {
	if !workerBuildTerminal(state) {
		return errors.New("finishBuildWithArtifact requires a terminal state")
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	flags, err := json.Marshal(artifact.CompatibilityFlags)
	if err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `UPDATE krun_worker_artifacts
		SET state='finalized', gc_claimed_by='', gc_claimed_at=NULL
		WHERE artifact_id=$1 AND state IN ('staging','finalized')
		  AND org_id=$2 AND profile=$3 AND archive_digest=$4 AND manifest_digest=$5 AND module_digest=$6
		  AND compatibility_date=$7 AND compatibility_flags=$8
		  AND size_bytes=$9 AND object_key=$10 AND storage_location=$11 AND bucket=$12`,
		artifact.ID, artifact.Organization, artifact.Profile, artifact.ArchiveDigest, artifact.ManifestDigest,
		artifact.ModuleDigest, artifact.CompatibilityDate, flags, artifact.Size, artifact.ObjectKey, artifact.StorageLocation, artifact.Bucket)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrArtifactBeingCollected
	}
	var worker string
	err = tx.QueryRow(ctx, `UPDATE krun_worker_builds
		SET state=$2, error=$3, artifact_id=$4, finished_at=now()
		WHERE build_id=$1 AND state NOT IN ('succeeded','failed')
		  AND ($5='' OR claimed_by=$5)
		RETURNING worker_id`, id, state, message, artifact.ID, replica).Scan(&worker)
	if errors.Is(err, pgx.ErrNoRows) {
		if replica != "" {
			return nil
		}
		return tx.Commit(ctx)
	}
	if err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `UPDATE krun_workers
		SET active_build_count=GREATEST(active_build_count-1,0), updated_at=now()
		WHERE worker_id=$1`, worker); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `UPDATE krun_worker_build_private SET log_key=$2 WHERE build_id=$1`, id, logKey); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
