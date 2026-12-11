ALTER TABLE krun_api_keys ADD COLUMN IF NOT EXISTS workspace_id text NOT NULL DEFAULT '';
ALTER TABLE krun_api_keys ADD COLUMN IF NOT EXISTS created_by text NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS krun_api_keys_workspace ON krun_api_keys(workspace_id, key_id) WHERE workspace_id <> '';
