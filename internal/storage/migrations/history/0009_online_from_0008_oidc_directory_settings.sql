CREATE TABLE IF NOT EXISTS krun_oidc_directory_settings (
 provider_id text NOT NULL,
 source_id text NOT NULL,
 revision integer NOT NULL CHECK (revision > 0),
 enabled boolean NOT NULL,
 settings jsonb NOT NULL,
 PRIMARY KEY (provider_id, source_id)
);
