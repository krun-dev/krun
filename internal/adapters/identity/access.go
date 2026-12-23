package identity

import (
	"encoding/json"
	"errors"
	"strings"
	"unicode"

	appconfig "github.com/krun-dev/krun/internal/config"
	"github.com/krun-dev/krun/internal/domain"
)

// ForAccess reuses discovery, the upstream client and PKCE implementation.
// Copy the OAuth configuration so console logins retain their registered callback.
func (p *Provider) ForAccess(mapping appconfig.AccessProvider, callback string) *Provider {
	visitor := *p
	oauth := *p.Oauth
	oauth.RedirectURL = callback
	visitor.Oauth = &oauth
	visitor.visitor = &mapping
	return &visitor
}

func (p *Provider) visitorIdentity(id Identity, data, groupData any) (Identity, error) {
	cfg := p.visitor
	id.Visitor = &domain.VisitorClaims{Groups: []string{}}
	if p.Oidc != nil {
		if v, _ := Lookup(data, "auth_time"); v != nil {
			if number, ok := v.(json.Number); ok {
				id.Visitor.AuthTime, _ = number.Int64()
			}
		}
	} else if cfg.EmailVerifiedClaim != "" {
		verified, _ := Lookup(data, cfg.EmailVerifiedClaim)
		id.EmailVerified, _ = verified.(bool)
	}
	if cfg.UserIDClaim != "" {
		userID, err := Mapped(data, cfg.UserIDClaim, true)
		if err != nil || strings.TrimSpace(userID) == "" {
			return Identity{}, errors.New("missing visitor identifier")
		}
		id.ExternalID = strings.TrimSpace(userID)
	}
	for _, s := range []string{id.ExternalID, id.Subject, id.Email, id.Name} {
		if len(s) > 512 || strings.IndexFunc(s, unicode.IsControl) >= 0 {
			return Identity{}, errors.New("invalid visitor identity")
		}
	}
	seen := map[string]bool{}
	for _, claim := range cfg.GroupsClaims {
		raw, err := Lookup(groupData, claim)
		if err != nil {
			if cfg.GroupsSource == "userinfo" {
				return Identity{}, errors.New("missing UserInfo groups claim")
			}
			continue
		}
		var values []any
		switch v := raw.(type) {
		case string:
			values = []any{v}
		case []any:
			values = v
		default:
			return Identity{}, errors.New("invalid visitor groups claim")
		}
		for _, item := range values {
			value, ok := item.(string)
			if !ok || value == "" || len(value) > 2048 || strings.IndexFunc(value, unicode.IsControl) >= 0 {
				return Identity{}, errors.New("invalid visitor group")
			}
			if !seen[value] {
				seen[value] = true
				id.Visitor.Groups = append(id.Visitor.Groups, value)
			}
		}
	}
	return id, nil
}
