package iam

import (
	"github.com/krun-dev/krun/internal/authorization"
	"github.com/krun-dev/krun/internal/domain"
)

type ListedMember struct {
	domain.User
	Membership      string `json:"membership"`
	DirectorySynced bool   `json:"directory_synced,omitempty"`
	DirectoryOnly   bool   `json:"directory_only,omitempty"`
}

func (s Service) Members(st *domain.State, t authorization.Target) ([]ListedMember, error) {
	out := []ListedMember{}
	seen := map[string]int{}
	for _, m := range st.Members {
		if m.Organization == t.ID {
			seen[m.User] = len(out)
			out = append(out, ListedMember{User: st.Users[m.User], Membership: "member"})
		}
	}
	for _, g := range st.DirectoryGrants {
		if g.Kind != "organization" || g.TargetID != t.ID {
			continue
		}
		user := st.Users[g.UserID]
		role := authorization.DepartmentRole(g, user, t.ID)
		if user.Status != "active" || role == "" || !authorization.SourceAllowed(st, user, t.ID) || authorization.AccessBlocked(st, user.ID, t.ID, "") {
			continue
		}
		if i, ok := seen[user.ID]; ok {
			out[i].DirectorySynced = true
		} else {
			seen[user.ID] = len(out)
			out = append(out, ListedMember{User: user, DirectoryOnly: true, Membership: "member", DirectorySynced: true})
		}
	}
	return out, nil
}

func (s Service) AddMember(st *domain.State, t authorization.Target, in MemberInput) (domain.Member, error) {
	u, ok := st.Users[in.User]
	if !ok || u.Status != "active" {
		return domain.Member{}, domain.Invalid("INVALID_REQUEST", "Existing active local user_id required")
	}
	m := domain.Member{Organization: t.ID, User: u.ID}
	st.Members[domain.MemberKey(t.ID, u.ID)] = m
	st.Revision++
	return m, nil
}

func (s Service) DeleteMember(st *domain.State, t authorization.Target, user string) error {
	if _, ok := st.Members[domain.MemberKey(t.ID, user)]; !ok {
		return domain.NotFound()
	}
	hadAdmin := s.hasOrganizationAdmin(st, t.ID)
	delete(st.Members, domain.MemberKey(t.ID, user))
	for id, g := range st.Groups {
		if g.ScopeKind == "organization" && g.ScopeID == t.ID {
			g.Members = remove(g.Members, user)
			g.Revision++
			st.Groups[id] = g
		}
	}
	for id, a := range st.Assignments {
		if a.SubjectKind == "user" && a.SubjectID == user && authorization.ScopeOrganization(st, a) == t.ID {
			delete(st.Assignments, id)
		}
	}
	st.Revision++
	return s.finishOrganizationAdminChange(st, t.ID, hadAdmin)
}
