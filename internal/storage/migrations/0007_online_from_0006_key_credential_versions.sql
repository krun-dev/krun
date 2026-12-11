CREATE TABLE IF NOT EXISTS krun_previous_key_credentials (
 hash text PRIMARY KEY,
 key_id text NOT NULL,
 expires_at timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS krun_previous_key_credentials_key ON krun_previous_key_credentials(key_id);
CREATE INDEX IF NOT EXISTS krun_previous_key_credentials_expiry ON krun_previous_key_credentials(expires_at);
