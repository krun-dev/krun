package authorization

import (
	"time"

	"github.com/krun-dev/krun/internal/domain"
)

func AccessBlocked(st *domain.State, user, org, workspace string) bool {
	if org != "" {
		if _, ok := st.AccessBlocks[domain.DirectoryKey("organization", org, user)]; ok {
			return true
		}
	}
	if workspace != "" {
		if _, ok := st.AccessBlocks[domain.DirectoryKey("workspace", workspace, user)]; ok {
			return true
		}
	}
	return false
}

func activeDirectoryGrant(grant domain.DirectoryGrant, user domain.User) bool {
	return grant.UserID == user.ID && time.Now().UTC().Before(grant.Expires)
}

// Membership must be rechecked on every request. An assignment alone cannot
// preserve department privileges after a move or directory expiry.
func OrganizationMember(st *domain.State, user domain.User, org string) bool {
	_, ok := st.Members[domain.MemberKey(org, user.ID)]
	if ok {
		return true
	}
	if !SourceAllowed(st, user, org) || AccessBlocked(st, user.ID, org, "") {
		return false
	}
	// Legacy "member" rows provided directory discovery only. Do not make
	// dormant grants effective before a fresh login provisions the new role.
	for _, g := range st.DirectoryGrants {
		if ActiveDepartmentMembership(g, user, org) {
			return true
		}
	}
	return false
}

const (
	DepartmentMember           = "department_member"
	DepartmentWorkspaceCreator = "department_workspace_creator"
)

// ActiveDepartmentMembership excludes legacy discovery-only directory rows.
func ActiveDepartmentMembership(g domain.DirectoryGrant, user domain.User, org string) bool {
	return g.Role != "member" && DepartmentRole(g, user, org) != ""
}

// These storage values encode the directory's workspace creation policy.
// Clients see a single membership regardless of how the user joined.
func DepartmentRole(g domain.DirectoryGrant, user domain.User, org string) string {
	if g.Kind != "organization" || g.TargetID != org || !activeDirectoryGrant(g, user) {
		return ""
	}
	switch g.Role {
	case "member", DepartmentMember:
		return DepartmentMember
	case DepartmentWorkspaceCreator:
		return DepartmentWorkspaceCreator
	}
	return ""
}

// Directory membership alone never grants access to existing workspaces.
func DirectoryMember(st *domain.State, user domain.User, org string) bool {
	if !SourceAllowed(st, user, org) || AccessBlocked(st, user.ID, org, "") {
		return false
	}
	for _, g := range st.DirectoryGrants {
		if DepartmentRole(g, user, org) != "" {
			return true
		}
	}
	return false
}

func WorkspaceAdmission(st *domain.State, org, workspace string) domain.Admission {
	a := st.Organizations[org].Admission
	b := st.Workspaces[workspace].Admission
	return domain.Admission{
		RequireOrgMembership: a.RequireOrgMembership || b.RequireOrgMembership,
		DisablePersonalKeys:  a.DisablePersonalKeys || b.DisablePersonalKeys,
		DisableMachineKeys:   a.DisableMachineKeys || b.DisableMachineKeys,
	}
}

func WorkspaceUserAllowed(st *domain.State, user domain.User, org, workspace string) bool {
	if !SourceAllowed(st, user, org) || AccessBlocked(st, user.ID, org, workspace) {
		return false
	}
	if !WorkspaceAdmission(st, org, workspace).RequireOrgMembership {
		return true
	}
	if _, ok := st.Members[domain.MemberKey(org, user.ID)]; ok {
		return true
	}
	for _, g := range st.DirectoryGrants {
		if g.Kind == "organization" && g.TargetID == org && activeDirectoryGrant(g, user) {
			return true
		}
	}
	return false
}
