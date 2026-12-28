package iam

import (
	"github.com/krun-dev/krun/internal/authorization"
	"github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/securetoken"
)

func validateAssignment(st *domain.State, t authorization.Target, in AssignmentInput) error {
	if authorization.ZoneRole(in.Role) != (in.Conditions.ZoneID != "") {
		return domain.Invalid("POLICY_INVALID", "Only zone route roles require a zone_id")
	}
	if t.Kind == "system" {
		if in.Role != "system_admin" || in.ScopeKind != "system" || in.ScopeID != "system" || len(in.Conditions.Environments) > 0 {
			return domain.Invalid("POLICY_INVALID", "System scope permits only system_admin")
		}
	} else if in.ScopeKind == "workspace" {
		w, ok := st.Workspaces[in.ScopeID]
		if !ok || w.Organization != t.ID || !authorization.WorkspacePolicyRole(in.Role) || len(in.Conditions.Environments) > 0 {
			return domain.Invalid("POLICY_INVALID", "Invalid Workspace role or scope")
		}
	} else {
		if !authorization.OrganizationRoleValid(in.Role) {
			return domain.Invalid("POLICY_INVALID", "Unknown organization role")
		}
		if in.Role != "viewer" && in.Role != "resource_editor" && (in.ScopeKind != "organization" || len(in.Conditions.Environments) > 0) {
			return domain.Invalid("POLICY_INVALID", "Organization roles require the entire organization")
		}
		if in.ScopeKind == "organization" {
			if in.ScopeID != t.ID {
				return domain.Invalid("POLICY_INVALID", "Wrong organization scope")
			}
		} else {
			res, ok := st.Resources[in.ScopeID]
			if !ok || res.Organization != t.ID || res.Kind != in.ScopeKind {
				return domain.Invalid("POLICY_INVALID", "Invalid resource scope")
			}
		}
	}
	for _, env := range in.Conditions.Environments {
		if !authorization.ReservedEnvironmentValid(env) {
			return domain.Invalid("POLICY_INVALID", "Unknown environment")
		}
	}
	if in.SubjectKind == "user" {
		u, ok := st.Users[in.SubjectID]
		if !ok || u.Status != "active" {
			return domain.Invalid("POLICY_INVALID", "Active user required")
		}
		if t.Kind == "organization" {
			if !authorization.OrganizationMember(st, u, t.ID) {
				return domain.Invalid("POLICY_INVALID", "Organization membership required")
			}
		}
	} else if in.SubjectKind == "group" {
		g, ok := st.Groups[in.SubjectID]
		if !ok || !sameScope(g, t) {
			return domain.Invalid("POLICY_INVALID", "Group must belong to this scope")
		}
	} else {
		return domain.Invalid("POLICY_INVALID", "Subject must be user or group")
	}
	return nil
}
func assignmentScope(st *domain.State, a domain.Assignment, t authorization.Target) bool {
	if t.Kind == "system" {
		return a.ScopeKind == "system"
	}
	return a.ScopeKind != "system" && authorization.ScopeOrganization(st, a) == t.ID
}

type ListedAssignment struct {
	domain.Assignment
	SubjectName   string `json:"subject_name,omitempty"`
	ScopeName     string `json:"scope_name,omitempty"`
	RevokeBlocked bool   `json:"revoke_blocked,omitempty"`
}

func (s Service) Assignments(st *domain.State, t authorization.Target) ([]ListedAssignment, error) {
	out := []ListedAssignment{}
	activeAdminGrants := 0
	lastAdminIndex := 0

	for _, assignment := range st.Assignments {
		if !assignmentScope(st, assignment, t) {
			continue
		}
		if t.Kind == "organization" && s.isActiveOrganizationAdminGrant(st, t.ID, assignment) {
			activeAdminGrants++
			lastAdminIndex = len(out)
		}
		item := ListedAssignment{Assignment: assignment}
		item.Role = authorization.AssignmentRole(item.Role)
		switch assignment.SubjectKind {
		case "user":
			item.SubjectName = st.Users[assignment.SubjectID].Name
		case "group":
			item.SubjectName = st.Groups[assignment.SubjectID].Name
		}
		switch assignment.ScopeKind {
		case "organization":
			item.ScopeName = st.Organizations[assignment.ScopeID].Name
		case "workspace":
			item.ScopeName = st.Workspaces[assignment.ScopeID].Name
		case "worker", "model":
			item.ScopeName = st.Resources[assignment.ScopeID].Name
		}
		out = append(out, item)
	}
	if activeAdminGrants == 1 {
		out[lastAdminIndex].RevokeBlocked = true
	}
	return out, nil
}

func (s Service) WriteAssignment(st *domain.State, t authorization.Target, assignmentID string, in AssignmentInput, update bool) (domain.Assignment, error) {
	// The old administrator ID is an input alias for organization scope only.
	if in.Role == "org_admin" {
		in.Role = authorization.OrganizationSuperAdmin
	}
	if in.Role == "member" {
		return domain.Assignment{}, domain.Invalid("POLICY_INVALID", "Use members to add an organization member. Use resource_editor for direct resource access.")
	}
	if target, err := authorization.ResolveReference(st, in.ScopeKind, in.ScopeID, "global"); err == nil {
		in.ScopeID = target.ID
	}
	if e := validateAssignment(st, t, in); e != nil {
		return domain.Assignment{}, e
	}
	id := securetoken.NewID("role")
	rev := 1
	changesAdmin := t.Kind == "organization" && authorization.OrganizationAdministrator(in.Role)
	if update {
		id = assignmentID
		old, ok := st.Assignments[id]
		if !ok || !assignmentScope(st, old, t) {
			return domain.Assignment{}, domain.NotFound()
		}
		if in.Revision != old.Revision {
			return domain.Assignment{}, domain.Conflict("REVISION_CONFLICT", "Assignment changed")
		}
		rev = old.Revision + 1
		changesAdmin = changesAdmin || (t.Kind == "organization" && authorization.OrganizationAdministrator(old.Role))
	}
	hadAdmin := changesAdmin && s.hasOrganizationAdmin(st, t.ID)
	a := domain.Assignment{ID: id, SubjectKind: in.SubjectKind, SubjectID: in.SubjectID, Role: in.Role, ScopeKind: in.ScopeKind, ScopeID: in.ScopeID, Conditions: in.Conditions, Revision: rev}
	// Serialize new account grants against ownership transfers.
	if a.ScopeKind == "workspace" {
		touchWorkspace(st, a.ScopeID)
	}
	st.Assignments[id] = a
	st.Revision++
	if changesAdmin {
		if err := s.finishOrganizationAdminChange(st, t.ID, hadAdmin); err != nil {
			return domain.Assignment{}, err
		}
	}
	if e := s.ensureAdmin(st); e != nil {
		return domain.Assignment{}, e
	}
	return a, nil
}

func (s Service) DeleteAssignment(st *domain.State, t authorization.Target, id string) error {
	a, ok := st.Assignments[id]
	if !ok || !assignmentScope(st, a, t) {
		return domain.NotFound()
	}
	changesAdmin := t.Kind == "organization" && authorization.OrganizationAdministrator(a.Role)
	hadAdmin := changesAdmin && s.hasOrganizationAdmin(st, t.ID)
	delete(st.Assignments, a.ID)
	st.Revision++
	if changesAdmin {
		if err := s.finishOrganizationAdminChange(st, t.ID, hadAdmin); err != nil {
			return err
		}
	}
	if e := s.ensureAdmin(st); e != nil {
		return e
	}
	return nil
}
