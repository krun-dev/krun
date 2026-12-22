-- Add preview_alias and deployed_from columns to krun_worker_versions for
-- Cloudflare Version URL aliases (--preview-alias) and accurate
-- last_deployed_from reporting. Both columns default to empty string so
-- existing binaries from 0001 remain compatible.
ALTER TABLE krun_worker_versions ADD COLUMN IF NOT EXISTS preview_alias text NOT NULL DEFAULT '';
ALTER TABLE krun_worker_versions ADD COLUMN IF NOT EXISTS deployed_from text NOT NULL DEFAULT '';
