package iam

import (
	"slices"
	"strings"
	"time"

	"github.com/krun-dev/krun/internal/authorization"
	"github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/securetoken"
)

type WorkspaceInviteInput struct {
	User string `json:"user_id"`
	Role string `json:"role"`
}

func (s Service) CreateWorkspace(st *domain.State, org, name string) (domain.Workspace, error) {
	name = strings.TrimSpace(name)
	if !nameValid(name) {
		return domain.Workspace{}, domain.Invalid("INVALID_REQUEST", "Workspace name required (max 128 bytes)")
	}
	if _, ok := st.Organizations[org]; !ok {
		return domain.Workspace{}, domain.NotFound()
	}
	w := domain.Workspace{
		ID: securetoken.NewID("ws"), Organization: org, Name: name,
		Revision: 1, OwnershipRevision: 1,
	}
	st.Workspaces[w.ID] = w
	st.Revision++
	return w, nil
}

func (s Service) VisibleWorkspaces(st *domain.State, p authorization.Principal) ([]domain.Workspace, error) {
	out := []domain.Workspace{}
	for _, w := range st.Workspaces {
		t, err := authorization.Resolve(st, "workspace", w.ID, "global")
		if err != nil {
			continue
		}
		decision, err := authorization.Authorize(st, p, "workspace.read", t)
		if err != nil {
			return nil, err
		}
		if decision.Allowed {
			out = append(out, w)
		}
	}
	slices.SortFunc(out, func(a, b domain.Workspace) int { return strings.Compare(a.ID, b.ID) })
	return out, nil
}

func (s Service) InviteWorkspaceMember(st *domain.State, t authorization.Target, inviter domain.User, in WorkspaceInviteInput, now time.Time) (domain.WorkspaceInvitation, error) {
	if in.Role != "viewer" && in.Role != "developer" && in.Role != "workspace_admin" {
		return domain.WorkspaceInvitation{}, domain.Invalid("INVALID_REQUEST", "Invalid Workspace role")
	}
	if in.Role == "workspace_admin" && !authorization.IsAdmin(st, inviter, t.Organization) {
		return domain.WorkspaceInvitation{}, domain.Forbidden()
	}
	user := st.Users[in.User]
	if user.ID == "" || user.Status != "active" || !s.sourceEnabled(user.Source) || !authorization.WorkspaceUserAllowed(st, user, t.Organization, t.ID) {
		return domain.WorkspaceInvitation{}, domain.Invalid("INVALID_REQUEST", "An active user allowed by the organization is required")
	}
	if _, ok := st.WorkspaceMembers[domain.MemberKey(t.ID, user.ID)]; ok {
		return domain.WorkspaceInvitation{}, domain.Conflict("WORKSPACE_MEMBER_EXISTS", "User already belongs to the Workspace")
	}
	for id, in := range st.WorkspaceInvitations {
		if in.Workspace != t.ID || in.User != user.ID {
			continue
		}
		if now.Before(in.Expires) {
			return domain.WorkspaceInvitation{}, domain.Conflict("WORKSPACE_INVITATION_EXISTS", "A Workspace invitation is already pending")
		}
		delete(st.WorkspaceInvitations, id)
	}
	invitation := domain.WorkspaceInvitation{
		ID: securetoken.NewID("wsi"), Workspace: t.ID, User: user.ID, Inviter: inviter.ID, Role: in.Role,
		Expires: now.Add(7 * 24 * time.Hour).UTC().Truncate(time.Microsecond),
	}
	st.WorkspaceInvitations[invitation.ID] = invitation
	touchWorkspace(st, t.ID)
	st.Revision++
	return invitation, nil
}

