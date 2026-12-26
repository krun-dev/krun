package storage

import (
	"context"
	"time"

	"github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/storage/models"
)

const WorkerConfigurationRetain = 30 * 24 * time.Hour

func (s *Store) RetainExpired(ctx context.Context) error {
	if err := s.retainWorkerConfigurations(ctx); err != nil {
		return err
	}
	if err := s.retainOrganizationInvitations(ctx); err != nil {
		return err
	}

	if _, err := s.pool.Exec(ctx, `DELETE FROM krun_workspace_invitations i WHERE i.invitation_id IN (
		SELECT invitation_id FROM krun_workspace_invitations
		WHERE expires_at <= now() OR NOT EXISTS (SELECT 1 FROM krun_workspaces w WHERE w.workspace_id=krun_workspace_invitations.workspace_id)
		ORDER BY expires_at LIMIT 1000
	) AND (i.expires_at <= now() OR NOT EXISTS (SELECT 1 FROM krun_workspaces w WHERE w.workspace_id=i.workspace_id))`); err != nil {
		return err
	}

	if _, err := s.pool.Exec(ctx, `DELETE FROM krun_directory_grants WHERE (namespace,kind,target_id,user_id) IN (
		SELECT namespace,kind,target_id,user_id FROM krun_directory_grants WHERE expires_at<=now() ORDER BY expires_at LIMIT 1000
	) AND expires_at<=now()`); err != nil {
		return err
	}
	if _, err := s.pool.Exec(ctx, `DELETE FROM krun_workspace_transfers WHERE transfer_id IN (
		SELECT transfer_id FROM krun_workspace_transfers WHERE expires_at<=now()-interval '30 days' ORDER BY expires_at LIMIT 1000
	) AND expires_at<=now()-interval '30 days'`); err != nil {
		return err
	}
	if _, err := s.pool.Exec(ctx, `DELETE FROM krun_api_key_credentials c WHERE c.expires_at IS NOT NULL AND (c.key_id,c.hash) IN (
		SELECT key_id,hash FROM krun_api_key_credentials
		WHERE expires_at IS NOT NULL
		AND (expires_at<=now() OR NOT EXISTS (
			SELECT 1 FROM krun_api_keys k WHERE k.key_id=krun_api_key_credentials.key_id AND NOT k.revoked
		)) ORDER BY expires_at LIMIT 1000
	) AND (c.expires_at<=now() OR NOT EXISTS (
		SELECT 1 FROM krun_api_keys k WHERE k.key_id=c.key_id AND NOT k.revoked
	))`); err != nil {
		return err
	}
	at := now()
	if _, err := s.pool.Exec(ctx, `DELETE FROM krun_worker_address_claims WHERE label IN
		(SELECT label FROM krun_worker_address_claims WHERE expires_at<=now() ORDER BY expires_at LIMIT 1000)
		AND expires_at<=now()`); err != nil {
		return err
	}
	// Idle timeout and absolute expiry match the checks in authenticate.
	sessionCutoff := at.Add(-30 * time.Minute)
	if _, err := s.pool.Exec(ctx, `DELETE FROM krun_worker_deployments d WHERE d.deployment_id IN (
		SELECT deployment_id FROM krun_worker_deployments
		WHERE expires_at<=now() OR NOT EXISTS(SELECT 1 FROM krun_worker_environments e WHERE e.worker_id=krun_worker_deployments.worker_id AND e.env_name=krun_worker_deployments.env_name)
		ORDER BY expires_at LIMIT 1000
	) AND (d.expires_at<=now() OR NOT EXISTS(SELECT 1 FROM krun_worker_environments e WHERE e.worker_id=d.worker_id AND e.env_name=d.env_name))`); err != nil {
		return err
	}
	if _, err := s.pool.Exec(ctx, `DELETE FROM krun_worker_retained_assets a WHERE (a.worker_id,a.env_name,a.version_id) IN (
		SELECT worker_id,env_name,version_id FROM krun_worker_retained_assets r
		WHERE r.expires_at <= now() OR NOT EXISTS(SELECT 1 FROM krun_worker_environments e WHERE e.worker_id=r.worker_id AND e.env_name=r.env_name)
		ORDER BY expires_at LIMIT 1000
	) AND (a.expires_at <= now() OR NOT EXISTS(SELECT 1 FROM krun_worker_environments e WHERE e.worker_id=a.worker_id AND e.env_name=a.env_name))`); err != nil {
		return err
	}
	statements := []struct {
		sql  string
		args []any
	}{
		{`DELETE FROM krun_worker_asset_session_files WHERE NOT EXISTS(SELECT 1 FROM krun_worker_asset_sessions s WHERE s.session_id=krun_worker_asset_session_files.session_id AND s.expires_at > $1)`, []any{at}},
		{`DELETE FROM krun_worker_asset_sessions WHERE expires_at <= $1`, []any{at}},
		{`DELETE FROM krun_oauth_authorizations WHERE expires_at <= $1`, []any{at}},
		{`DELETE FROM krun_oauth_refresh_tokens WHERE expires_at <= $1 OR NOT EXISTS(SELECT 1 FROM krun_oauth_grants g WHERE g.grant_id=krun_oauth_refresh_tokens.grant_id)`, []any{at}},
		{`DELETE FROM krun_oauth_grants WHERE expires_at <= $1`, []any{at}},
		{`DELETE FROM krun_rate_limits WHERE window_start < $1`, []any{at.Add(-rateLimitRetention)}},
		{`DELETE FROM krun_audits WHERE time < $1`, []any{at.Add(-AuditRetention)}},
		{`DELETE FROM krun_sessions WHERE absolute_at <= $1 OR (oauth_grant_id='' AND seen_at <= $2)`, []any{at, sessionCutoff}},
		{`DELETE FROM krun_browsers WHERE expires_at <= $1`, []any{at}},
		{`DELETE FROM krun_auth_states WHERE expires_at <= $1`, []any{at}},
		{`WITH expired AS (
   DELETE FROM krun_access_service_tokens WHERE ctid IN
   (SELECT ctid FROM krun_access_service_tokens WHERE expires_at <= now() OR revoked_at < now()-interval '1 day' LIMIT 1000)
   AND (expires_at <= now() OR revoked_at < now()-interval '1 day')
   RETURNING worker_id,env_name
  ) SELECT krun_runtime_touch('access_policy',id) FROM (SELECT DISTINCT worker_id||'/'||env_name id FROM expired) targets`, nil},
		{`DELETE FROM krun_access_handoffs WHERE expires_at <= $1`, []any{at}},
		{`DELETE FROM krun_access_sessions WHERE expires_at <= $1`, []any{at}},
		{`DELETE FROM krun_email_logins WHERE expires_at <= $1`, []any{at}},
		{`DELETE FROM krun_invitations WHERE expires_at <= $1`, []any{at}},
		{`DELETE FROM krun_worker_idempotency WHERE created_at <= $1`, []any{at.Add(-workerIdempotencyRetain)}},
		{`DELETE FROM krun_worker_operations WHERE state IN ('succeeded','failed','available','superseded') AND created_at <= $1`, []any{at.Add(-workerOperationRetain)}},
		{`UPDATE krun_worker_build_private SET log_key='' WHERE build_id IN (SELECT p.build_id FROM krun_worker_build_private p JOIN krun_worker_builds b ON b.build_id=p.build_id WHERE b.created_at<=$1 AND length(p.log_key)>0 ORDER BY b.created_at LIMIT 1000)`, []any{at.Add(-workerBuildLogRetain)}},
		{`WITH victims AS MATERIALIZED (SELECT version_id, use_revision FROM krun_worker_versions rel WHERE rel.created_at<=$1
 AND NOT EXISTS(SELECT 1 FROM krun_worker_environments e WHERE e.version_id=rel.version_id)
 AND NOT EXISTS(SELECT 1 FROM krun_worker_environments e WHERE e.candidate_version_id=rel.version_id)
 AND NOT EXISTS(SELECT 1 FROM krun_worker_environments e WHERE e.confirmed_version_id=rel.version_id)
 AND NOT EXISTS(SELECT 1 FROM krun_worker_deployments d WHERE d.version_id=rel.version_id)
 AND NOT EXISTS(SELECT 1 FROM krun_worker_deployments d WHERE d.candidate_version_id=rel.version_id)
 AND NOT EXISTS(SELECT 1 FROM krun_worker_retained_assets a WHERE a.version_id=rel.version_id AND a.expires_at>now())
 AND NOT EXISTS(SELECT 1 FROM krun_worker_history h WHERE h.version_id=rel.version_id)
 AND NOT EXISTS(SELECT 1 FROM krun_worker_versions src CROSS JOIN LATERAL jsonb_each(src.service_bindings) b WHERE b.value->>'version_id'=rel.version_id)
 AND NOT EXISTS(SELECT 1 FROM krun_worker_environments src CROSS JOIN LATERAL jsonb_each(src.service_bindings) b WHERE b.value->>'version_id'=rel.version_id)
 AND NOT EXISTS(SELECT 1 FROM krun_worker_operations o WHERE o.version_id=rel.version_id)
 AND NOT EXISTS(SELECT 1 FROM krun_worker_operations o WHERE o.candidate_version_id=rel.version_id)
 ORDER BY rel.created_at LIMIT 1000)
 DELETE FROM krun_worker_versions v USING victims WHERE v.version_id=victims.version_id AND v.use_revision=victims.use_revision`, []any{at.Add(-WorkerArtifactRetain)}},
		{`DELETE FROM krun_worker_secret_versions WHERE secret_version_id IN (SELECT secret.secret_version_id FROM krun_worker_secret_versions secret WHERE secret.created_at<=$1
 AND NOT EXISTS(SELECT 1 FROM krun_worker_environments e WHERE krun_jsonb_values(e.secret_bindings) @> ARRAY[secret.secret_version_id])
 AND NOT EXISTS(SELECT 1 FROM krun_worker_versions v WHERE krun_jsonb_values(v.secret_bindings) @> ARRAY[secret.secret_version_id])
 AND NOT EXISTS(SELECT 1 FROM krun_worker_configurations c WHERE krun_jsonb_values(c.secret_bindings) @> ARRAY[secret.secret_version_id]) ORDER BY secret.created_at LIMIT 1000)`, []any{at.Add(-WorkerArtifactRetain)}},
	}
	for _, statement := range statements {
		if _, err := s.pool.Exec(ctx, boundedRetentionDelete(statement.sql), statement.args...); err != nil {
			return err
		}
	}
	// Re-enqueue scopes when their cleanup records expire so retained legacy
	// build metadata is removed without keeping a hot scope for 31 days.
	if _, err := s.pool.Exec(ctx, `WITH expired AS (
        DELETE FROM krun_worker_cleanup WHERE worker_id IN (
            SELECT worker_id FROM krun_worker_cleanup WHERE completed_at < now() - interval '31 days' LIMIT 1000
        ) AND completed_at < now() - interval '31 days' RETURNING worker_id
    ) INSERT INTO worker_retention_scopes(worker_id) SELECT worker_id FROM expired
      ON CONFLICT(worker_id) DO UPDATE SET generation=nextval('worker_dirty_seq')`); err != nil {
		return err
	}
	if err := s.retainWorkerScopes(ctx); err != nil {
		return err
	}
	return s.retainOrphanInputs(ctx)
}

