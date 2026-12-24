package storage

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/krun-dev/krun/internal/domain"
)

// A Version URL serves before deployment. Require its live route in the
// authenticated placement, not just the upload flag (which survives expiry).
// Callers join version v and placement p and check the enabled environment.
const liveVersionURL = `(v.version_url AND EXISTS (
	SELECT 1 FROM worker_runtime_bindings route
	JOIN krun_workers owner ON owner.worker_id=route.worker_id AND owner.org_id=v.org_id
	WHERE route.worker_id=v.worker_id AND route.env_name=v.env_name
	AND route.fixed_version_id=v.version_id AND route.pool=p.pool_id
	AND route.enabled AND route.expires_at>now() AND NOT owner.preview_urls_disabled
))`

// RuntimeBucket resolves exactly one live binding. No hot
// path writes or tenant-wide IAM/state load are needed.
func (s *Store) RuntimeBucket(ctx context.Context, versionID, binding, pool string) (domain.WorkerBucket, error) {
	var bucket domain.WorkerBucket
	err := s.pool.QueryRow(ctx, `SELECT k.bucket_id,k.org_id,k.name,k.store_id,k.enabled,k.revision,k.created_at
 FROM krun_worker_versions v
 JOIN krun_resources r ON r.resource_id=v.worker_id AND r.workspace_id=v.org_id AND r.kind='worker'
 JOIN krun_worker_buckets k ON k.bucket_id=(v.r2_bindings->>$2) AND k.org_id=r.workspace_id AND k.enabled
 JOIN krun_worker_environments e ON e.worker_id=v.worker_id AND e.env_name=v.env_name AND e.enabled
 JOIN krun_workers w ON w.worker_id=v.worker_id AND w.org_id=v.org_id
 JOIN krun_organizations o ON o.org_id=r.org_id
 JOIN krun_worker_placements p ON p.worker_id=v.worker_id AND p.org_id=v.org_id
    AND p.pool_id=$3 AND p.state IN ('preparing','ready','active')
 WHERE v.version_id=$1 AND (v.r2_bindings ? $2)
 AND (v.version_id IN (e.version_id,e.candidate_version_id) OR `+liveVersionURL+` OR EXISTS(SELECT 1 FROM krun_worker_deployments d WHERE v.version_id IN (d.version_id,d.candidate_version_id) AND d.committed_at IS NOT NULL AND d.expires_at>now()))`, versionID, binding, pool).Scan(&bucket.ID, &bucket.Organization, &bucket.Name, &bucket.Store, &bucket.Enabled, &bucket.Revision, &bucket.Created)
	if errors.Is(err, pgx.ErrNoRows) {
		err = domain.NotFound()
	}
	return bucket, err
}
