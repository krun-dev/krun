package control

import (
	"net/http"
	"time"

	"github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/iam"
)

func (s *Server) scopedKeyRoutes(m *recordingMux, workspace string) {
	none := m.scoped(scopeNone)
	base := workspace + "/api-keys"
	none.HandleFunc("GET "+base, s.protected(true, s.workspaceKeyList))
	none.HandleFunc("POST "+base, s.protected(true, s.workspaceKeyCreate))
	for _, route := range []string{base, "/api/v1/me/api-keys"} {
		none.HandleFunc("GET "+route+"/{key}", s.protected(true, s.scopedKeyDetail))
		none.HandleFunc("PATCH "+route+"/{key}", s.protected(true, s.scopedKeyUpdate))
		none.HandleFunc("POST "+route+"/{key}/rotations", s.protected(true, s.scopedKeyRotate))
	}
	none.HandleFunc("POST "+base+"/{key}/policy-replacements", s.protected(true, s.scopedKeyReplace))
	none.HandleFunc("DELETE "+base+"/{key}", s.protected(true, s.workspaceKeyRevoke))
}

func (s *Server) workspaceKeyList(st *State, p Principal, r *http.Request) (any, int, error) {
	t, err := s.requireWorkspace(st, p, r, "workspace.token.manage")
	if err != nil {
		return nil, 0, err
	}
	keys := []domain.APIKey{}
	for _, key := range st.Keys {
		if key.ScopeKind == "workspace" && key.Workspace == t.ID {
			keys = append(keys, key)
		}
	}
	return keyItems(keys)
}

func (s *Server) workspaceKeyCreate(st *State, p Principal, r *http.Request) (any, int, error) {
	t, err := s.requireWorkspace(st, p, r, "workspace.token.manage")
	if err != nil {
		return nil, 0, err
	}
	var in iam.ScopedKeyInput
	if err := body(r, &in); err != nil {
		return nil, 0, err
	}
	out, err := s.iam().CreateScopedKey(st, p, t.ID, in)
	return out, 201, err
}

func (s *Server) getScopedKey(st *State, p Principal, r *http.Request) (domain.APIKey, error) {
	key := st.Keys[r.PathValue("key")]
	if r.PathValue("workspace") == "" {
		if key.ScopeKind != "personal" || key.Owner != p.User.ID {
			return domain.APIKey{}, notFound()
		}
		return key, nil
	}
	t, err := s.requireWorkspace(st, p, r, "workspace.token.manage")
	if err != nil {
		return domain.APIKey{}, err
	}
	if key.ScopeKind != "workspace" || key.Workspace != t.ID {
		return domain.APIKey{}, notFound()
	}
	return key, nil
}

func (s *Server) scopedKeyDetail(st *State, p Principal, r *http.Request) (any, int, error) {
	key, err := s.getScopedKey(st, p, r)
	return key, 200, err
}

type scopedKeyUpdateInput struct {
	Name           string         `json:"name,omitempty"`
	Revision       int            `json:"expected_revision"`
	Policy         *domain.Policy `json:"policy,omitempty"`
	OverlapSeconds int            `json:"overlap_seconds,omitempty"`
}

func (s *Server) scopedKeyUpdate(st *State, p Principal, r *http.Request) (any, int, error) {
	key, err := s.getScopedKey(st, p, r)
	if err != nil {
		return nil, 0, err
	}
	var in scopedKeyUpdateInput
	if err := body(r, &in); err != nil {
		return nil, 0, err
	}
	if in.OverlapSeconds != 0 {
		return nil, 0, domain.Invalid("INVALID_REQUEST", "overlap_seconds is only available for rotations")
	}
	out, err := s.iam().NarrowScopedKey(st, p, key, in.Name, in.Revision, in.Policy)
	if err == nil {
		s.audit(st, p, r, "apiKey.update", key.ID, true)
	}
	return out, 200, err
}

func (s *Server) scopedKeyRotate(st *State, p Principal, r *http.Request) (any, int, error) {
	return s.changeScopedKeySecret(st, p, r, false)
}

func (s *Server) scopedKeyReplace(st *State, p Principal, r *http.Request) (any, int, error) {
	return s.changeScopedKeySecret(st, p, r, true)
}

func (s *Server) changeScopedKeySecret(st *State, p Principal, r *http.Request, replace bool) (any, int, error) {
	key, err := s.getScopedKey(st, p, r)
	if err != nil {
		return nil, 0, err
	}
	var in scopedKeyUpdateInput
	if err := body(r, &in); err != nil {
		return nil, 0, err
	}
	if replace != (in.Policy != nil) || in.Name != "" {
		return nil, 0, domain.Invalid("INVALID_REQUEST", "Supply expected_revision and a policy only for policy replacement")
	}
	if in.OverlapSeconds < 0 || in.OverlapSeconds > 900 {
		return nil, 0, domain.Invalid("INVALID_REQUEST", "Rotation overlap must be between 0 and 900 seconds")
	}
	out, err := s.iam().RotateScopedKey(st, p, key, in.Revision, in.Policy, time.Duration(in.OverlapSeconds)*time.Second)
	if err == nil {
		s.audit(st, p, r, "apiKey.rotate", key.ID, true)
	}
	return out, 200, err
}

func (s *Server) workspaceKeyRevoke(st *State, p Principal, r *http.Request) (any, int, error) {
	key, err := s.getScopedKey(st, p, r)
	if err != nil {
		return nil, 0, err
	}
	if key.Revoked {
		return nil, 204, nil
	}
	err = s.iam().RevokeKey(st, Target{Kind: "api_key", ID: key.ID})
	return nil, 204, err
}