// garbageArtifacts returns metadata whose version references have expired.
// The controller removes the S3 objects first and only then calls
// deleteGarbageArtifact, so a temporary object-store outage never loses the
// keys needed for a later cleanup attempt.
const workerArtifactGCLease = "10 minutes"

func (s *Store) GarbageArtifacts(ctx context.Context, cutoff time.Time, limit int) ([]domain.WorkerArtifact, error) {
	rows, err := s.pool.Query(ctx, `SELECT artifact_id, org_id, state, archive_digest,
		manifest_digest, module_digest, size_bytes, object_key, storage_location, bucket, created_at, use_revision
		FROM krun_worker_artifacts a
		WHERE a.created_at <= $1 AND (
			a.state IN ('staging','finalized') OR (a.state='deleting' AND (a.gc_claimed_at IS NULL OR a.gc_claimed_at < now() - $3::interval))
		) AND NOT EXISTS (
			SELECT 1 FROM krun_worker_versions r WHERE r.artifact_id=a.artifact_id
		) AND NOT EXISTS (
			SELECT 1 FROM krun_worker_builds b WHERE b.artifact_id=a.artifact_id
		)
		ORDER BY a.created_at LIMIT $2`, cutoff, limit, workerArtifactGCLease)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.WorkerArtifact{}
	for rows.Next() {
		var a domain.WorkerArtifact
		if err := rows.Scan(&a.ID, &a.Organization, &a.State, &a.ArchiveDigest,
			&a.ManifestDigest, &a.ModuleDigest, &a.Size, &a.ObjectKey,
			&a.StorageLocation, &a.Bucket, &a.Created, &a.UseRevision); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) ClaimGarbageArtifact(ctx context.Context, id, replica string, expectedRevision int64) (bool, error) {
	result, err := s.orm.NewUpdate().Model((*models.Artifact)(nil)).
		Set("state = 'deleting'").
		Set("gc_claimed_by = ?", replica).
		Set("gc_claimed_at = now()").
		Where("artifact_id = ?", id).
		Where("(state IN ('staging','finalized') OR (state = 'deleting' AND (gc_claimed_at IS NULL OR gc_claimed_at < now() - ?::interval)))", workerArtifactGCLease).
		Where("use_revision = ?", expectedRevision).
		Where("NOT EXISTS (SELECT 1 FROM krun_worker_versions r WHERE r.artifact_id = krun_worker_artifacts.artifact_id)").
		Where("NOT EXISTS (SELECT 1 FROM krun_worker_builds b WHERE b.artifact_id = krun_worker_artifacts.artifact_id)").
		Exec(ctx)
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	return count == 1, err
}

func (s *Store) DeleteGarbageArtifact(ctx context.Context, id, replica string) error {
	_, err := s.orm.NewDelete().Model((*models.Artifact)(nil)).
		Where("artifact_id = ?", id).
		Where("state = 'deleting'").
		Where("gc_claimed_by = ?", replica).
		Where("NOT EXISTS (SELECT 1 FROM krun_worker_versions r WHERE r.artifact_id = krun_worker_artifacts.artifact_id)").
		Where("NOT EXISTS (SELECT 1 FROM krun_worker_builds b WHERE b.artifact_id = krun_worker_artifacts.artifact_id)").
		Exec(ctx)
	return err
}

// blockGarbageArtifact turns an object owned by an unknown storage location
// into a durable, observable tombstone. Retrying with the current credentials
// can never succeed; an operator must clean the old store and then remove (or
// deliberately re-home) this metadata row.
func (s *Store) BlockGarbageArtifact(ctx context.Context, id, replica string, expectedRevision int64) (bool, error) {
	result, err := s.orm.NewUpdate().Model((*models.Artifact)(nil)).
		Set("state = 'cleanup_blocked'").
		Set("gc_claimed_by = ?", replica).
		Set("gc_claimed_at = now()").
		Where("artifact_id = ?", id).
		Where("use_revision = ?", expectedRevision).
		Where("state IN ('staging','finalized','deleting')").
		Where("NOT EXISTS (SELECT 1 FROM krun_worker_versions r WHERE r.artifact_id = krun_worker_artifacts.artifact_id)").
		Where("NOT EXISTS (SELECT 1 FROM krun_worker_builds b WHERE b.artifact_id = krun_worker_artifacts.artifact_id)").
		Exec(ctx)
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	return count == 1, err
}

// RunRetention bounds each cleanup cycle independently; callers choose logging.
func (s *Store) RunRetention(ctx context.Context, interval time.Duration, onError func(error)) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			cycle, cancel := context.WithTimeout(ctx, 20*time.Second)
			err := s.RetainExpired(cycle)
			cancel()
			if err != nil && onError != nil {
				onError(err)
			}
		}
	}
}
