package auth

import (
	"strings"
	"time"

	"github.com/krun-dev/krun/internal/authorization"
	"github.com/krun-dev/krun/internal/config"
	"github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/iam"
	"github.com/krun-dev/krun/internal/securetoken"
)

func syncDirectory(st *domain.State, user domain.User, c config.DirectorySyncConfig, claims domain.DirectoryClaims, now time.Time) error {
	// The unique directory mapping and founder grant commit in the same login
	// transaction. A concurrent loser retries with the existing mapping.
	_, mapped := st.DirectoryMappings[domain.DirectoryKey(c.Namespace, "organization", claims.OrganizationID)]
	org, orgManaged, err := directoryEntity(st, c.Namespace, "organization", c.Organization, directoryObject{
		external: claims.OrganizationID,
		name:     claims.OrganizationName,
		fullName: claims.OrganizationFullName,
	}, "", user.Source)
	if err != nil {
		return err
	}
	workspace, workspaceManaged, err := directoryEntity(st, c.Namespace, "workspace", c.Workspace, directoryObject{
		external: claims.WorkspaceID,
		name:     claims.WorkspaceName,
	}, org, user.Source)
	if err != nil {
		return err
	}
	if workspace != "" {
		w, ok := st.Workspaces[workspace]
		if !ok || (org != "" && w.Organization != org) {
			return domain.Conflict("DIRECTORY_PARENT_CHANGED", "Directory Workspace does not match the current parent")
		}
		if org == "" {
			org = w.Organization
		}
	}
	if org == "" {
		return nil
	}
	if !authorization.SourceAllowed(st, user, org) {
		return domain.Forbidden()
	}
	orgRole := authorization.DepartmentMember
	if c.MemberCreateWorkspace {
		orgRole = authorization.DepartmentWorkspaceCreator
	}
	if c.FirstMemberAdmin && !mapped && orgManaged && c.Organization.AutoCreate && c.Organization.AutoMembership && !authorization.AccessBlocked(st, user.ID, org, "") {
		roleID := securetoken.NewID("role")
		st.Assignments[roleID] = domain.Assignment{ID: roleID, SubjectKind: "user", SubjectID: user.ID, Role: authorization.OrganizationSuperAdmin, ScopeKind: "organization", ScopeID: org, Revision: 1}
	}
	ttl := c.MembershipTTLSeconds
	if ttl == 0 {
		ttl = 3600
	}
	for key, grant := range st.DirectoryGrants {
		if grant.Namespace == c.Namespace && grant.UserID == user.ID {
			delete(st.DirectoryGrants, key)
		}
	}
	for _, e := range []struct {
		kind, id, external string
		enabled            bool
		role               string
	}{
		{"organization", org, claims.OrganizationID, c.Organization.AutoMembership && orgManaged, orgRole},
		{"workspace", workspace, claims.WorkspaceID, c.Workspace.AutoMembership && workspaceManaged, "viewer"},
	} {
		if !e.enabled || e.id == "" || authorization.AccessBlocked(st, user.ID, org, "") || (e.kind == "workspace" && authorization.AccessBlocked(st, user.ID, org, workspace)) {
			continue
		}
		g := domain.DirectoryGrant{Namespace: c.Namespace, Kind: e.kind, TargetID: e.id, UserID: user.ID, Role: e.role, Expires: now.Add(time.Duration(ttl) * time.Second).UTC().Truncate(time.Microsecond), MappingExternalID: e.external}
		st.DirectoryGrants[domain.DirectoryKey(g.Namespace, g.Kind, g.TargetID, g.UserID)] = g
	}
	return nil
}

type directoryObject struct {
	external string
	name     string
	fullName string
}

func directoryEntity(
	st *domain.State,
	namespace, kind string,
	cfg config.DirectoryEntityConfig,
	object directoryObject,
	parent, source string,
) (string, bool, error) {
	if cfg.FixedID != "" {
		return cfg.FixedID, false, nil
	}
	if cfg.IDClaim == "" {
		return "", false, nil
	}
	external := object.external
	if external == "" {
		return "", false, domain.Invalid("DIRECTORY_CLAIM_REQUIRED", "Directory ID claim is missing")
	}

	name := object.name
	validName := validDirectoryName(kind, name)
	fullName := object.fullName
	if fullName == name || (fullName != "" && iam.ValidateOrganizationName(fullName) != nil) {
		fullName = ""
	}
	key := domain.DirectoryKey(namespace, kind, external)
	if m, ok := st.DirectoryMappings[key]; ok {
		if !m.Active {
			return "", false, domain.Forbidden()
		}
		if kind == "organization" {
			o, exists := st.Organizations[m.TargetID]
			if !exists {
				return "", false, domain.NotFound()
			}
			if validName && (o.Name != name || o.FullName != fullName) {
				o.Name = name
				o.FullName = fullName
				o.Revision++
				st.Organizations[o.ID] = o
			}
		} else {
			w, exists := st.Workspaces[m.TargetID]
			if !exists {
				return "", false, domain.NotFound()
			}
			if validName && w.Name != name {
				w.Name = name
				w.Revision++
				st.Workspaces[w.ID] = w
			}
		}
		return m.TargetID, true, nil
	}
	if !cfg.AutoCreate || !validName {
		return "", false, domain.Invalid("DIRECTORY_MAPPING_REQUIRED", "Directory object requires an existing mapping")
	}
	var id string
	if kind == "organization" {
		id = securetoken.NewID("org")
		st.Organizations[id] = domain.Organization{
			ID: id, Name: name, FullName: fullName,
			Sources: []string{source}, Revision: 1,
		}
	} else {
		if _, ok := st.Organizations[parent]; !ok {
			return "", false, domain.NotFound()
		}
		id = securetoken.NewID("ws")
		st.Workspaces[id] = domain.Workspace{ID: id, Name: name, Organization: parent, Revision: 1, OwnershipRevision: 1}
	}
	st.DirectoryMappings[key] = domain.DirectoryMapping{Namespace: namespace, Kind: kind, ExternalID: external, TargetID: id, Active: true, Revision: 1}
	return id, true, nil
}

func validDirectoryName(kind, name string) bool {
	if kind == "organization" {
		return iam.ValidateOrganizationName(name) == nil
	}
	return len(name) <= 128 && strings.TrimSpace(name) != "" && !strings.ContainsRune(name, 0)
}
