ALTER TABLE krun_organizations ADD COLUMN IF NOT EXISTS require_org_membership boolean NOT NULL DEFAULT false;
ALTER TABLE krun_organizations ADD COLUMN IF NOT EXISTS disable_personal_keys boolean NOT NULL DEFAULT false;
ALTER TABLE krun_organizations ADD COLUMN IF NOT EXISTS disable_machine_keys boolean NOT NULL DEFAULT false;
ALTER TABLE krun_workspaces ADD COLUMN IF NOT EXISTS require_org_membership boolean NOT NULL DEFAULT false;
ALTER TABLE krun_workspaces ADD COLUMN IF NOT EXISTS disable_personal_keys boolean NOT NULL DEFAULT false;
ALTER TABLE krun_workspaces ADD COLUMN IF NOT EXISTS disable_machine_keys boolean NOT NULL DEFAULT false;
