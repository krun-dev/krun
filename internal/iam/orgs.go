package iam

import (
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/krun-dev/krun/internal/authorization"
	"github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/resourcename"
	"github.com/krun-dev/krun/internal/securetoken"
)

func (s Service) Organizations(st *domain.State, p authorization.Principal) ([]domain.Organization, error) {
	out := []domain.Organization{}
	for _, org := range st.Organizations {
		t, _ := authorization.Resolve(st, "organization", org.ID, "global")
		d, e := authorization.Authorize(st, p, "organization.read", t)
		if e != nil {
			return nil, e
		}
		if d.Allowed {
			out = append(out, org)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// ValidateOrganizationName applies to both display names and directory full names.
func ValidateOrganizationName(name string) error {
	if len(name) > domain.OrganizationNameMaxBytes || !utf8.ValidString(name) ||
		strings.TrimSpace(name) == "" || strings.ContainsRune(name, 0) {
		return domain.Invalid("INVALID_REQUEST", "Organization name required (max 512 bytes)")
	}
	return nil
}

func (s Service) CreateOrganization(st *domain.State, p authorization.Principal, in OrganizationCreateInput) (domain.Organization, error) {
	if err := ValidateOrganizationName(in.Name); err != nil {
		return domain.Organization{}, err
	}
	id := securetoken.NewID("org")
	shortName, err := resourcename.Make(firstName(in.ShortName, in.Name), 1, resourcename.OrganizationMax)
	if err != nil {
		return domain.Organization{}, err
	}
	if securetoken.IsID(shortName, "org") {
		return domain.Organization{}, domain.Invalid("LOCATOR_INVALID", "Choose a different organization short name")
	}
	for _, existing := range st.Organizations {
		if existing.ShortName == shortName {
			if in.ShortName != "" {
				return domain.Organization{}, domain.Conflict("LOCATOR_CONFLICT", "Organization short name already exists")
			}
			suffix := "-" + id[len(id)-12:]
			shortName = strings.TrimRight(shortName[:min(len(shortName), resourcename.OrganizationMax-len(suffix))], "-") + suffix
			break
		}
	}
	org := domain.Organization{ShortName: shortName, ID: id, Name: in.Name, Sources: []string{}, Revision: 1}
	st.Organizations[org.ID] = org
	st.Members[domain.MemberKey(org.ID, p.User.ID)] = domain.Member{Organization: org.ID, User: p.User.ID}
	roleID := securetoken.NewID("role")
	st.Assignments[roleID] = domain.Assignment{ID: roleID, SubjectKind: "user", SubjectID: p.User.ID, Role: "org_admin", ScopeKind: "organization", ScopeID: org.ID, Revision: 1}
	st.Revision++
	return org, nil
}

func (s Service) UpdateOrganization(st *domain.State, t authorization.Target, in OrganizationInput) (domain.Organization, error) {
	if err := ValidateOrganizationName(in.Name); err != nil {
		return domain.Organization{}, err
	}
	for _, src := range in.Sources {
		if !s.sourceEnabled(src) {
			return domain.Organization{}, domain.Invalid("INVALID_REQUEST", "Unknown or disabled source")
		}
	}
	org := st.Organizations[t.ID]
	if in.Revision != org.Revision {
		return domain.Organization{}, domain.Conflict("REVISION_CONFLICT", "Organization changed")
	}
	hadAdmin := !slices.Equal(org.Sources, in.Sources) && s.hasOrganizationAdmin(st, t.ID)
	org.Name = in.Name
	org.Sources = in.Sources
	if in.Admission != nil {
		org.Admission = *in.Admission
	}
	st.Organizations[t.ID] = org

	if err := s.finishOrganizationAdminChange(st, t.ID, hadAdmin); err != nil {
		return domain.Organization{}, err
	}
	st.Revision++
	return st.Organizations[t.ID], nil
}

func (s Service) hasOrganizationAdmin(st *domain.State, org string) bool {
	for _, assignment := range st.Assignments {
		if s.isActiveOrganizationAdminGrant(st, org, assignment) {
			return true
		}
	}
	return false
}

func (s Service) isActiveOrganizationAdminGrant(st *domain.State, org string, assignment domain.Assignment) bool {
	if assignment.Role != "org_admin" || assignment.ScopeKind != "organization" || assignment.ScopeID != org {
		return false
	}

	isEligible := func(id string) bool {
		user := st.Users[id]
		_, member := st.Members[domain.MemberKey(org, id)]
		return member && user.Status == "active" &&
			s.sourceEnabled(user.Source) && authorization.SourceAllowed(st, user, org)
	}

	if assignment.SubjectKind == "user" {
		return isEligible(assignment.SubjectID)
	}
	group, ok := st.Groups[assignment.SubjectID]
	if !ok || group.ScopeKind != "organization" || group.ScopeID != org {
		return false
	}
	for _, member := range group.Members {
		if isEligible(member) {
			return true
		}
	}
	return false
}

func (s Service) finishOrganizationAdminChange(st *domain.State, org string, hadAdmin bool) error {
	if hadAdmin && !s.hasOrganizationAdmin(st, org) {
		return domain.Conflict("LAST_ORG_ADMIN", "Grant another active member the organization administrator role first.")
	}

	// The organization revision is the shared CAS for changes to its admin
	// grants and memberships, even when the writes affect different rows.
	organization := st.Organizations[org]
	organization.Revision++
	st.Organizations[org] = organization
	return nil
}

// MembershipRoles reports the current user's own effective assignment names;
// it does not translate them into Cloudflare roles or grant new permissions.
func (s Service) MembershipRoles(st *domain.State, p authorization.Principal, org string) []string {
	names := map[string]bool{}
	for _, a := range st.Assignments {
		if !authorization.RoleMatches(st, a, p.User) {
			continue
		}
		if a.ScopeKind == "system" && a.Role == "system_admin" || a.ScopeKind == "organization" && a.ScopeID == org {
			names[a.Role] = true
		}
	}
	out := []string{}
	for name := range names {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}
