package control

import (
	"net/http"
	"slices"
	"strings"

	"github.com/krun-dev/krun/internal/authorization"
	"github.com/krun-dev/krun/internal/domain"
)

func (s *Server) workspaceDirectoryRoutes(m *recordingMux, workspace string) {
	none := m.scoped(scopeNone)
	none.HandleFunc("PUT /api/v1/system/directory-mappings", s.protected(true, s.bindDirectoryEntity))
	none.HandleFunc("GET /api/v1/system/directory-mappings", s.protected(true, s.listDirectoryMappings))
	none.HandleFunc("POST /api/v1/system/directory-mappings/batch", s.protected(true, s.bindDirectoryBatch))
	for _, base := range []string{"/api/v1/orgs/{org}", workspace} {
		none.HandleFunc("PUT "+base+"/access-blocks/{user}", s.protected(true, s.setAccessBlock))
		none.HandleFunc("DELETE "+base+"/access-blocks/{user}", s.protected(true, s.setAccessBlock))
	}
}

func (s *Server) bindDirectoryEntity(st *State, p Principal, r *http.Request) (any, int, error) {
	if err := s.require(st, p, r, "system.configure", systemTarget()); err != nil {
		return nil, 0, err
	}
	var in domain.DirectoryMapping
	if err := body(r, &in); err != nil {
		return nil, 0, err
	}
	out, err := s.iam().BindDirectoryEntity(st, in)
	if err == nil {
		s.audit(st, p, r, "directory.mapping.bind", out.TargetID, true)
	}
	return out, 200, err
}

func (s *Server) listDirectoryMappings(st *State, p Principal, r *http.Request) (any, int, error) {
	if err := s.require(st, p, r, "system.configure", systemTarget()); err != nil {
		return nil, 0, err
	}
	results := []domain.DirectoryMapping{}
	namespace := r.URL.Query().Get("namespace")
	for _, m := range st.DirectoryMappings {
		if namespace == "" || namespace == m.Namespace {
			results = append(results, m)
		}
	}
	slices.SortFunc(results, func(a, b domain.DirectoryMapping) int {
		return strings.Compare(domain.DirectoryKey(a.Namespace, a.Kind, a.ExternalID), domain.DirectoryKey(b.Namespace, b.Kind, b.ExternalID))
	})
	return items(results)
}

func (s *Server) bindDirectoryBatch(st *State, p Principal, r *http.Request) (any, int, error) {
	if err := s.require(st, p, r, "system.configure", systemTarget()); err != nil {
		return nil, 0, err
	}
	var in struct {
		Mappings []domain.DirectoryMapping `json:"mappings"`
	}
	if err := body(r, &in); err != nil {
		return nil, 0, err
	}
	if len(in.Mappings) == 0 || len(in.Mappings) > 100 {
		return nil, 0, domain.Invalid("INVALID_REQUEST", "Supply 1 to 100 directory mappings")
	}
	results := make([]domain.DirectoryMapping, 0, len(in.Mappings))
	seen := make(map[string]bool, len(in.Mappings))
	for _, m := range in.Mappings {
		key := domain.DirectoryKey(m.Namespace, m.Kind, m.ExternalID)
		if seen[key] {
			return nil, 0, domain.Invalid("INVALID_REQUEST", "Duplicate directory mapping")
		}
		seen[key] = true
		out, err := s.iam().BindDirectoryEntity(st, m)
		if err != nil {
			return nil, 0, err
		}
		results = append(results, out)
		s.audit(st, p, r, "directory.mapping.bind", out.TargetID, true)
	}
	return items(results)
}

func (s *Server) setAccessBlock(st *State, p Principal, r *http.Request) (any, int, error) {
	t, err := s.resourceContainer(st, r)
	if err != nil {
		return nil, 0, err
	}
	action := "member.manage"
	if t.Kind == "workspace" {
		action = "workspace.member.manage"
	}
	if err = s.require(st, p, r, action, t); err != nil {
		return nil, 0, err
	}
	user := r.PathValue("user")
	if r.Method == http.MethodPut {
		if authorization.IsAdmin(st, st.Users[user], t.Organization) {
			return nil, 0, forbidden()
		}
		if t.Kind == "workspace" && !authorization.IsAdmin(st, p.User, t.Organization) {
			d, err := authorization.Authorize(st, Principal{User: st.Users[user]}, "workspace.member.manage", t)
			if err != nil {
				return nil, 0, err
			}
			if d.Allowed {
				return nil, 0, forbidden()
			}
		}
	}
	err = s.iam().SetAccessBlock(st, t.Kind, t.ID, user, r.Method == http.MethodPut)
	return nil, 204, err
}
