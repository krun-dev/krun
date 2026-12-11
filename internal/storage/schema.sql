
CREATE TABLE IF NOT EXISTS krun_meta (
	key   text PRIMARY KEY,
	value text NOT NULL
);

CREATE SEQUENCE IF NOT EXISTS krun_revision_seq;
INSERT INTO krun_meta (key, value) VALUES
	('revision','0'),
	('bootstrapped','0'),
	('worker_config_head','0'),
	('worker_config_epoch',replace(gen_random_uuid()::text,'-',''))
ON CONFLICT (key) DO NOTHING;

CREATE TABLE IF NOT EXISTS krun_audits (
	id              text PRIMARY KEY,
	time            timestamptz NOT NULL,
	actor           text NOT NULL DEFAULT '',
	credential      text NOT NULL DEFAULT '',
	key_id          text NOT NULL DEFAULT '',
	action          text NOT NULL DEFAULT '',
	resource        text NOT NULL DEFAULT '',
	organization_id text NOT NULL DEFAULT '',
	allowed         boolean NOT NULL DEFAULT false,
	request_id      text NOT NULL DEFAULT '',
	revision        integer NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS krun_audits_time ON krun_audits (time DESC);

CREATE TABLE IF NOT EXISTS krun_identity_sources (
	source      text PRIMARY KEY,
	fingerprint text NOT NULL
);

CREATE TABLE IF NOT EXISTS krun_identity_providers (
	provider_id text PRIMARY KEY,
	source      text NOT NULL,
	namespace   text NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS krun_identity_providers_ns ON krun_identity_providers (namespace);

CREATE TABLE IF NOT EXISTS krun_oidc_directory_settings (
 provider_id text NOT NULL,
 source_id text NOT NULL,
 revision integer NOT NULL CHECK (revision > 0),
 enabled boolean NOT NULL,
 settings jsonb NOT NULL,
 user_id_claim text,
 PRIMARY KEY (provider_id, source_id)
);

CREATE TABLE IF NOT EXISTS krun_users (
	user_id      text PRIMARY KEY,
	source       text NOT NULL,
	subject      text NOT NULL,
	external_id  text NOT NULL DEFAULT '',
	name         text NOT NULL DEFAULT '',
	email        text NOT NULL DEFAULT '',
	email_verified boolean NOT NULL DEFAULT false,
	status       text NOT NULL DEFAULT 'active',
	auth_version integer NOT NULL DEFAULT 1,
	created_at   timestamptz NOT NULL DEFAULT now(),
	updated_at   timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX IF NOT EXISTS krun_users_identity ON krun_users (source, subject);
CREATE UNIQUE INDEX IF NOT EXISTS krun_users_external_id ON krun_users (source, external_id) WHERE external_id <> '';

CREATE TABLE IF NOT EXISTS krun_organizations (
	require_org_membership boolean NOT NULL DEFAULT false,
	disable_personal_keys boolean NOT NULL DEFAULT false,
	disable_machine_keys boolean NOT NULL DEFAULT false,
	org_id     text PRIMARY KEY,
 short_name text NOT NULL DEFAULT '',
	name       text NOT NULL,
	revision   integer NOT NULL DEFAULT 1,
	created_at timestamptz NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX IF NOT EXISTS krun_organizations_short_name ON krun_organizations(short_name) WHERE short_name <> '';

CREATE TABLE IF NOT EXISTS krun_org_sources (
	org_id text NOT NULL,
	source text NOT NULL,
	PRIMARY KEY (org_id, source)
);

CREATE TABLE IF NOT EXISTS krun_members (
	org_id     text NOT NULL,
	user_id    text NOT NULL,
	created_at timestamptz NOT NULL DEFAULT now(),
	PRIMARY KEY (org_id, user_id)
);
CREATE INDEX IF NOT EXISTS krun_members_user ON krun_members (user_id);

CREATE TABLE IF NOT EXISTS krun_groups (
	group_id   text PRIMARY KEY,
	scope_kind text NOT NULL,
	scope_id   text NOT NULL,
	name       text NOT NULL,
	revision   integer NOT NULL DEFAULT 1
);
CREATE INDEX IF NOT EXISTS krun_groups_scope ON krun_groups (scope_kind, scope_id);

CREATE TABLE IF NOT EXISTS krun_group_members (
	group_id text NOT NULL,
	user_id  text NOT NULL,
	PRIMARY KEY (group_id, user_id)
);
CREATE INDEX IF NOT EXISTS krun_group_members_user ON krun_group_members (user_id);

CREATE TABLE IF NOT EXISTS krun_assignments (
	assignment_id text PRIMARY KEY,
	subject_kind  text NOT NULL,
	subject_id    text NOT NULL,
	role          text NOT NULL,
	scope_kind    text NOT NULL,
	scope_id      text NOT NULL,
	conditions    jsonb NOT NULL DEFAULT '{}'::jsonb,
	revision      integer NOT NULL DEFAULT 1
);
CREATE INDEX IF NOT EXISTS krun_assignments_subject ON krun_assignments (subject_kind, subject_id);

CREATE TABLE IF NOT EXISTS krun_workspaces (
	require_org_membership boolean NOT NULL DEFAULT false,
	disable_personal_keys boolean NOT NULL DEFAULT false,
	disable_machine_keys boolean NOT NULL DEFAULT false,
 workspace_id text PRIMARY KEY,
 org_id text NOT NULL,
 name text NOT NULL,
 revision integer NOT NULL DEFAULT 1,
 ownership_revision integer NOT NULL DEFAULT 1
);
CREATE INDEX IF NOT EXISTS krun_workspaces_org ON krun_workspaces(org_id, workspace_id);

CREATE TABLE IF NOT EXISTS krun_workspace_members (
 workspace_id text NOT NULL,
 user_id text NOT NULL,
 role text NOT NULL CHECK (role IN ('viewer', 'developer', 'workspace_admin')),
 PRIMARY KEY (workspace_id, user_id)
);
CREATE INDEX IF NOT EXISTS krun_workspace_members_user ON krun_workspace_members(user_id, workspace_id);

CREATE TABLE IF NOT EXISTS krun_workspace_invitations (
 invitation_id text PRIMARY KEY,
 workspace_id text NOT NULL,
 user_id text NOT NULL,
 inviter_user_id text NOT NULL,
 role text NOT NULL CHECK (role IN ('viewer', 'developer', 'workspace_admin')),
 expires_at timestamptz NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS krun_workspace_invitations_member ON krun_workspace_invitations(workspace_id, user_id);
CREATE INDEX IF NOT EXISTS krun_workspace_invitations_user ON krun_workspace_invitations(user_id, invitation_id);
CREATE INDEX IF NOT EXISTS krun_workspace_invitations_expiry ON krun_workspace_invitations(expires_at);

CREATE TABLE IF NOT EXISTS krun_resources (
 workspace_id text,
	resource_id text PRIMARY KEY,
 locator text NOT NULL DEFAULT '',
	kind        text NOT NULL,
	org_id      text NOT NULL,
	name        text NOT NULL,
	revision    integer NOT NULL DEFAULT 1,
	created_at  timestamptz NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX IF NOT EXISTS krun_resources_legacy_locator ON krun_resources(org_id, kind, locator) WHERE workspace_id IS NULL AND locator <> '';

CREATE UNIQUE INDEX IF NOT EXISTS krun_resources_workspace_locator ON krun_resources(workspace_id, kind, locator) WHERE workspace_id IS NOT NULL AND locator <> '';
CREATE INDEX IF NOT EXISTS krun_resources_workspace_cursor ON krun_resources(workspace_id, kind, resource_id COLLATE "C") WHERE workspace_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS krun_worker_address_claims (
 label text PRIMARY KEY,
 owner_kind text NOT NULL,
 owner_id text NOT NULL,
 expires_at timestamptz
);
CREATE INDEX IF NOT EXISTS krun_worker_address_claims_owner ON krun_worker_address_claims(owner_kind, owner_id);
CREATE INDEX IF NOT EXISTS krun_worker_address_claims_expiry ON krun_worker_address_claims(expires_at) WHERE expires_at IS NOT NULL;

CREATE INDEX IF NOT EXISTS krun_resources_org_kind_cursor ON krun_resources (org_id, kind, resource_id COLLATE "C");

CREATE TABLE IF NOT EXISTS krun_api_keys (
 workspace_id text NOT NULL DEFAULT '',
 created_by text NOT NULL DEFAULT '',
	key_id        text PRIMARY KEY,
	owner_user_id text NOT NULL,
	org_id        text NOT NULL DEFAULT '',
	scope_kind    text NOT NULL,
	name          text NOT NULL,
	prefix        text NOT NULL,
	policy        jsonb NOT NULL,
	expires_at    timestamptz,
	revoked       boolean NOT NULL DEFAULT false,
	revision      integer NOT NULL DEFAULT 1,
	created_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS krun_api_keys_workspace ON krun_api_keys(workspace_id, key_id) WHERE workspace_id <> '';
CREATE INDEX IF NOT EXISTS krun_api_keys_owner ON krun_api_keys (owner_user_id);
CREATE INDEX IF NOT EXISTS krun_api_keys_org ON krun_api_keys (org_id);

CREATE TABLE IF NOT EXISTS krun_api_key_hashes (
	key_id text PRIMARY KEY,
	hash   text NOT NULL
);
CREATE INDEX IF NOT EXISTS krun_api_key_hashes_hash ON krun_api_key_hashes (hash);

CREATE TABLE IF NOT EXISTS krun_invitations (
	source     text NOT NULL,
	subject    text NOT NULL,
	expires_at timestamptz NOT NULL,
	PRIMARY KEY (source, subject)
);
CREATE INDEX IF NOT EXISTS krun_invitations_expiry ON krun_invitations (expires_at);

CREATE TABLE IF NOT EXISTS krun_org_invitation_links (
	invitation_id text PRIMARY KEY,
	org_id text NOT NULL,
	creator_user_id text NOT NULL,
	role text NOT NULL CHECK (role IN ('member', 'viewer')),
	target_user_id text NOT NULL DEFAULT '',
	target_email text NOT NULL DEFAULT '',
	token_hash text NOT NULL UNIQUE,
	max_uses integer NOT NULL CHECK (max_uses BETWEEN 1 AND 100),
	use_count integer NOT NULL DEFAULT 0 CHECK (use_count >= 0 AND use_count <= max_uses),
	created_at timestamptz NOT NULL,
	expires_at timestamptz NOT NULL,
	revoked_at timestamptz,
	revision integer NOT NULL DEFAULT 1,
	CHECK (target_user_id = '' OR target_email = ''),
	CHECK (expires_at > created_at)
);
CREATE INDEX IF NOT EXISTS krun_org_invitation_links_org ON krun_org_invitation_links (org_id, created_at DESC, invitation_id DESC);
CREATE INDEX IF NOT EXISTS krun_org_invitation_links_expiry ON krun_org_invitation_links (expires_at);

CREATE TABLE IF NOT EXISTS krun_org_invitation_redemptions (
	invitation_id text NOT NULL,
	user_id text NOT NULL,
	joined_at timestamptz NOT NULL,
	PRIMARY KEY (invitation_id, user_id)
);

CREATE TABLE IF NOT EXISTS krun_sessions (
	session_hash text PRIMARY KEY,
	user_id      text NOT NULL,
	csrf         text NOT NULL,
	auth_version integer NOT NULL,
	cli          boolean NOT NULL DEFAULT false,
	created_at   timestamptz NOT NULL,
	seen_at      timestamptz NOT NULL,
	absolute_at  timestamptz NOT NULL,
 oauth_grant_id text NOT NULL DEFAULT '',
 oauth_scope text NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS krun_sessions_user ON krun_sessions (user_id);
CREATE INDEX IF NOT EXISTS krun_sessions_expiry ON krun_sessions (absolute_at);

CREATE TABLE IF NOT EXISTS krun_browsers (
	browser_hash text PRIMARY KEY,
	csrf         text NOT NULL,
	generation   integer NOT NULL DEFAULT 0,
	expires_at   timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS krun_browsers_expiry ON krun_browsers (expires_at);

CREATE TABLE IF NOT EXISTS krun_login_states (
	state_hash   text PRIMARY KEY,
	provider     text NOT NULL,
	browser_hash text NOT NULL,
	fingerprint  text NOT NULL,
	verifier     text NOT NULL,
	nonce        text NOT NULL,
	return_to    text NOT NULL,
	generation   integer NOT NULL,
	expires_at   timestamptz NOT NULL,
	consumed     boolean NOT NULL DEFAULT false
);
CREATE INDEX IF NOT EXISTS krun_login_states_expiry ON krun_login_states (expires_at);

CREATE TABLE IF NOT EXISTS krun_email_logins (
	challenge_hash text PRIMARY KEY,
	provider       text NOT NULL,
	browser_hash   text NOT NULL,
	fingerprint    text NOT NULL,
	email          text NOT NULL,
	code_hash      text NOT NULL,
	return_to      text NOT NULL,
	ip             text NOT NULL,
	generation     integer NOT NULL,
	attempts       integer NOT NULL DEFAULT 0,
	sent_at        timestamptz NOT NULL,
	expires_at     timestamptz NOT NULL,
	consumed       boolean NOT NULL DEFAULT false
);
CREATE INDEX IF NOT EXISTS krun_email_logins_ip ON krun_email_logins (ip, sent_at DESC);
CREATE INDEX IF NOT EXISTS krun_email_logins_expiry ON krun_email_logins (expires_at);

CREATE TABLE IF NOT EXISTS krun_email_send_locks (
	scope      text NOT NULL,
	key_hash   text NOT NULL,
	touched_at timestamptz NOT NULL,
	PRIMARY KEY (scope, key_hash)
);
CREATE INDEX IF NOT EXISTS krun_email_send_locks_age ON krun_email_send_locks (touched_at);

CREATE TABLE IF NOT EXISTS krun_rate_limits (
	scope        text NOT NULL,
	key_hash     text NOT NULL,
	window_start timestamptz NOT NULL,
	count        integer NOT NULL CHECK (count > 0),
	PRIMARY KEY (scope, key_hash, window_start)
);
CREATE INDEX IF NOT EXISTS krun_rate_limits_window ON krun_rate_limits (window_start);


CREATE SEQUENCE IF NOT EXISTS krun_repository_token_revision_seq;

CREATE TABLE IF NOT EXISTS krun_repository_connections (
	user_id            text NOT NULL,
	provider_id        text NOT NULL,
	access_token_ciphertext bytea,
	token_type         text NOT NULL DEFAULT '',
	refresh_token_ciphertext bytea,
	token_key_version  text NOT NULL,
	expires_at         timestamptz,
	token_revision     bigint NOT NULL DEFAULT nextval('krun_repository_token_revision_seq'),
	refresh_state      text NOT NULL DEFAULT 'ready' CONSTRAINT krun_repository_connections_refresh_state CHECK (refresh_state IN ('ready','refreshing')),
	refresh_claimed_at timestamptz,
	reconnect_required boolean NOT NULL DEFAULT false,
	connected_at       timestamptz NOT NULL DEFAULT now(),
	PRIMARY KEY (user_id, provider_id)
);

CREATE TABLE IF NOT EXISTS krun_repository_connect_states (
	state        text PRIMARY KEY,
	user_id      text NOT NULL,
	provider_id  text NOT NULL,
	org_id       text NOT NULL DEFAULT '',
	browser_hash text NOT NULL,
	expires_at   timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS krun_repository_connect_states_expiry ON krun_repository_connect_states (expires_at);

CREATE TABLE IF NOT EXISTS krun_workers (
	worker_id          text PRIMARY KEY,
	org_id              text NOT NULL,
	network_profile     text NOT NULL DEFAULT 'default',
	repository          jsonb,
	repository_revision integer NOT NULL DEFAULT 0,
	domains_revision    integer NOT NULL DEFAULT 0,
	preview_revision    integer NOT NULL DEFAULT 0,
	workers_dev_disabled boolean NOT NULL DEFAULT false,
	preview_urls_disabled boolean NOT NULL DEFAULT false,
	active_build_count  integer NOT NULL DEFAULT 0 CHECK (active_build_count >= 0),
	updated_at          timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS krun_workers_org ON krun_workers (org_id);

CREATE TABLE IF NOT EXISTS krun_worker_placements (
	worker_id      text NOT NULL,
	pool_id         text NOT NULL,
	org_id          text NOT NULL,
	network_profile text NOT NULL,
	role            text NOT NULL CHECK (role IN ('primary','candidate')),
	state           text NOT NULL CHECK (state IN ('preparing','ready','active','draining','failed')),
	revision        integer NOT NULL DEFAULT 1 CHECK (revision > 0),
	created_at      timestamptz NOT NULL DEFAULT now(),
	updated_at      timestamptz NOT NULL DEFAULT now(),
	PRIMARY KEY (worker_id, pool_id)
);
CREATE UNIQUE INDEX IF NOT EXISTS krun_worker_placements_primary
	ON krun_worker_placements (worker_id)
	WHERE role='primary' AND state IN ('preparing','ready','active');
CREATE INDEX IF NOT EXISTS krun_worker_placements_pool
	ON krun_worker_placements (pool_id, state);

CREATE TABLE IF NOT EXISTS krun_worker_domains (
	worker_id text NOT NULL,
	domain_id  text NOT NULL,
	ordinal    integer NOT NULL DEFAULT 0,
	PRIMARY KEY (worker_id, domain_id)
);

CREATE TABLE IF NOT EXISTS krun_worker_hyperdrive_configs (
 config_id text PRIMARY KEY,
 org_id text NOT NULL,
 name text NOT NULL,
 host text NOT NULL,
 port integer NOT NULL CHECK (port BETWEEN 1 AND 65535),
 database_name text NOT NULL,
 user_name text NOT NULL,
 secret_id text NOT NULL,
 key_version text NOT NULL,
 value_digest text NOT NULL,
 ciphertext bytea NOT NULL,
 nonce bytea NOT NULL,
 revision integer NOT NULL DEFAULT 1 CHECK (revision > 0),
 created_at timestamptz NOT NULL,
 UNIQUE(org_id, name)
);

CREATE TABLE IF NOT EXISTS krun_worker_environments (
 gradual_asset_retention_seconds integer CHECK (gradual_asset_retention_seconds BETWEEN 0 AND 7776000),
 service_bindings jsonb NOT NULL DEFAULT '{}'::jsonb,
 candidate_version_id text NOT NULL DEFAULT '',
 candidate_weight integer NOT NULL DEFAULT 0 CHECK (candidate_weight BETWEEN 0 AND 100000),
 hyperdrive_bindings jsonb NOT NULL DEFAULT '{}'::jsonb,
 version_metadata text NOT NULL DEFAULT '',
 assets_binding text NOT NULL DEFAULT '',
	worker_id           text NOT NULL,
	env_name             text NOT NULL,
	enabled              boolean NOT NULL DEFAULT true,
	config_revision      integer NOT NULL DEFAULT 1,
	variables            jsonb NOT NULL DEFAULT '{}'::jsonb,
	deployment_revision     integer NOT NULL DEFAULT 0,
	version_id           text NOT NULL DEFAULT '',
	confirmed_version_id text NOT NULL DEFAULT '',
	updated_at           timestamptz NOT NULL DEFAULT now(),
	PRIMARY KEY (worker_id, env_name)
);

-- CF asset sessions expire after one hour. Each file is an individual row;
-- staging objects use the existing 24-hour source-upload GC inventory.
CREATE TABLE IF NOT EXISTS krun_worker_asset_sessions (
 session_id text PRIMARY KEY,
 org_id text NOT NULL,
 worker_id text NOT NULL,
 upload_hash text NOT NULL UNIQUE,
 completion_hash text NOT NULL UNIQUE,
 created_at timestamptz NOT NULL,
 expires_at timestamptz NOT NULL CHECK (expires_at > created_at)
);
CREATE INDEX IF NOT EXISTS krun_worker_asset_sessions_expiry ON krun_worker_asset_sessions(expires_at);
CREATE TABLE IF NOT EXISTS krun_worker_asset_session_files (
 session_id text NOT NULL,
 path text NOT NULL,
 hash text NOT NULL,
 size_bytes integer NOT NULL CHECK (size_bytes >= 0 AND size_bytes <= 5242880),
 object_key text NOT NULL,
 content_type text NOT NULL DEFAULT 'application/octet-stream',
 uploaded boolean NOT NULL DEFAULT false,
 PRIMARY KEY(session_id,path)
);
CREATE INDEX IF NOT EXISTS krun_worker_asset_session_files_hash ON krun_worker_asset_session_files(session_id,hash);

CREATE TABLE IF NOT EXISTS krun_worker_secret_versions (
	secret_version_id text PRIMARY KEY,
	org_id            text NOT NULL,
	worker_id        text NOT NULL,
	env_name          text NOT NULL,
	name              text NOT NULL,
	ciphertext        bytea NOT NULL,
	nonce             bytea NOT NULL,
	key_version       text NOT NULL,
	value_digest      text NOT NULL,
	created_by        text NOT NULL,
	created_at        timestamptz NOT NULL DEFAULT now(),
	CHECK (octet_length(ciphertext) > 16),
	CHECK (octet_length(nonce) = 12)
);
CREATE INDEX IF NOT EXISTS krun_worker_secret_versions_scope
	ON krun_worker_secret_versions (worker_id, env_name, name, created_at DESC);

CREATE TABLE IF NOT EXISTS krun_worker_environment_secrets (
	worker_id       text NOT NULL,
	env_name         text NOT NULL,
	name             text NOT NULL,
	secret_version_id text NOT NULL,
	PRIMARY KEY (worker_id, env_name, name)
);

CREATE TABLE IF NOT EXISTS krun_worker_builds (
	build_id      text PRIMARY KEY,
	org_id        text NOT NULL,
	worker_id    text NOT NULL,
	env_name      text NOT NULL,
	state         text NOT NULL,
	entrypoint    text NOT NULL DEFAULT '',
	source_digest text NOT NULL DEFAULT '',
	profile       text NOT NULL DEFAULT '',
	compatibility_date  text NOT NULL DEFAULT '',
	compatibility_flags jsonb NOT NULL DEFAULT '[]'::jsonb,
	job           text NOT NULL DEFAULT '',
	artifact_id   text NOT NULL DEFAULT '',
	error         text NOT NULL DEFAULT '',
	repository    jsonb,
	assets        jsonb,
	started_at timestamptz,
	reconcile_after timestamptz NOT NULL DEFAULT '-infinity',
	created_at    timestamptz NOT NULL DEFAULT now(),
	finished_at   timestamptz,
	claimed_by    text NOT NULL DEFAULT '',
	claimed_at    timestamptz
);
CREATE INDEX IF NOT EXISTS krun_worker_builds_worker ON krun_worker_builds (worker_id, created_at DESC);

CREATE TABLE IF NOT EXISTS krun_worker_build_private (
	build_id           text PRIMARY KEY,
	actor_user_id      text NOT NULL,
	actor_key_id       text NOT NULL DEFAULT '',
	actor_auth_version integer NOT NULL,
	source_key         text NOT NULL DEFAULT '',
	config_path        text NOT NULL DEFAULT '',
	files              jsonb,
	log_key            text NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS krun_worker_source_uploads (
	object_key      text PRIMARY KEY,
	org_id          text NOT NULL,
	state           text NOT NULL,
	build_id        text NOT NULL DEFAULT '',
	use_revision    bigint NOT NULL DEFAULT 0,
	created_at      timestamptz NOT NULL DEFAULT now(),
	gc_claimed_by   text NOT NULL DEFAULT '',
	gc_claimed_at   timestamptz
);
CREATE INDEX IF NOT EXISTS krun_worker_source_uploads_created ON krun_worker_source_uploads (created_at);

CREATE TABLE IF NOT EXISTS krun_worker_artifacts (
	artifact_id      text PRIMARY KEY,
	org_id           text NOT NULL,
	state            text NOT NULL,
	profile          text NOT NULL DEFAULT '',
	archive_digest   text NOT NULL DEFAULT '',
	manifest_digest  text NOT NULL DEFAULT '',
	module_digest    text NOT NULL DEFAULT '',
	compatibility_date  text NOT NULL DEFAULT '',
	compatibility_flags jsonb NOT NULL DEFAULT '[]'::jsonb,
	size_bytes       bigint NOT NULL DEFAULT 0,
	object_key       text NOT NULL DEFAULT '',
	storage_location text NOT NULL DEFAULT '',
	bucket           text NOT NULL DEFAULT '',
	created_at       timestamptz NOT NULL DEFAULT now(),
	use_revision     bigint NOT NULL DEFAULT 0,
	gc_claimed_by    text NOT NULL DEFAULT '',
	gc_claimed_at    timestamptz
);
CREATE INDEX IF NOT EXISTS krun_worker_artifacts_created ON krun_worker_artifacts (created_at);

CREATE TABLE IF NOT EXISTS krun_worker_configurations (
 configuration_id text PRIMARY KEY,
 org_id text NOT NULL,
 worker_id text NOT NULL,
 env_name text NOT NULL,
 name text NOT NULL CHECK (octet_length(name) BETWEEN 1 AND 100),
 message text NOT NULL DEFAULT '' CHECK (octet_length(message) <= 1000),
 variables jsonb NOT NULL DEFAULT '{}'::jsonb,
 hyperdrive_bindings jsonb NOT NULL DEFAULT '{}'::jsonb,
 version_metadata text NOT NULL DEFAULT '',
 assets_binding text NOT NULL DEFAULT '',
 created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS krun_worker_configurations_scope ON krun_worker_configurations(worker_id,env_name,created_at DESC);
CREATE INDEX IF NOT EXISTS krun_worker_configurations_age ON krun_worker_configurations(created_at);

CREATE TABLE IF NOT EXISTS krun_worker_configuration_secrets (
 configuration_id text NOT NULL,
 name text NOT NULL,
 secret_version_id text NOT NULL,
 PRIMARY KEY(configuration_id,name)
);
CREATE INDEX IF NOT EXISTS krun_worker_configuration_secrets_version ON krun_worker_configuration_secrets(secret_version_id);

CREATE TABLE IF NOT EXISTS krun_worker_configuration_r2 (
 configuration_id text NOT NULL,
 name text NOT NULL,
 bucket_id text NOT NULL,
 PRIMARY KEY(configuration_id,name)
);

CREATE TABLE IF NOT EXISTS krun_worker_versions (
 version_url boolean NOT NULL DEFAULT false,
 service_bindings jsonb NOT NULL DEFAULT '{}'::jsonb,
 configuration_id text NOT NULL DEFAULT '',
 created_by text NOT NULL DEFAULT '',
 created_by_name text NOT NULL DEFAULT '',
 hyperdrive_bindings jsonb NOT NULL DEFAULT '{}'::jsonb,
 version_metadata text NOT NULL DEFAULT '',
 assets_binding text NOT NULL DEFAULT '',
 tag text NOT NULL DEFAULT '',
 message text NOT NULL DEFAULT '',
	version_id      text PRIMARY KEY,
	org_id          text NOT NULL,
	worker_id      text NOT NULL,
	env_name        text NOT NULL,
	artifact_id     text NOT NULL,
	profile         text NOT NULL DEFAULT '',
	archive_digest  text NOT NULL DEFAULT '',
	module_digest   text NOT NULL DEFAULT '',
	compatibility_date  text NOT NULL DEFAULT '',
	compatibility_flags jsonb NOT NULL DEFAULT '[]'::jsonb,
	config_revision integer NOT NULL DEFAULT 0,
	variables       jsonb NOT NULL DEFAULT '{}'::jsonb,
	secret_digest   text NOT NULL DEFAULT '',
	created_at      timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX IF NOT EXISTS krun_worker_versions_url_prefix ON krun_worker_versions(worker_id, left(version_id, 8)) WHERE version_url;
CREATE INDEX IF NOT EXISTS krun_worker_versions_configuration ON krun_worker_versions(configuration_id) WHERE configuration_id<>'';
CREATE INDEX IF NOT EXISTS krun_worker_versions_worker ON krun_worker_versions (worker_id, env_name, created_at DESC);

CREATE TABLE IF NOT EXISTS krun_worker_version_secrets (
	version_id        text NOT NULL,
	name              text NOT NULL,
	secret_version_id text NOT NULL,
	PRIMARY KEY (version_id, name)
);

CREATE TABLE IF NOT EXISTS krun_worker_deployments (
 message text NOT NULL DEFAULT '',
 candidate_version_id text NOT NULL DEFAULT '',
 candidate_weight integer NOT NULL DEFAULT 0 CHECK (candidate_weight BETWEEN 0 AND 100000),
 deployment_id text PRIMARY KEY,
 org_id text NOT NULL,
 worker_id text NOT NULL,
 env_name text NOT NULL,
 version_id text NOT NULL,
 operation_id text NOT NULL UNIQUE,
 created_at timestamptz NOT NULL,
 expires_at timestamptz NOT NULL,
 committed_at timestamptz,
 CHECK (expires_at > created_at)
);
CREATE INDEX IF NOT EXISTS krun_worker_deployments_worker ON krun_worker_deployments(worker_id,env_name,created_at DESC);
CREATE INDEX IF NOT EXISTS krun_worker_deployments_expiry ON krun_worker_deployments(expires_at);

CREATE TABLE IF NOT EXISTS krun_worker_operations (
 candidate_version_id text NOT NULL DEFAULT '',
 candidate_weight integer NOT NULL DEFAULT 0 CHECK (candidate_weight BETWEEN 0 AND 100000),
	operation_id       text PRIMARY KEY,
	kind               text NOT NULL,
	org_id             text NOT NULL,
	worker_id         text NOT NULL,
	env_name           text NOT NULL,
	state              text NOT NULL,
	build_id           text NOT NULL DEFAULT '',
	version_id         text NOT NULL DEFAULT '',
	expected_revision  integer NOT NULL DEFAULT 0,
	config_revision    integer NOT NULL DEFAULT 0,
	edge_revision      bigint NOT NULL DEFAULT 0,
 resource_generation bigint NOT NULL DEFAULT 0,
 resource_epoch text NOT NULL DEFAULT '',
 resource_pool text NOT NULL DEFAULT '',
	edge_pool          text NOT NULL DEFAULT '',
	deployment_revision   integer NOT NULL DEFAULT 0,
	error              text NOT NULL DEFAULT '',
	steps              jsonb NOT NULL DEFAULT '[]'::jsonb,
	actor_user_id      text NOT NULL DEFAULT '',
	actor_key_id       text NOT NULL DEFAULT '',
	actor_auth_version integer NOT NULL DEFAULT 0,
	started_at timestamptz,
	reconcile_after timestamptz NOT NULL DEFAULT '-infinity',
	created_at         timestamptz NOT NULL DEFAULT now(),
	finished_at        timestamptz,
	claimed_by         text NOT NULL DEFAULT '',
	claimed_at         timestamptz,
	claim_generation   bigint NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS krun_worker_operations_worker ON krun_worker_operations (worker_id, env_name, created_at DESC);

CREATE TABLE IF NOT EXISTS krun_worker_history (
	worker_id   text NOT NULL,
	env_name     text NOT NULL,
	revision     integer NOT NULL,
	version_id   text NOT NULL,
	operation_id text NOT NULL,
	kind         text NOT NULL,
	created_at   timestamptz NOT NULL DEFAULT now(),
	PRIMARY KEY (worker_id, env_name, revision)
);
CREATE INDEX IF NOT EXISTS krun_worker_history_recent ON krun_worker_history (worker_id, env_name, created_at DESC);

CREATE TABLE IF NOT EXISTS krun_worker_idempotency (
	idem_key   text PRIMARY KEY,
	digest     text NOT NULL,
	target_id  text NOT NULL,
	created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS krun_worker_idempotency_age ON krun_worker_idempotency (created_at);

CREATE TABLE IF NOT EXISTS worker_config_revisions (
	config_revision bigint PRIMARY KEY,
	digest          text NOT NULL,
	created_at      timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS krun_worker_retained_assets (
 pending_seconds integer NOT NULL DEFAULT 0,
 worker_id text NOT NULL,
 env_name text NOT NULL,
 version_id text NOT NULL,
 expires_at timestamptz NOT NULL,
 PRIMARY KEY(worker_id,env_name,version_id)
);
CREATE INDEX IF NOT EXISTS krun_worker_retained_assets_expiry ON krun_worker_retained_assets(expires_at);

CREATE TABLE IF NOT EXISTS krun_worker_hostnames (
	host text PRIMARY KEY,
	org_id text NOT NULL,
	suffix_id text NOT NULL,
	domain_type text NOT NULL CHECK (domain_type IN ('worker_custom', 'application')),
	revision integer NOT NULL DEFAULT 1 CHECK (revision > 0),
	retired boolean NOT NULL DEFAULT false,
	gateway_managed boolean NOT NULL DEFAULT false
);
CREATE INDEX IF NOT EXISTS krun_worker_hostnames_org ON krun_worker_hostnames(org_id, host) WHERE NOT retired;

CREATE TABLE IF NOT EXISTS krun_worker_hostname_routes (
	host text NOT NULL,
	match_type text NOT NULL CHECK (match_type IN ('exact', 'prefix')),
	path text NOT NULL,
	worker_id text NOT NULL,
	origin text NOT NULL DEFAULT '',
	cf_pattern text NOT NULL DEFAULT '',
	custom_domain boolean NOT NULL DEFAULT false,
	previews_enabled boolean NOT NULL DEFAULT false CHECK (NOT previews_enabled OR custom_domain),
	enabled boolean NOT NULL,
	PRIMARY KEY (host, match_type, path),
	CHECK ((worker_id = '') <> (origin = ''))
);
CREATE INDEX IF NOT EXISTS krun_worker_hostname_routes_worker ON krun_worker_hostname_routes(worker_id, host);

CREATE TABLE IF NOT EXISTS worker_config_routes (
 route_key text NOT NULL DEFAULT '',
 match_type text NOT NULL DEFAULT '' CHECK (match_type IN ('', 'exact', 'prefix')),
 script_name text NOT NULL DEFAULT '',
 env_name text NOT NULL DEFAULT '',
 public boolean NOT NULL DEFAULT false,
 retained_versions jsonb NOT NULL DEFAULT '[]'::jsonb,
 candidate_version_id text NOT NULL DEFAULT '',
 candidate_weight integer NOT NULL DEFAULT 0 CHECK (candidate_weight BETWEEN 0 AND 100000),
 expires_at timestamptz,
 worker_id text NOT NULL,
 shard text NOT NULL CHECK(shard ~ '^[0-9a-f]{2}$'),
	host       text NOT NULL,
	pool       text NOT NULL,
	path       text NOT NULL DEFAULT '',
	enabled    boolean NOT NULL,
	version_id text NOT NULL DEFAULT '',
	PRIMARY KEY (host, route_key)
);

CREATE TABLE IF NOT EXISTS worker_config_versions (
	version_id text NOT NULL,
	pool       text NOT NULL,
	payload    jsonb NOT NULL CHECK (jsonb_typeof(payload) = 'object'),
	PRIMARY KEY (version_id, pool)
);

CREATE TABLE IF NOT EXISTS worker_config_ops (
	config_revision bigint NOT NULL,
	ordinal         integer NOT NULL CHECK (ordinal >= 0),
	pool            text NOT NULL,
	op_type         text NOT NULL CHECK (op_type IN ('version_put','route_upsert','route_delete')),
	host            text NOT NULL DEFAULT '',
	route_key       text NOT NULL DEFAULT '',
	version_id      text NOT NULL DEFAULT '',
	payload         jsonb CHECK (payload IS NULL OR jsonb_typeof(payload) = 'object'),
	PRIMARY KEY (config_revision, ordinal),
	CHECK (
		(op_type='version_put' AND host='' AND version_id<>'' AND payload IS NOT NULL AND payload->>'id'=version_id)
		OR (op_type='route_upsert' AND host<>'' AND payload IS NOT NULL AND payload->>'host'=host AND COALESCE(payload->>'version','')=version_id)
		OR (op_type='route_delete' AND host<>'' AND version_id='' AND payload IS NULL)
	)
);

CREATE INDEX IF NOT EXISTS worker_config_routes_worker ON worker_config_routes(worker_id);
CREATE INDEX IF NOT EXISTS worker_config_routes_candidate ON worker_config_routes(candidate_version_id,pool) WHERE candidate_version_id<>'';
CREATE INDEX IF NOT EXISTS worker_config_routes_version ON worker_config_routes(version_id,pool);
CREATE INDEX IF NOT EXISTS worker_config_routes_shard ON worker_config_routes(pool,shard,host);
CREATE INDEX IF NOT EXISTS worker_config_ops_pool ON worker_config_ops(pool,config_revision,ordinal);
CREATE INDEX IF NOT EXISTS krun_worker_versions_artifact ON krun_worker_versions(artifact_id,worker_id);
CREATE INDEX IF NOT EXISTS krun_resources_page ON krun_resources(org_id,kind,resource_id);
CREATE INDEX IF NOT EXISTS krun_worker_idempotency_prefix ON krun_worker_idempotency(idem_key text_pattern_ops);
CREATE INDEX IF NOT EXISTS krun_worker_builds_schedulable ON krun_worker_builds(reconcile_after,created_at) WHERE state NOT IN ('succeeded','failed');
CREATE INDEX IF NOT EXISTS krun_worker_operations_schedulable ON krun_worker_operations(reconcile_after,created_at) WHERE state NOT IN ('succeeded','failed','available','superseded');
CREATE TABLE IF NOT EXISTS worker_asset_objects(
 object_key text PRIMARY KEY,
 artifact_id text NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS worker_asset_objects_artifact ON worker_asset_objects(artifact_id,object_key);
CREATE SEQUENCE IF NOT EXISTS worker_dirty_seq;
CREATE TABLE IF NOT EXISTS worker_retention_scopes(worker_id text PRIMARY KEY,generation bigint NOT NULL DEFAULT nextval('worker_dirty_seq'));
CREATE OR REPLACE FUNCTION krun_mark_worker_retention() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 INSERT INTO worker_retention_scopes(worker_id) VALUES(NEW.worker_id) ON CONFLICT(worker_id) DO UPDATE SET generation=nextval('worker_dirty_seq');
 RETURN NULL;
END $$;
CREATE OR REPLACE TRIGGER worker_build_retention AFTER INSERT OR UPDATE OF state ON krun_worker_builds FOR EACH ROW EXECUTE FUNCTION krun_mark_worker_retention();
CREATE OR REPLACE TRIGGER worker_history_retention AFTER INSERT ON krun_worker_history FOR EACH ROW EXECUTE FUNCTION krun_mark_worker_retention();
CREATE INDEX IF NOT EXISTS worker_retention_scopes_generation ON worker_retention_scopes(generation,worker_id);
CREATE INDEX IF NOT EXISTS krun_worker_versions_age ON krun_worker_versions(created_at);
CREATE INDEX IF NOT EXISTS krun_worker_operations_age ON krun_worker_operations(created_at);
CREATE INDEX IF NOT EXISTS krun_worker_builds_age ON krun_worker_builds(created_at);
CREATE INDEX IF NOT EXISTS krun_worker_environments_version ON krun_worker_environments(version_id);
CREATE INDEX IF NOT EXISTS krun_worker_environments_confirmed ON krun_worker_environments(confirmed_version_id);
CREATE INDEX IF NOT EXISTS krun_worker_history_version ON krun_worker_history(version_id);
CREATE INDEX IF NOT EXISTS krun_worker_operations_version ON krun_worker_operations(version_id);
CREATE INDEX IF NOT EXISTS krun_worker_builds_artifact ON krun_worker_builds(artifact_id);
CREATE INDEX IF NOT EXISTS krun_worker_environment_secrets_version ON krun_worker_environment_secrets(secret_version_id);
CREATE INDEX IF NOT EXISTS krun_worker_version_secrets_version ON krun_worker_version_secrets(secret_version_id);
CREATE TABLE IF NOT EXISTS worker_config_dirty (
 worker_id text PRIMARY KEY,
 generation bigint NOT NULL DEFAULT nextval('worker_dirty_seq')
);
CREATE INDEX IF NOT EXISTS worker_config_dirty_generation ON worker_config_dirty(generation,worker_id);
CREATE TABLE IF NOT EXISTS worker_config_checkpoints (
 pool text NOT NULL,
 shard text NOT NULL,
 revision bigint NOT NULL,
 published_revision bigint NOT NULL DEFAULT 0,
 PRIMARY KEY(pool,shard)
);
CREATE OR REPLACE FUNCTION krun_mark_worker_config_dirty() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF TG_OP<>'INSERT' THEN
  INSERT INTO worker_config_dirty(worker_id) VALUES(OLD.worker_id) ON CONFLICT(worker_id) DO UPDATE SET generation=nextval('worker_dirty_seq');
 END IF;
 IF TG_OP<>'DELETE' THEN
  INSERT INTO worker_config_dirty(worker_id) VALUES(NEW.worker_id) ON CONFLICT(worker_id) DO UPDATE SET generation=nextval('worker_dirty_seq');
 END IF;
 RETURN NULL;
END $$;
CREATE OR REPLACE TRIGGER version_url_update_dirty AFTER UPDATE OF version_url ON krun_worker_versions
 FOR EACH ROW WHEN (OLD.version_url IS DISTINCT FROM NEW.version_url) EXECUTE FUNCTION krun_mark_worker_config_dirty();
CREATE OR REPLACE TRIGGER version_url_delete_dirty AFTER DELETE ON krun_worker_versions
 FOR EACH ROW WHEN (OLD.version_url) EXECUTE FUNCTION krun_mark_worker_config_dirty();
CREATE OR REPLACE TRIGGER workers_config_dirty AFTER INSERT OR UPDATE OR DELETE ON krun_workers FOR EACH ROW EXECUTE FUNCTION krun_mark_worker_config_dirty();
CREATE OR REPLACE TRIGGER worker_env_config_dirty AFTER INSERT OR DELETE OR UPDATE OF enabled,version_id,candidate_version_id,candidate_weight ON krun_worker_environments FOR EACH ROW EXECUTE FUNCTION krun_mark_worker_config_dirty();
CREATE OR REPLACE TRIGGER worker_domains_config_dirty AFTER INSERT OR UPDATE OR DELETE ON krun_worker_domains FOR EACH ROW EXECUTE FUNCTION krun_mark_worker_config_dirty();
CREATE OR REPLACE TRIGGER worker_placements_config_dirty AFTER INSERT OR UPDATE OR DELETE ON krun_worker_placements FOR EACH ROW EXECUTE FUNCTION krun_mark_worker_config_dirty();
CREATE OR REPLACE FUNCTION krun_mark_resource_config_dirty() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF TG_OP<>'INSERT' AND OLD.kind='worker' THEN INSERT INTO worker_retention_scopes(worker_id) VALUES(OLD.resource_id) ON CONFLICT(worker_id) DO UPDATE SET generation=nextval('worker_dirty_seq');INSERT INTO worker_config_dirty(worker_id) VALUES(OLD.resource_id) ON CONFLICT(worker_id) DO UPDATE SET generation=nextval('worker_dirty_seq');END IF;
 IF TG_OP<>'DELETE' AND NEW.kind='worker' THEN INSERT INTO worker_config_dirty(worker_id) VALUES(NEW.resource_id) ON CONFLICT(worker_id) DO UPDATE SET generation=nextval('worker_dirty_seq');END IF;
 RETURN NULL;
END $$;
CREATE OR REPLACE TRIGGER resource_config_dirty AFTER INSERT OR UPDATE OR DELETE ON krun_resources FOR EACH ROW EXECUTE FUNCTION krun_mark_resource_config_dirty();
CREATE TABLE IF NOT EXISTS worker_runtime_acks (
	pod_uid    text NOT NULL,
	config_epoch text NOT NULL,
	pool       text NOT NULL,
	revision   bigint NOT NULL,
	updated_at timestamptz NOT NULL,
	PRIMARY KEY (pod_uid,config_epoch)
);

CREATE OR REPLACE TRIGGER deployment_config_dirty AFTER INSERT OR UPDATE OR DELETE ON krun_worker_deployments FOR EACH ROW EXECUTE FUNCTION krun_mark_worker_config_dirty();

CREATE TABLE IF NOT EXISTS krun_oauth_authorizations (
 auth_hash text PRIMARY KEY,
 client_id text NOT NULL,
 redirect_uri text NOT NULL DEFAULT '',
 challenge text NOT NULL DEFAULT '',
 state text NOT NULL DEFAULT '',
 scope text NOT NULL,
 user_code text UNIQUE,
 decision text NOT NULL DEFAULT 'pending' CHECK(decision IN('pending','approved','denied')),
 user_id text NOT NULL DEFAULT '',
 auth_version integer NOT NULL DEFAULT 0,
 code_hash text UNIQUE,
 created_at timestamptz NOT NULL,
 expires_at timestamptz NOT NULL,
 consumed boolean NOT NULL DEFAULT false,
 CHECK(expires_at > created_at)
);
CREATE INDEX IF NOT EXISTS krun_oauth_authorizations_expiry ON krun_oauth_authorizations(expires_at);
CREATE TABLE IF NOT EXISTS krun_oauth_grants (
 grant_id text PRIMARY KEY,
 user_id text NOT NULL,
 client_id text NOT NULL,
 scope text NOT NULL,
 auth_version integer NOT NULL,
 created_at timestamptz NOT NULL,
 expires_at timestamptz NOT NULL,
 revoked boolean NOT NULL DEFAULT false,
 CHECK(expires_at > created_at)
);
CREATE INDEX IF NOT EXISTS krun_oauth_grants_user ON krun_oauth_grants(user_id);
CREATE INDEX IF NOT EXISTS krun_oauth_grants_expiry ON krun_oauth_grants(expires_at);
CREATE TABLE IF NOT EXISTS krun_oauth_refresh_tokens (
 token_hash text PRIMARY KEY,
 grant_id text NOT NULL,
 created_at timestamptz NOT NULL,
 expires_at timestamptz NOT NULL,
 consumed boolean NOT NULL DEFAULT false,
 CHECK(expires_at > created_at)
);
CREATE INDEX IF NOT EXISTS krun_oauth_refresh_tokens_grant ON krun_oauth_refresh_tokens(grant_id);
CREATE INDEX IF NOT EXISTS krun_oauth_refresh_tokens_expiry ON krun_oauth_refresh_tokens(expires_at);

-- Logical buckets are durable resources, not per-request journals. Objects are
-- stored remotely; dropping a Worker or binding never deletes this resource.
CREATE TABLE IF NOT EXISTS krun_worker_buckets (
 bucket_id text PRIMARY KEY,
 org_id text NOT NULL,
 name text NOT NULL,
 store_id text NOT NULL,
 enabled boolean NOT NULL DEFAULT true,
 revision bigint NOT NULL DEFAULT 1 CHECK (revision > 0),
 created_at timestamptz NOT NULL,
 UNIQUE (org_id, name)
);
CREATE INDEX IF NOT EXISTS krun_worker_buckets_org ON krun_worker_buckets(org_id, bucket_id);
CREATE TABLE IF NOT EXISTS krun_worker_environment_r2 (
 worker_id text NOT NULL,
 env_name text NOT NULL,
 name text NOT NULL,
 bucket_id text NOT NULL,
 PRIMARY KEY (worker_id, env_name, name)
);
CREATE INDEX IF NOT EXISTS krun_worker_environment_r2_bucket ON krun_worker_environment_r2(bucket_id);
CREATE TABLE IF NOT EXISTS krun_worker_version_r2 (
 version_id text NOT NULL,
 name text NOT NULL,
 bucket_id text NOT NULL,
 PRIMARY KEY (version_id, name)
);
CREATE INDEX IF NOT EXISTS krun_worker_version_r2_bucket ON krun_worker_version_r2(bucket_id);

CREATE OR REPLACE TRIGGER retained_assets_config_dirty AFTER INSERT OR UPDATE OR DELETE ON krun_worker_retained_assets FOR EACH ROW EXECUTE FUNCTION krun_mark_worker_config_dirty();
CREATE TABLE IF NOT EXISTS krun_worker_cleanup (
 worker_id text PRIMARY KEY,
 org_id text NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now(),
 next_attempt_at timestamptz NOT NULL DEFAULT now() + interval '90 seconds',
 completed_at timestamptz,
 attempts integer NOT NULL DEFAULT 0,
 last_error text NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS krun_worker_cleanup_pending ON krun_worker_cleanup(next_attempt_at);

-- Resource protocol v2 is additive. Protocol v1 tables remain during upgrades.
CREATE TABLE IF NOT EXISTS worker_runtime_generations (
 kind text NOT NULL,
 resource_id text NOT NULL,
 incarnation text NOT NULL DEFAULT replace(gen_random_uuid()::text,'-',''),
 generation bigint NOT NULL DEFAULT 2 CHECK(generation>0),
 changed_at timestamptz NOT NULL DEFAULT now(),
 deleted_at timestamptz,
 PRIMARY KEY(kind,resource_id)
);
CREATE INDEX IF NOT EXISTS worker_runtime_generations_deleted ON worker_runtime_generations(deleted_at) WHERE deleted_at IS NOT NULL;
CREATE TABLE IF NOT EXISTS worker_runtime_notifications (
 kind text NOT NULL,
 resource_id text NOT NULL,
 generation bigint NOT NULL,
 claimed_by text NOT NULL DEFAULT '',
 claimed_at timestamptz,
 PRIMARY KEY(kind,resource_id)
);
CREATE TABLE IF NOT EXISTS worker_runtime_route_dirty (
 worker_id text PRIMARY KEY,
 generation bigint NOT NULL DEFAULT 1
);
CREATE TABLE IF NOT EXISTS worker_runtime_bindings (
 host text NOT NULL,
 route_key text NOT NULL DEFAULT '',
 pool text NOT NULL,
 worker_id text NOT NULL,
 env_name text NOT NULL,
 match_type text NOT NULL DEFAULT '',
 path text NOT NULL DEFAULT '',
 enabled boolean NOT NULL,
 public boolean NOT NULL,
 script_name text NOT NULL DEFAULT '',
 fixed_version_id text NOT NULL DEFAULT '',
 expires_at timestamptz,
 PRIMARY KEY(host,route_key)
);
CREATE INDEX IF NOT EXISTS worker_runtime_bindings_worker ON worker_runtime_bindings(worker_id,host);
CREATE INDEX IF NOT EXISTS worker_runtime_bindings_pool ON worker_runtime_bindings(pool,host);
CREATE TABLE IF NOT EXISTS worker_runtime_resource_acks (
	 session_id text NOT NULL DEFAULT '',
 pod_uid text NOT NULL,
 pool text NOT NULL,
 config_epoch text NOT NULL,
 kind text NOT NULL,
 resource_id text NOT NULL,
 incarnation text NOT NULL,
 generation bigint NOT NULL,
 updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(pod_uid,kind,resource_id)
);
CREATE INDEX IF NOT EXISTS worker_runtime_resource_acks_expiry ON worker_runtime_resource_acks(updated_at);

CREATE OR REPLACE FUNCTION krun_runtime_touch(k text, id text, removed boolean DEFAULT false, recreated boolean DEFAULT false) RETURNS void LANGUAGE plpgsql AS $$
DECLARE g bigint;
BEGIN
 IF id='' THEN RETURN; END IF;
 INSERT INTO worker_runtime_generations(kind,resource_id,deleted_at)
 VALUES(k,id,CASE WHEN removed THEN now() END)
 ON CONFLICT(kind,resource_id) DO UPDATE SET generation=worker_runtime_generations.generation+1,
 incarnation=CASE WHEN recreated OR (worker_runtime_generations.deleted_at IS NOT NULL AND NOT removed) THEN replace(gen_random_uuid()::text,'-','') ELSE worker_runtime_generations.incarnation END,
 changed_at=now(),deleted_at=excluded.deleted_at RETURNING generation INTO g;
 INSERT INTO worker_runtime_notifications(kind,resource_id,generation) VALUES(k,id,g)
 ON CONFLICT(kind,resource_id) DO UPDATE SET generation=excluded.generation,claimed_by='',claimed_at=NULL;
END $$;
CREATE OR REPLACE FUNCTION krun_runtime_route_dirty(id text) RETURNS void LANGUAGE plpgsql AS $$
BEGIN
 IF id='' THEN RETURN; END IF;
 INSERT INTO worker_runtime_route_dirty(worker_id) VALUES(id)
 ON CONFLICT(worker_id) DO UPDATE SET generation=worker_runtime_route_dirty.generation+1;
END $$;
CREATE OR REPLACE FUNCTION krun_runtime_source_changed() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE v jsonb; old_v jsonb; wid text;
BEGIN
 v:=CASE WHEN TG_OP='DELETE' THEN to_jsonb(OLD) ELSE to_jsonb(NEW) END;
 IF TG_OP<>'INSERT' THEN old_v:=to_jsonb(OLD); END IF;
 IF TG_TABLE_NAME='krun_organizations' THEN
  PERFORM krun_runtime_touch('organization',v->>'org_id',TG_OP='DELETE',TG_OP='INSERT');
  RETURN NULL;
 END IF;
 IF TG_TABLE_NAME='krun_worker_versions' THEN
  IF TG_OP IN ('INSERT','DELETE') THEN
   PERFORM krun_runtime_touch('version',v->>'version_id',TG_OP='DELETE',TG_OP='INSERT');
  END IF;
  IF TG_OP='INSERT' OR (TG_OP='DELETE' AND NOT (v->>'version_url')::boolean) THEN RETURN NULL; END IF;
 END IF;
 IF TG_TABLE_NAME='krun_resources' THEN
  IF v->>'kind'<>'worker' AND COALESCE(old_v->>'kind','')<>'worker' THEN RETURN NULL; END IF;
  wid:=v->>'resource_id';
 ELSE wid:=v->>'worker_id'; END IF;
 IF TG_TABLE_NAME IN ('krun_worker_environments','krun_worker_retained_assets') THEN
  PERFORM krun_runtime_touch('deployment',wid||'/'||(v->>'env_name'),TG_TABLE_NAME='krun_worker_environments' AND TG_OP='DELETE',TG_TABLE_NAME='krun_worker_environments' AND TG_OP='INSERT');
  IF TG_TABLE_NAME='krun_worker_environments' AND TG_OP<>'UPDATE' THEN PERFORM krun_runtime_route_dirty(wid); END IF;
 ELSE
  IF TG_TABLE_NAME NOT IN ('krun_worker_deployments','krun_worker_versions') THEN
   PERFORM krun_runtime_touch('scope',wid,TG_OP='DELETE' AND TG_TABLE_NAME IN ('krun_workers','krun_resources'),TG_OP='INSERT' AND TG_TABLE_NAME IN ('krun_workers','krun_resources'));
  END IF;
  PERFORM krun_runtime_route_dirty(wid);
 END IF;
 RETURN NULL;
END $$;
CREATE OR REPLACE FUNCTION krun_runtime_host_changed() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE h text; wid text;
BEGIN
 h:=CASE WHEN TG_OP='DELETE' THEN OLD.host ELSE NEW.host END;
 FOR wid IN SELECT DISTINCT worker_id FROM krun_worker_hostname_routes WHERE host=h
  UNION SELECT DISTINCT worker_id FROM worker_runtime_bindings WHERE host=h LOOP
  PERFORM krun_runtime_route_dirty(wid);
 END LOOP;
 IF TG_TABLE_NAME='krun_worker_hostname_routes' THEN
  IF TG_OP<>'INSERT' THEN PERFORM krun_runtime_route_dirty(OLD.worker_id); END IF;
  IF TG_OP<>'DELETE' THEN PERFORM krun_runtime_route_dirty(NEW.worker_id); END IF;
 END IF;
 RETURN NULL;
END $$;
CREATE OR REPLACE FUNCTION krun_runtime_binding_changed() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF TG_OP<>'INSERT' THEN PERFORM krun_runtime_touch('route',OLD.pool||'/'||OLD.host); END IF;
 IF TG_OP<>'DELETE' THEN PERFORM krun_runtime_touch('route',NEW.pool||'/'||NEW.host); END IF;
 RETURN NULL;
END $$;
CREATE OR REPLACE TRIGGER runtime_workers AFTER INSERT OR UPDATE OR DELETE ON krun_workers FOR EACH ROW EXECUTE FUNCTION krun_runtime_source_changed();
CREATE OR REPLACE TRIGGER runtime_resources AFTER INSERT OR UPDATE OR DELETE ON krun_resources FOR EACH ROW EXECUTE FUNCTION krun_runtime_source_changed();
CREATE OR REPLACE TRIGGER runtime_orgs AFTER INSERT OR DELETE ON krun_organizations FOR EACH ROW EXECUTE FUNCTION krun_runtime_source_changed();
CREATE OR REPLACE TRIGGER runtime_environments AFTER INSERT OR DELETE OR UPDATE OF enabled,version_id,candidate_version_id,candidate_weight ON krun_worker_environments FOR EACH ROW EXECUTE FUNCTION krun_runtime_source_changed();
CREATE OR REPLACE TRIGGER runtime_retained AFTER INSERT OR UPDATE OR DELETE ON krun_worker_retained_assets FOR EACH ROW EXECUTE FUNCTION krun_runtime_source_changed();
CREATE OR REPLACE TRIGGER runtime_placements AFTER INSERT OR UPDATE OR DELETE ON krun_worker_placements FOR EACH ROW EXECUTE FUNCTION krun_runtime_source_changed();
CREATE OR REPLACE TRIGGER runtime_domains AFTER INSERT OR UPDATE OR DELETE ON krun_worker_domains FOR EACH ROW EXECUTE FUNCTION krun_runtime_source_changed();
CREATE OR REPLACE TRIGGER runtime_deployments AFTER INSERT OR UPDATE OR DELETE ON krun_worker_deployments FOR EACH ROW EXECUTE FUNCTION krun_runtime_source_changed();
CREATE OR REPLACE TRIGGER runtime_version_urls AFTER UPDATE OF version_url ON krun_worker_versions FOR EACH ROW WHEN(OLD.version_url IS DISTINCT FROM NEW.version_url) EXECUTE FUNCTION krun_runtime_source_changed();
CREATE OR REPLACE TRIGGER runtime_version_deletes AFTER INSERT OR DELETE ON krun_worker_versions FOR EACH ROW EXECUTE FUNCTION krun_runtime_source_changed();
CREATE OR REPLACE TRIGGER runtime_hostnames AFTER INSERT OR UPDATE OR DELETE ON krun_worker_hostnames FOR EACH ROW EXECUTE FUNCTION krun_runtime_host_changed();
CREATE OR REPLACE TRIGGER runtime_hostname_rules AFTER INSERT OR UPDATE OR DELETE ON krun_worker_hostname_routes FOR EACH ROW EXECUTE FUNCTION krun_runtime_host_changed();
CREATE OR REPLACE TRIGGER runtime_bindings AFTER INSERT OR UPDATE OR DELETE ON worker_runtime_bindings FOR EACH ROW EXECUTE FUNCTION krun_runtime_binding_changed();

CREATE TABLE IF NOT EXISTS worker_runtime_sessions (
 pod_uid text PRIMARY KEY,
 pool text NOT NULL,
 config_epoch text NOT NULL,
 session_id text NOT NULL,
 inventory_complete boolean NOT NULL DEFAULT false,
 connected boolean NOT NULL DEFAULT true,
 fresh boolean NOT NULL DEFAULT false,
 rejected boolean NOT NULL DEFAULT false,
 updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS worker_runtime_sessions_expiry ON worker_runtime_sessions(updated_at);
ALTER TABLE worker_runtime_resource_acks ADD COLUMN IF NOT EXISTS session_id text NOT NULL DEFAULT '';

-- Keep resource targets separate from v1 cursors while old controllers drain.
ALTER TABLE krun_worker_operations ADD COLUMN IF NOT EXISTS resource_generation bigint NOT NULL DEFAULT 0;
ALTER TABLE krun_worker_operations ADD COLUMN IF NOT EXISTS resource_epoch text NOT NULL DEFAULT '';
ALTER TABLE krun_worker_operations ADD COLUMN IF NOT EXISTS resource_pool text NOT NULL DEFAULT '';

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
CREATE TABLE IF NOT EXISTS krun_workspace_transfers (
 transfer_id text PRIMARY KEY,
 workspace_id text NOT NULL,
 source_org_id text NOT NULL,
 target_org_id text NOT NULL,
 workspace_revision integer NOT NULL,
 source_revision integer NOT NULL,
 target_revision integer NOT NULL,
 source_approver text NOT NULL DEFAULT '',
 target_approver text NOT NULL DEFAULT '',
 status text NOT NULL CHECK (status IN ('planned','succeeded')),
 revision integer NOT NULL DEFAULT 1,
 digest text NOT NULL,
 expires_at timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS krun_workspace_transfers_expiry ON krun_workspace_transfers(expires_at);
CREATE TABLE IF NOT EXISTS krun_previous_key_credentials (
 hash text PRIMARY KEY,
 key_id text NOT NULL,
 expires_at timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS krun_previous_key_credentials_key ON krun_previous_key_credentials(key_id);
CREATE INDEX IF NOT EXISTS krun_previous_key_credentials_expiry ON krun_previous_key_credentials(expires_at);
