-- Pin version rows against concurrent retention GC via use_revision, isolate
-- recreated preview environment history/rollback via min_history_revision, and
-- add single-column indexes for split NOT EXISTS version retention checks.
ALTER TABLE krun_worker_versions ADD COLUMN IF NOT EXISTS use_revision bigint NOT NULL DEFAULT 0;
ALTER TABLE krun_worker_environments ADD COLUMN IF NOT EXISTS min_history_revision integer NOT NULL DEFAULT 0;

CREATE INDEX IF NOT EXISTS krun_worker_environments_candidate_version ON krun_worker_environments(candidate_version_id) WHERE candidate_version_id<>'';
CREATE INDEX IF NOT EXISTS krun_worker_deployments_version ON krun_worker_deployments(version_id);
CREATE INDEX IF NOT EXISTS krun_worker_deployments_candidate_version ON krun_worker_deployments(candidate_version_id) WHERE candidate_version_id<>'';
CREATE INDEX IF NOT EXISTS krun_worker_operations_candidate_version ON krun_worker_operations(candidate_version_id) WHERE candidate_version_id<>'';
CREATE INDEX IF NOT EXISTS krun_worker_retained_assets_version ON krun_worker_retained_assets(version_id);
