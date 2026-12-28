package control

import (
	"net/http"

	"github.com/krun-dev/krun/internal/authorization"
)

func (s *Server) apiRoutes(m *recordingMux) {
	s.organizationInvitationRoutes(m)
	s.workspaceRoutes(m)

	none := m.scoped(scopeNone)
	actor := m.scoped(scopeActor)
	actorAudit := m.scoped(scopeActorAudit)
	org := m.scoped(scopeOrganization)
	orgWide := m.scoped(scopeOrganizationWide)
	worker := m.scoped(scopeWorker)

	for _, base := range []string{"/api/v1/system", "/api/v1/orgs/{org}", "/api/v1/orgs/{org}/workspaces/{workspace}"} {
		actor.HandleFunc("GET "+base+"/users/search", s.protected(true, s.searchUsers))
	}

	actor.HandleFunc("GET /api/v1/roles", s.protected(false, func(st *State, p Principal, r *http.Request) (any, int, error) {
		roles, actions, environments := authorization.Catalog()
		return map[string]any{"membership": "member", "roles": roles, "organization_roles": authorization.OrganizationPolicies(), "workspace_roles": authorization.WorkspacePolicies(), "actions": actions, "environments": environments}, 200, nil
	}))
	none.HandleFunc("POST /api/v1/authz/check", s.protected(false, s.check))
	m.handleFunc(scopeActorAllOrganizations, "GET /api/v1/orgs", s.protected(false, s.orgList))
	actor.HandleFunc("POST /api/v1/orgs", s.protected(true, s.orgCreate))
	actor.HandleFunc("GET /api/v1/orgs/{org}", s.protected(false, s.orgDetail))
	actor.HandleFunc("GET /api/v1/orgs/{org}/permissions", s.protected(false, s.orgPermissions))
	actor.HandleFunc("GET /api/v1/system/config/site-bar", s.protected(true, s.systemSiteBar))
	actor.HandleFunc("PUT /api/v1/system/config/site-bar", s.protected(true, s.systemSiteBar))
	actor.HandleFunc("GET /api/v1/system/config", s.protected(true, s.systemConfig))
	actor.HandleFunc("GET /api/v1/system/config/runtime-pools/{pool}/manifests", s.protected(true, s.systemRuntimePoolManifests))
	actor.HandleFunc("GET /api/v1/system/reports/{report}", s.protected(true, s.platformReport))
	actor.HandleFunc("PUT /api/v1/system/limits/{organization}", s.protected(true, s.setPlatformLimits))
	actor.HandleFunc("GET /api/v1/system/inventory/{kind}", s.protected(true, s.systemInventory))
	none.HandleFunc("PATCH /api/v1/orgs/{org}", s.protected(true, s.orgUpdate))
	none.HandleFunc("POST /api/v1/system/diagnose", s.protected(true, s.diagnoseUser))
	none.HandleFunc("GET /api/v1/system/users", s.protected(false, s.users))
	none.HandleFunc("PATCH /api/v1/system/users/{user}", s.protected(true, s.userUpdate))
	none.HandleFunc("POST /api/v1/system/invitations", s.protected(true, s.inviteHandler))
	actorAudit.HandleFunc("GET /api/v1/system/audit", s.protected(false, s.auditList))
	actorAudit.HandleFunc("GET /api/v1/orgs/{org}/audit", s.protected(false, s.auditList))
	orgWide.HandleFunc("GET /api/v1/orgs/{org}/members", s.protected(false, s.members))
	none.HandleFunc("POST /api/v1/orgs/{org}/members", s.protected(true, s.memberAdd))
	none.HandleFunc("DELETE /api/v1/orgs/{org}/members/{user}", s.protected(true, s.memberDelete))
	for _, base := range []string{"/api/v1/orgs/{org}", "/api/v1/system"} {
		actorAudit.HandleFunc("GET "+base+"/audit/export", s.protected(false, s.auditExport))
		listScope := none
		if base == "/api/v1/orgs/{org}" {
			listScope = orgWide
		}
		listScope.HandleFunc("GET "+base+"/groups", s.protected(false, s.groupList))
		listScope.HandleFunc("GET "+base+"/role-assignments", s.protected(false, s.assignmentList))
		none.HandleFunc("POST "+base+"/groups", s.protected(true, s.groupCreate))
		none.HandleFunc("PATCH "+base+"/groups/{group}", s.protected(true, s.groupUpdate))
		none.HandleFunc("DELETE "+base+"/groups/{group}", s.protected(true, s.groupDelete))
		none.HandleFunc("PUT "+base+"/groups/{group}/members/{user}", s.protected(true, s.groupMember))
		none.HandleFunc("DELETE "+base+"/groups/{group}/members/{user}", s.protected(true, s.groupMember))
		none.HandleFunc("POST "+base+"/role-assignments", s.protected(true, s.assignmentCreate))
		none.HandleFunc("PUT "+base+"/role-assignments/{assignment}", s.protected(true, s.assignmentUpdate))
		none.HandleFunc("DELETE "+base+"/role-assignments/{assignment}", s.protected(true, s.assignmentDelete))
		none.HandleFunc("POST "+base+"/api-keys", s.protected(true, s.keyCreate))
	}
	none.HandleFunc("GET /api/v1/system/api-keys", s.protected(false, s.keyList))
	orgWide.HandleFunc("GET /api/v1/orgs/{org}/api-keys", s.protected(false, s.keyList))
	none.HandleFunc("GET /api/v1/api-keys/{key}", s.protected(false, s.keyDetail))
	none.HandleFunc("PATCH /api/v1/api-keys/{key}", s.protected(true, s.keyUpdate))
	none.HandleFunc("DELETE /api/v1/api-keys/{key}", s.protected(false, s.keyDelete))
	for _, kind := range []string{"workers", "models"} {
		if kind == "models" {
			org.HandleFunc("GET /api/v1/orgs/{org}/"+kind, s.protected(false, s.resourceList))
		}
		org.HandleFunc("POST /api/v1/orgs/{org}/"+kind, s.protected(false, s.resourceCreate))
		worker.HandleFunc("GET /api/v1/orgs/{org}/"+kind+"/{resource}", s.protected(false, s.resourceDetail))
		worker.HandleFunc("PATCH /api/v1/orgs/{org}/"+kind+"/{resource}", s.protected(false, s.resourceUpdate))
		if kind == "models" {
			worker.HandleFunc("DELETE /api/v1/orgs/{org}/"+kind+"/{resource}", s.protected(false, s.resourceDelete))
		}
	}
}
