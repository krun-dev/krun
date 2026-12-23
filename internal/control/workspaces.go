package control

import (
	"net/http"
	"slices"
	"strings"

	"github.com/krun-dev/krun/internal/authorization"
	"github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/iam"
)

func (s *Server) workspaceRoutes(m *recordingMux) {
	const collection = "/api/v1/orgs/{org}/workspaces"
	const workspace = collection + "/{workspace}"
	s.scopedKeyRoutes(m, workspace)
	s.workspaceDirectoryRoutes(m, workspace)
	s.workspaceTransferRoutes(m)
	m.useScope(scopeWorkspaceDiscovery)
	m.HandleFunc("GET /api/v1/me/workspaces", s.protected(false, s.workspaceList))
	m.useScope(scopeActor)
	m.HandleFunc("GET /api/v1/me/api-keys", s.protected(true, s.personalKeys))
	m.HandleFunc("POST /api/v1/me/api-keys", s.protected(true, s.personalKeyCreate))
	m.HandleFunc("DELETE /api/v1/me/api-keys/{key}", s.protected(true, s.personalKeyRevoke))
	m.useScope(scopeNone)
	m.HandleFunc("POST "+collection, s.protected(true, s.workspaceCreate))
	m.HandleFunc("PATCH "+workspace, s.protected(true, s.workspaceUpdate))
	m.HandleFunc("POST "+workspace+"/invitations", s.protected(true, s.workspaceInvite))
	m.HandleFunc("POST "+workspace+"/invitations/{invitation}/accept", s.protected(true, s.workspaceAccept))
	m.HandleFunc("DELETE "+workspace+"/members/{user}", s.protected(true, s.workspaceRemove))
	m.useScope(scopeWorkspaceDirectory)
	m.HandleFunc("GET "+workspace+"/members", s.protected(true, s.workspaceMembers))
	m.HandleFunc("GET "+workspace+"/invitations", s.protected(true, s.workspaceInvitations))
	m.useScope(scopeOrganization)
	m.HandleFunc("GET "+workspace, s.protected(false, s.workspaceDetail))
	m.HandleFunc("GET "+workspace+"/permissions", s.protected(false, s.workspacePermissions))
	for _, kind := range []string{"workers", "models"} {
		base := workspace + "/" + kind
		m.useScope(scopeOrganization)
		if kind == "workers" {
			m.useScope(scopeWorkerSummary)
			m.HandleFunc("GET "+base, s.protectedWorkersWithBodyLimit(false, apiJSONBodyMax, s.workerList))
			m.useScope(scopeOrganization)
		} else {
			m.HandleFunc("GET "+base, s.protected(false, s.resourceList))
		}
		m.HandleFunc("GET "+base+"/{resource}", s.protected(false, s.resourceDetail))
		m.useScope(scopeNone)
		m.HandleFunc("POST "+base, s.protected(false, s.resourceCreate))
		m.HandleFunc("PATCH "+base+"/{resource}", s.protected(false, s.resourceUpdate))
		if kind == "models" {
			m.HandleFunc("DELETE "+base+"/{resource}", s.protected(false, s.resourceDelete))
		}
	}
}

func (s *Server) workspaceMembers(st *State, p Principal, r *http.Request) (any, int, error) {
	t, err := s.requireWorkspace(st, p, r, "workspace.member.manage")
	if err != nil {
		return nil, 0, err
	}
	out := []domain.WorkspaceMember{}
	for _, m := range st.WorkspaceMembers {
		if m.Workspace == t.ID {
			out = append(out, m)
		}
	}
	slices.SortFunc(out, func(a, b domain.WorkspaceMember) int { return strings.Compare(a.User, b.User) })
	return items(out)
}

func (s *Server) workspaceInvitations(st *State, p Principal, r *http.Request) (any, int, error) {
	t, err := s.requireWorkspace(st, p, r, "workspace.member.manage")
	if err != nil {
		return nil, 0, err
	}
	out := []domain.WorkspaceInvitation{}
	for _, in := range st.WorkspaceInvitations {
		if in.Workspace == t.ID && now().Before(in.Expires) {
			out = append(out, in)
		}
	}
	slices.SortFunc(out, func(a, b domain.WorkspaceInvitation) int { return strings.Compare(a.ID, b.ID) })
	return items(out)
}

func (s *Server) workspaceTarget(st *State, r *http.Request) (Target, error) {
	t, err := resolve(st, "workspace", r.PathValue("workspace"), "global")
	if err != nil || t.Organization != r.PathValue("org") {
		return t, notFound()
	}
	return t, nil
}

func (s *Server) resourceContainer(st *State, r *http.Request) (Target, error) {
	if r.PathValue("workspace") != "" {
		return s.workspaceTarget(st, r)
	}
	return s.orgTarget(st, r)
}

