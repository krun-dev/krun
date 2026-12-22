package storage

import (
	"context"

	"github.com/krun-dev/krun/internal/storage/models"
)

type WorkerCleanup struct {
	Worker       string
	Organization string
}

// PendingWorkerCleanups returns only a bounded page. Cleanup is idempotent, so
// replicas can safely process the same task without a process-wide leader.
func (s *Store) PendingWorkerCleanups(ctx context.Context, limit int) ([]WorkerCleanup, error) {
	var rows []models.Cleanup
	err := s.orm.NewSelect().Model(&rows).
		Column("worker_id", "org_id").
		Where("next_attempt_at <= now()").
		OrderExpr("next_attempt_at, worker_id").
		Limit(int64(limit)).
		Scan(ctx)
	if err != nil {
		return nil, err
	}
	result := make([]WorkerCleanup, 0, len(rows))
	for _, row := range rows {
		result = append(result, WorkerCleanup{Worker: row.WorkerID, Organization: row.OrgID})
	}
	return result, nil
}

func (s *Store) WorkerCleanupLegacyJobs(ctx context.Context, worker, after string, limit int) ([]string, error) {
	var jobs []string
	err := s.orm.NewSelect().Model((*models.Build)(nil)).
		Distinct().
		Column("job").
		Where("worker_id = ?", worker).
		Where("job > ?", after).
		Where("job <> ''").
		Order("job ASC").
		Limit(int64(limit)).
		Scan(ctx, &jobs)
	return jobs, err
}

func (s *Store) UpdateWorkerCleanup(ctx context.Context, worker string, complete bool, failure string) error {
	if len(failure) > 1000 {
		failure = failure[:1000]
	}
	_, err := s.orm.NewUpdate().Model((*models.Cleanup)(nil)).
		Set("attempts = attempts + 1").
		Set("last_error = ?", failure).
		Set("next_attempt_at = now() + CASE WHEN ? THEN interval '1 hour' ELSE interval '15 seconds' END", complete).
		Set("completed_at = CASE WHEN ? THEN COALESCE(completed_at, now()) ELSE NULL END", complete).
		Where("worker_id = ?", worker).
		Exec(ctx)
	return err
}
