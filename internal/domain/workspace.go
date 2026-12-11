package domain

import "time"

// WorkerNamespace owns runtime data, artifact paths, and secret encryption.
// It is stable when an organization transfers a Workspace.
func WorkerNamespace(organization, workspace string) string {
	if workspace != "" {
		return workspace
	}
	return organization
}

type Admission struct {
	RequireOrgMembership bool `json:"require_org_membership"`
	DisablePersonalKeys  bool `json:"disable_personal_keys"`
	DisableMachineKeys   bool `json:"disable_machine_keys"`
}

type Workspace struct {
	Admission         Admission `json:"admission"`
	ID                string    `json:"workspace_id"`
	Organization      string    `json:"organization_id"`
	Name              string    `json:"name"`
	Revision          int       `json:"revision"`
	OwnershipRevision int       `json:"ownership_revision"`
}

type WorkspaceMember struct {
	Workspace string `json:"workspace_id"`
	User      string `json:"user_id"`
	Role      string `json:"role"`
}

type WorkspaceInvitation struct {
	ID        string    `json:"invitation_id"`
	Workspace string    `json:"workspace_id"`
	User      string    `json:"user_id"`
	Inviter   string    `json:"inviter_user_id"`
	Role      string    `json:"role"`
	Expires   time.Time `json:"expires_at"`
}
