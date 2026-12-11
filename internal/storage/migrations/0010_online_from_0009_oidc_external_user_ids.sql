ALTER TABLE krun_users ADD COLUMN IF NOT EXISTS external_id text NOT NULL DEFAULT '';
ALTER TABLE krun_oidc_directory_settings ADD COLUMN IF NOT EXISTS user_id_claim text;
CREATE UNIQUE INDEX IF NOT EXISTS krun_users_external_id ON krun_users (source, external_id) WHERE external_id <> '';
