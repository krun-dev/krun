package control

import (
	"net/http"

	"github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/iam"
)

func (s *Server) personalKeys(st *State, p Principal, r *http.Request) (any, int, error) {
	keys := []domain.APIKey{}
	for _, key := range st.Keys {
		if key.ScopeKind == "personal" && key.Owner == p.User.ID {
			keys = append(keys, key)
		}
	}
	return keyItems(keys)
}

func (s *Server) personalKeyCreate(st *State, p Principal, r *http.Request) (any, int, error) {
	var in iam.ScopedKeyInput
	if err := body(r, &in); err != nil {
		return nil, 0, err
	}
	out, err := s.iam().CreateScopedKey(st, p, "", in)
	if err == nil {
		s.audit(st, p, r, "apiKey.create", out.ID, true)
	}
	return out, 201, err
}

func (s *Server) personalKeyRevoke(st *State, p Principal, r *http.Request) (any, int, error) {
	key := st.Keys[r.PathValue("key")]
	if key.ScopeKind != "personal" || key.Owner != p.User.ID {
		return nil, 0, notFound()
	}
	err := s.iam().RevokeKey(st, Target{Kind: "api_key", ID: key.ID})
	if err == nil {
		s.audit(st, p, r, "apiKey.revoke", key.ID, true)
	}
	return nil, 204, err
}
