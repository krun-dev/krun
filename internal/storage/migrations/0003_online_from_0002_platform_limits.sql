CREATE TABLE IF NOT EXISTS krun_platform_limits (
 org_id text PRIMARY KEY,
 workers integer NOT NULL DEFAULT 0 CHECK (workers >= 0),
 buckets integer NOT NULL DEFAULT 0 CHECK (buckets >= 0),
 active_builds integer NOT NULL DEFAULT 0 CHECK (active_builds >= 0),
 artifact_bytes bigint NOT NULL DEFAULT 0 CHECK (artifact_bytes >= 0),
 revision integer NOT NULL DEFAULT 1
);
