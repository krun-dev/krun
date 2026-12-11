CREATE TABLE IF NOT EXISTS krun_directory_mappings (
 namespace text NOT NULL,
 kind text NOT NULL CHECK (kind IN ('organization', 'workspace')),
 external_id text NOT NULL,
 target_id text NOT NULL,
 active boolean NOT NULL DEFAULT true,
 revision integer NOT NULL DEFAULT 1,
 PRIMARY KEY (namespace,kind,external_id)
);
CREATE INDEX IF NOT EXISTS krun_directory_mappings_target ON krun_directory_mappings(kind,target_id);

CREATE TABLE IF NOT EXISTS krun_directory_grants (
 namespace text NOT NULL,
 kind text NOT NULL CHECK (kind IN ('organization', 'workspace')),
 target_id text NOT NULL,
 user_id text NOT NULL,
 role text NOT NULL,
 expires_at timestamptz NOT NULL,
 PRIMARY KEY (namespace,kind,target_id,user_id)
);
CREATE INDEX IF NOT EXISTS krun_directory_grants_user ON krun_directory_grants(user_id);
CREATE INDEX IF NOT EXISTS krun_directory_grants_expiry ON krun_directory_grants(expires_at);

CREATE TABLE IF NOT EXISTS krun_access_blocks (
 kind text NOT NULL CHECK (kind IN ('organization', 'workspace')),
 target_id text NOT NULL,
 user_id text NOT NULL,
 PRIMARY KEY (kind,target_id,user_id)
);
CREATE INDEX IF NOT EXISTS krun_access_blocks_user ON krun_access_blocks(user_id);