func (s Service) AcceptWorkspaceInvitation(st *domain.State, t authorization.Target, user domain.User, id string, now time.Time) (domain.WorkspaceMember, error) {
	in, ok := st.WorkspaceInvitations[id]
	if !ok || in.Workspace != t.ID || in.User != user.ID || !now.Before(in.Expires) {
		return domain.WorkspaceMember{}, domain.NotFound()
	}
	if !authorization.WorkspaceUserAllowed(st, user, t.Organization, t.ID) {
		return domain.WorkspaceMember{}, domain.Forbidden()
	}
	inviter := st.Users[in.Inviter]
	if inviter.Status != "active" || !s.sourceEnabled(inviter.Source) {
		return domain.WorkspaceMember{}, domain.Forbidden()
	}
	decision, err := authorization.Authorize(st, authorization.Principal{User: inviter}, "workspace.member.manage", t)
	if err != nil {
		return domain.WorkspaceMember{}, err
	}
	if !decision.Allowed || (in.Role == "workspace_admin" && !authorization.IsAdmin(st, inviter, t.Organization)) {
		return domain.WorkspaceMember{}, domain.Forbidden()
	}
	key := domain.MemberKey(t.ID, user.ID)
	if _, ok := st.WorkspaceMembers[key]; ok {
		return domain.WorkspaceMember{}, domain.Conflict("WORKSPACE_MEMBER_EXISTS", "User already belongs to the Workspace")
	}
	member := domain.WorkspaceMember{Workspace: t.ID, User: user.ID, Role: in.Role}
	st.WorkspaceMembers[key] = member
	delete(st.WorkspaceInvitations, id)
	touchWorkspace(st, t.ID)
	st.Revision++
	return member, nil
}

func (s Service) RemoveWorkspaceMember(st *domain.State, t authorization.Target, actor domain.User, user string) error {
	key := domain.MemberKey(t.ID, user)
	if _, ok := st.WorkspaceMembers[key]; !ok {
		return domain.NotFound()
	}
	if m := st.WorkspaceMembers[key]; m.Role == "workspace_admin" && !authorization.IsAdmin(st, actor, t.Organization) {
		return domain.Forbidden()
	}
	delete(st.WorkspaceMembers, key)
	for id, in := range st.WorkspaceInvitations {
		if in.Workspace == t.ID && in.User == user {
			delete(st.WorkspaceInvitations, id)
		}
	}
	touchWorkspace(st, t.ID)
	st.Revision++
	return nil
}

func touchWorkspace(st *domain.State, id string) {
	if workspace, ok := st.Workspaces[id]; ok {
		workspace.Revision++
		st.Workspaces[id] = workspace
	}
}

func (s Service) UpdateWorkspace(st *domain.State, id string, expected int, name string, admission *domain.Admission) (domain.Workspace, error) {
	w := st.Workspaces[id]
	if w.Revision != expected {
		return w, domain.Conflict("REVISION_CONFLICT", "Workspace changed")
	}
	if name != "" {
		name = strings.TrimSpace(name)
		if !nameValid(name) {
			return w, domain.Invalid("INVALID_REQUEST", "Invalid Workspace name")
		}
		w.Name = name
	}
	if admission != nil {
		w.Admission = *admission
	}
	w.Revision++
	st.Workspaces[id] = w
	st.Revision++
	return w, nil
}

// DirectoryWorkspace is separate from the list of usable accounts. Only a
// caller with independent read access can follow a management link.
type DirectoryWorkspace struct {
	Name         string `json:"name"`
	ManagementID string `json:"management_id,omitempty"`
}

func (s Service) DirectoryWorkspaces(st *domain.State, p authorization.Principal, org string, visible []domain.Workspace) ([]DirectoryWorkspace, error) {
	result := []DirectoryWorkspace{}
	if (p.Kind != "session" && p.Kind != "cli_session") || p.Key != nil || !authorization.DirectoryMember(st, p.User, org) {
		return result, nil
	}
	known := make(map[string]bool, len(visible))
	for _, w := range visible {
		known[w.ID] = true
	}
	for _, w := range st.Workspaces {
		if w.Organization != org || known[w.ID] || authorization.AccessBlocked(st, p.User.ID, org, w.ID) {
			continue
		}
		row := DirectoryWorkspace{Name: w.Name}
		target, err := authorization.Resolve(st, "workspace", w.ID, "global")
		if err != nil {
			continue
		}
		d, err := authorization.Authorize(st, p, "workspace.read", target)
		if err != nil {
			return nil, err
		}
		if d.Allowed {
			row.ManagementID = w.ID
		}
		result = append(result, row)
	}
	slices.SortFunc(result, func(a, b DirectoryWorkspace) int {
		if a.Name == b.Name {
			return strings.Compare(a.ManagementID, b.ManagementID)
		}
		return strings.Compare(a.Name, b.Name)
	})
	return result, nil
}
