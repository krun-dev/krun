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
