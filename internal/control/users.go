package control

import (
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/krun-dev/krun/internal/authorization"
	"github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/iam"
	"github.com/krun-dev/krun/internal/storage"
)

func (s *Server) users(st *State, p Principal, r *http.Request) (any, int, error) {
	if e := s.require(st, p, r, "system.user.read", systemTarget()); e != nil {
		return nil, 0, e
	}
	out, err := s.iam().Users(st)
	if err != nil {
		return nil, 0, err
	}
	return items(out)
}

func (s *Server) userUpdate(st *State, p Principal, r *http.Request) (any, int, error) {
	if e := s.require(st, p, r, "system.user.update", systemTarget()); e != nil {
		return nil, 0, e
	}
	if _, err := s.iam().User(st, r.PathValue("user")); err != nil {
		return nil, 0, err
	}
	var in iam.UserInput
	if e := body(r, &in); e != nil {
		return nil, 0, e
	}
	out, err := s.iam().UpdateUser(st, r.PathValue("user"), in)
	return out, 200, err
}

func (s *Server) inviteHandler(st *State, p Principal, r *http.Request) (any, int, error) {
	if e := s.require(st, p, r, "system.user.update", systemTarget()); e != nil {
		return nil, 0, e
	}
	var in iam.InvitationInput
	if e := body(r, &in); e != nil {
		return nil, 0, e
	}
	err := s.iam().Invite(st, in)
	return map[string]string{"status": "invited"}, 201, err
}

// Search is session-only. Never resolve a mutable directory name on a write.
func (s *Server) searchUsers(st *State, p Principal, r *http.Request) (any, int, error) {
	params := r.URL.Query()
	q := strings.TrimSpace(params.Get("q"))
	invite := params.Get("invite") == "true"
	if !utf8.ValidString(q) || utf8.RuneCountInString(q) < 2 || len(q) > 254 || strings.ContainsRune(q, 0) || (params.Has("invite") && !invite) {
		return nil, 0, domain.Invalid("INVALID_REQUEST", "Search requires at least two characters and at most 254 bytes")
	}
	query := storage.UserSearch{Text: q}
	switch {
	case r.PathValue("workspace") != "":
		t, err := s.requireWorkspace(st, p, r, "workspace.member.manage")
		if err != nil {
			return nil, 0, err
		}
		query.Organization, query.Workspace = t.Organization, t.ID
		query.AllowExternal = invite && !authorization.WorkspaceAdmission(st, t.Organization, t.ID).RequireOrgMembership
	case r.PathValue("org") != "":
		t, err := s.orgTarget(st, r)
		if err != nil {
			return nil, 0, err
		}
		action := "iam.grant"
		if invite {
			action = "member.manage"
		}
		if err := s.require(st, p, r, action, t); err != nil {
			return nil, 0, err
		}
		query.Organization = t.ID
		query.AllowExternal = invite
	default:
		if err := s.require(st, p, r, "system.user.read", systemTarget()); err != nil {
			return nil, 0, err
		}
		if invite {
			return nil, 0, domain.Invalid("INVALID_REQUEST", "System search does not accept invite")
		}
	}
	for _, provider := range s.providers {
		source := provider.Config.Source
		if authorization.SourceAllowed(st, domain.User{Source: source}, query.Organization) {
			query.Sources = append(query.Sources, source)
		}
	}
	matches, err := s.Store.SearchUsers(r.Context(), query)
	if err != nil {
		return nil, 0, err
	}
	return items(matches)
}
