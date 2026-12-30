-- Maintenance migration: give every non-template Worker environment a
-- non-reusable prv_ instance_id and pin version snapshots to env_instance_id.
-- Legacy Preview environments, versions, and configurations must be cleared
-- before running this migration (enforced by preflight and CHECK constraints);
-- production and @previews-base are preserved intact.
ALTER TABLE krun_worker_environments
	ADD COLUMN IF NOT EXISTS instance_id text NOT NULL DEFAULT '';
UPDATE krun_worker_environments
	SET instance_id = 'prv_' || replace(gen_random_uuid()::text, '-', '')
	WHERE instance_id = '' AND env_name = 'production';
UPDATE krun_worker_environments
	SET instance_id = ''
	WHERE env_name = '@previews-base' AND instance_id <> '';
ALTER TABLE krun_worker_environments
	ALTER COLUMN instance_id SET DEFAULT ('prv_' || replace(gen_random_uuid()::text, '-', ''));
ALTER TABLE krun_worker_environments
	ADD CONSTRAINT krun_worker_environments_instance_id_check
	CHECK ((env_name = '@previews-base' AND instance_id = '') OR (env_name <> '@previews-base' AND starts_with(instance_id, 'prv_') AND length(instance_id) > 4));
CREATE UNIQUE INDEX IF NOT EXISTS krun_worker_environments_instance_id
	ON krun_worker_environments(worker_id, instance_id) WHERE instance_id <> '';

ALTER TABLE krun_worker_versions
	ADD COLUMN IF NOT EXISTS env_instance_id text NOT NULL DEFAULT '';
UPDATE krun_worker_versions v
	SET env_instance_id = e.instance_id
	FROM krun_worker_environments e
	WHERE v.env_instance_id = ''
	  AND v.env_name = 'production'
	  AND e.worker_id = v.worker_id
	  AND e.env_name = 'production'
	  AND e.instance_id <> '';
ALTER TABLE krun_worker_versions
	ADD CONSTRAINT krun_worker_versions_preview_instance_id_check
	CHECK (env_name = 'production' OR (starts_with(env_instance_id, 'prv_') AND length(env_instance_id) > 4));
