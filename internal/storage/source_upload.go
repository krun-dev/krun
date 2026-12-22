package storage

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/storage/models"
)

const workerSourceGCLease = "10 minutes"

type SourceUpload struct {
	Key          string
	Organization string
	UseRevision  int64
}

// issueWorkerSourceUpload records the capability before its presigned URL is
// returned. Builds only accept keys present here, so an old arbitrary object
// cannot be introduced while object GC is deciding whether to delete it.
func (s *Store) IssueWorkerSourceUpload(ctx context.Context, key, organization string) error {
	row := models.SourceUpload{
		ObjectKey: key,
		OrgID:     organization,
		State:     "issued",
		CreatedAt: now(),
	}
	_, err := s.orm.NewInsert().Model(&row).
		Column("object_key", "org_id", "state", "created_at").
		On("CONFLICT (object_key) DO NOTHING").
		Returning("NULL").
		Exec(ctx)
	return err
}

// reserveWorkerSourceUpload runs inside the build insertion transaction. Its
// use_revision is the arbitration token shared with GC: reservation and a
// stale deletion claim cannot both win.
func reserveWorkerSourceUpload(ctx context.Context, tx pgx.Tx, key, organization, build string) error {
	if key == "" {
		return nil
	}
	tag, err := tx.Exec(ctx, `UPDATE krun_worker_source_uploads
		SET state='reserved', build_id=$3, use_revision=use_revision+1,
		    gc_claimed_by='', gc_claimed_at=NULL
		WHERE object_key=$1 AND org_id=$2 AND state='issued'
		  AND created_at > now() - $4::interval`, key, organization, build, WorkerUploadRetain.String())
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return domain.Invalid("WORKER_SOURCE_UPLOAD_INVALID", "Source upload is missing, expired, or already used")
	}
	return nil
}

// registerGeneratedBuildSource protects a freshly-created repository/inline
// bundle. These objects are new (and therefore outside the age-based GC
// window), so registering immediately after upload is sufficient; the build
// row and metadata become visible atomically.
func (s *Store) registerGeneratedBuildSource(ctx context.Context, build, organization, key string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err = registerGeneratedBuildSourceTx(ctx, tx, build, organization, key); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func registerGeneratedBuildSourceTx(ctx context.Context, tx pgx.Tx, build, organization, key string) error {
	if _, err := tx.Exec(ctx, `INSERT INTO krun_worker_source_uploads
		(object_key, org_id, state, build_id, use_revision, created_at)
		VALUES ($1,$2,'reserved',$3,1,now())
		ON CONFLICT (object_key) DO UPDATE SET
			state='reserved', build_id=excluded.build_id,
			use_revision=krun_worker_source_uploads.use_revision+1,
			gc_claimed_by='', gc_claimed_at=NULL
		WHERE krun_worker_source_uploads.state<>'deleting'`, key, organization, build); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `UPDATE krun_worker_build_private
		SET source_key=$2, files=NULL WHERE build_id=$1`, build, key)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errors.New("build source row is unavailable")
	}
	return nil
}

func (s *Store) GarbageWorkerSourceUploads(ctx context.Context, cutoff time.Time, limit int) ([]SourceUpload, error) {
	var rows []models.SourceUpload
	err := s.orm.NewSelect().Model(&rows).
		Column("object_key", "org_id", "use_revision").
		Where("created_at <= ?", cutoff).
		Where("(state IN ('issued','reserved') OR (state = 'deleting' AND (gc_claimed_at IS NULL OR gc_claimed_at < now() - ?::interval)))", workerSourceGCLease).
		Where("NOT EXISTS (SELECT 1 FROM krun_worker_build_private p WHERE p.source_key = krun_worker_source_uploads.object_key)").
		OrderExpr("created_at, object_key").
		Limit(int64(limit)).
		Scan(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]SourceUpload, 0, len(rows))
	for _, r := range rows {
		out = append(out, SourceUpload{Key: r.ObjectKey, Organization: r.OrgID, UseRevision: r.UseRevision})
	}
	return out, nil
}

func (s *Store) ClaimGarbageWorkerSourceUpload(ctx context.Context, key, replica string, expectedRevision int64) (bool, error) {
	result, err := s.orm.NewUpdate().Model((*models.SourceUpload)(nil)).
		Set("state = 'deleting'").
		Set("gc_claimed_by = ?", replica).
		Set("gc_claimed_at = now()").
		Where("object_key = ?", key).
		Where("use_revision = ?", expectedRevision).
		Where("(state IN ('issued','reserved') OR (state = 'deleting' AND (gc_claimed_at IS NULL OR gc_claimed_at < now() - ?::interval)))", workerSourceGCLease).
		Where("NOT EXISTS (SELECT 1 FROM krun_worker_build_private p WHERE p.source_key = krun_worker_source_uploads.object_key)").
		Exec(ctx)
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	return count == 1, err
}

func (s *Store) DeleteGarbageWorkerSourceUpload(ctx context.Context, key, replica string) error {
	_, err := s.orm.NewDelete().Model((*models.SourceUpload)(nil)).
		Where("object_key = ?", key).
		Where("state = 'deleting'").
		Where("gc_claimed_by = ?", replica).
		Where("NOT EXISTS (SELECT 1 FROM krun_worker_build_private p WHERE p.source_key = krun_worker_source_uploads.object_key)").
		Exec(ctx)
	return err
}
