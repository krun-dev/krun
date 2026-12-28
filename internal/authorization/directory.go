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

func activeDirectoryGrant(st *domain.State, grant domain.DirectoryGrant, user domain.User) bool {
	return grant.UserID == user.ID && time.Now().UTC().Before(grant.Expires)
}

// DirectoryMember grants name discovery only. It never supplies a workspace role.
func DirectoryMember(st *domain.State, user domain.User, org string) bool {
	if !SourceAllowed(st, user, org) || AccessBlocked(st, user.ID, org, "") {
		return false
	}
	for _, g := range st.DirectoryGrants {
		if g.Kind == "organization" && g.TargetID == org && g.Role == "member" && activeDirectoryGrant(st, g, user) {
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
		if g.Kind == "organization" && g.TargetID == org && activeDirectoryGrant(st, g, user) {
			return true
		}
	}
	return false
}
