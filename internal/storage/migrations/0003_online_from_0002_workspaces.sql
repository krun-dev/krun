CREATE TABLE IF NOT EXISTS krun_workspaces (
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

ALTER TABLE krun_resources ADD COLUMN IF NOT EXISTS workspace_id text;
CREATE UNIQUE INDEX IF NOT EXISTS krun_resources_workspace_locator ON krun_resources(workspace_id, kind, locator) WHERE workspace_id IS NOT NULL AND locator <> '';
CREATE INDEX IF NOT EXISTS krun_resources_workspace_cursor ON krun_resources(workspace_id, kind, resource_id COLLATE "C") WHERE workspace_id IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS krun_resources_legacy_locator ON krun_resources(org_id, kind, locator) WHERE workspace_id IS NULL AND locator <> '';
DROP INDEX IF EXISTS krun_resources_locator;
