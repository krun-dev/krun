package storage

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// PublishedAssetHosts identifies active routes for an immutable artifact in a
// single runtime pool. The caller resolves each route's configured visibility.
func (s *Store) PublishedAssetHosts(ctx context.Context, organization, worker, digest, pool string) ([]string, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT DISTINCT r.host
		FROM worker_runtime_bindings r
		JOIN krun_resources res ON res.resource_id=r.worker_id AND res.kind='worker' AND res.workspace_id=$2
		JOIN krun_worker_environments e ON e.worker_id=r.worker_id AND e.env_name=r.env_name AND e.enabled
		JOIN krun_worker_placements p ON p.worker_id=r.worker_id AND p.pool_id=r.pool AND p.org_id=$2 AND p.role='primary' AND p.state='active'
		JOIN krun_worker_versions v ON v.worker_id=r.worker_id AND v.env_name=r.env_name AND (
			(r.fixed_version_id<>'' AND v.version_id=r.fixed_version_id) OR (r.fixed_version_id='' AND (
				(v.version_id=e.version_id AND e.candidate_weight<100000)
				OR (v.version_id=e.candidate_version_id AND e.candidate_weight>0)
				OR EXISTS (SELECT 1 FROM krun_worker_retained_assets a WHERE a.worker_id=e.worker_id
					AND a.env_name=e.env_name AND a.version_id=v.version_id AND a.expires_at>now())
			))
		)
		WHERE r.worker_id = $1 AND v.org_id = $2 AND v.archive_digest = $3 AND r.pool = $4
		  AND r.enabled AND r.public AND (r.expires_at IS NULL OR r.expires_at > now())`,
		worker, organization, digest, pool)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}