func (s *Server) workspaceList(st *State, p Principal, r *http.Request) (any, int, error) {
	query := r.URL.Query()
	catalog := p
	if query.Get("view") == "mine" {
		catalog = authorization.ForPersonalCatalog(st, p)
	}
	values, err := s.iam().VisibleWorkspaces(st, catalog)
	if err != nil {
		return nil, 0, err
	}
	type summary struct {
		domain.Workspace
		OrganizationName string `json:"organization_name"`
		ManageMembers    bool   `json:"manage_members"`
	}
	out := make([]summary, 0, len(values))
	organization := query.Get("organization_id")
	for _, w := range values {
		if organization != "" && w.Organization != organization {
			continue
		}
		t, err := resolve(st, "workspace", w.ID, "global")
		if err != nil {
			continue
		}
		d, err := authorization.Authorize(st, p, "workspace.member.manage", t)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, summary{Workspace: w, OrganizationName: st.Organizations[w.Organization].Name, ManageMembers: d.Allowed && p.Key == nil})
	}
	return items(out)
}

func (s *Server) workspaceDetail(st *State, p Principal, r *http.Request) (any, int, error) {
	t, err := s.requireWorkspace(st, p, r, "workspace.read")
	if err != nil {
		return nil, 0, err
	}
	return st.Workspaces[t.ID], 200, nil
}

func (s *Server) workspacePermissions(st *State, p Principal, r *http.Request) (any, int, error) {
	target, err := s.requireWorkspace(st, p, r, "workspace.read")
	if err != nil {
		return nil, 0, err
	}
	actions := map[string]bool{}
	for _, action := range []string{
		"worker.list", "worker.create", "worker.hostname.read", "model.list",
		"storage.bucket.create", "storage.bucket.update", "storage.object.read", "storage.object.write", "storage.object.delete",
	} {
		decision, err := authorization.Authorize(st, p, action, target)
		if err != nil {
			return nil, 0, err
		}
		actions[action] = decision.Allowed
	}
	return map[string]any{"workspace_id": target.ID, "actions": actions}, http.StatusOK, nil
}

func (s *Server) workspaceCreate(st *State, p Principal, r *http.Request) (any, int, error) {
	t, err := s.orgTarget(st, r)
	if err != nil {
		return nil, 0, err
	}
	if err := s.require(st, p, r, "workspace.create", t); err != nil {
		return nil, 0, err
	}
	var in struct {
		Name string `json:"name"`
	}
	if err := body(r, &in); err != nil {
		return nil, 0, err
	}
	value, err := s.iam().CreateWorkspace(st, t.ID, in.Name)
	return value, 201, err
}

func (s *Server) workspaceInvite(st *State, p Principal, r *http.Request) (any, int, error) {
	t, err := s.requireWorkspace(st, p, r, "workspace.member.manage")
	if err != nil {
		return nil, 0, err
	}
	var in iam.WorkspaceInviteInput
	if err := body(r, &in); err != nil {
		return nil, 0, err
	}
	value, err := s.iam().InviteWorkspaceMember(st, t, p.User, in, now())
	return value, 201, err
}

func (s *Server) workspaceAccept(st *State, p Principal, r *http.Request) (any, int, error) {
	t, err := s.workspaceTarget(st, r)
	if err != nil {
		return nil, 0, err
	}
	member, err := s.iam().AcceptWorkspaceInvitation(st, t, p.User, r.PathValue("invitation"), now())
	if err == nil {
		s.audit(st, p, r, "workspace.invitation.accept", t.ID, true)
	}
	return member, 201, err
}

func (s *Server) workspaceRemove(st *State, p Principal, r *http.Request) (any, int, error) {
	t, err := s.requireWorkspace(st, p, r, "workspace.member.manage")
	if err != nil {
		return nil, 0, err
	}
	err = s.iam().RemoveWorkspaceMember(st, t, p.User, r.PathValue("user"))
	return nil, 204, err
}

func (s *Server) requireWorkspace(st *State, p Principal, r *http.Request, action string) (Target, error) {
	t, err := s.workspaceTarget(st, r)
	if err != nil {
		return t, err
	}
	if err := s.require(st, p, r, action, t); err != nil {
		if isProblem(err, "PERMISSION_DENIED") && action == "workspace.read" {
			return t, notFound()
		}
		return t, err
	}
	return t, nil
}

func (s *Server) workspaceUpdate(st *State, p Principal, r *http.Request) (any, int, error) {
	t, err := s.requireWorkspace(st, p, r, "workspace.update")
	if err != nil {
		return nil, 0, err
	}
	var in struct {
		Expected  int               `json:"expected_revision"`
		Name      string            `json:"name,omitempty"`
		Admission *domain.Admission `json:"admission,omitempty"`
	}
	if err = body(r, &in); err != nil {
		return nil, 0, err
	}
	w, err := s.iam().UpdateWorkspace(st, t.ID, in.Expected, in.Name, in.Admission)
	return w, 200, err
}
