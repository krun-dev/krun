ALTER TABLE worker_runtime_sessions ADD COLUMN access_protocol boolean NOT NULL DEFAULT false;

CREATE TABLE IF NOT EXISTS krun_access_policies (
 worker_id text NOT NULL,
 env_name text NOT NULL,
 aud text NOT NULL UNIQUE,
 mode text NOT NULL CHECK (mode IN ('public','authenticated','restricted')),
 providers text[] NOT NULL,
 allow_rules jsonb NOT NULL,
 exclude_rules jsonb NOT NULL,
 bypass_paths text[] NOT NULL,
 identity_delivery text NOT NULL CHECK (identity_delivery IN ('none','headers','signed_jwt')),
 identity_fields text[] NOT NULL,
 session_duration text NOT NULL,
 policy_version bigint NOT NULL CHECK (policy_version > 0),
 revoked_before_ms bigint NOT NULL DEFAULT 0,
 reauth_after_ms bigint NOT NULL DEFAULT 0,
 updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(worker_id,env_name)
);

CREATE TABLE IF NOT EXISTS krun_access_service_tokens (
 client_id text PRIMARY KEY,
 worker_id text NOT NULL,
 env_name text NOT NULL,
 name text NOT NULL,
 secret_hash text NOT NULL,
 expires_at timestamptz NOT NULL,
 revoked_at timestamptz
);
CREATE INDEX IF NOT EXISTS access_tokens_by_env ON krun_access_service_tokens(worker_id,env_name);
CREATE INDEX IF NOT EXISTS access_tokens_expiry ON krun_access_service_tokens(expires_at);

CREATE TABLE IF NOT EXISTS krun_access_sessions (
 id text PRIMARY KEY,
 id_hash text UNIQUE NOT NULL,
 provider_id text NOT NULL,
 subject text NOT NULL,
 sub text NOT NULL,
 user_id text NOT NULL,
 email text NOT NULL,
 email_verified boolean NOT NULL,
 name text NOT NULL,
 groups jsonb NOT NULL,
 authenticated_at_ms bigint NOT NULL,
 expires_at timestamptz NOT NULL,
 revoked_at timestamptz
);
CREATE INDEX IF NOT EXISTS access_sessions_expiry ON krun_access_sessions(expires_at);

CREATE TABLE IF NOT EXISTS krun_access_handoffs (
 code_hash text PRIMARY KEY,
 state_hash text NOT NULL,
 session_id text NOT NULL,
 target_host text NOT NULL,
 aud text NOT NULL,
 worker_id text NOT NULL,
 environment text NOT NULL,
 policy_version bigint NOT NULL,
 route_generation bigint NOT NULL,
 redirect_path text NOT NULL,
 expires_at timestamptz NOT NULL,
 consumed_at timestamptz,
 login_context jsonb
);
CREATE INDEX IF NOT EXISTS access_handoffs_expiry ON krun_access_handoffs(expires_at);

CREATE TABLE IF NOT EXISTS krun_access_events (
 worker_id text NOT NULL,
 env_name text NOT NULL,
 aud text NOT NULL,
 policy_version bigint NOT NULL,
 actor text NOT NULL,
 action text NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(aud,policy_version)
);
CREATE INDEX IF NOT EXISTS access_events_expiry ON krun_access_events(created_at);
