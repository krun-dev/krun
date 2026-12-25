package control

import (
	"net/http"
	"strings"
	"time"

	"github.com/krun-dev/krun/internal/access"
	"github.com/krun-dev/krun/internal/authorization"
	"github.com/krun-dev/krun/internal/config"
	"github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/securetoken"
	"github.com/krun-dev/krun/internal/storage"
)

type accessPolicyResponse struct {
	domain.AccessPolicy
	Enabled            bool                    `json:"enabled"`
	CanManage          bool                    `json:"can_manage"`
	Issuer             string                  `json:"issuer"`
	JWKSURL            string                  `json:"jwks_url"`
	Domains            []string                `json:"domains"`
	PrimaryDomains     []string                `json:"primary_domains"`
	FixedDomains       []string                `json:"fixed_domains"`
	AvailableProviders []string                `json:"available_providers"`
	AvailableRuleTypes []string                `json:"available_rule_types"`
	RuleTypes          []config.AccessRuleType `json:"rule_types"`
	MaxRules           int                     `json:"max_rules_per_policy"`
}

func (s *Server) workerAccess(action string) endpoint {
	return func(st *State, p Principal, r *http.Request) (any, int, error) {
		env := r.PathValue("environment")
		if !config.WorkerEnvValid(env) {
			return nil, 0, notFound()
		}
		permission := "worker.access.read"
		if r.Method != http.MethodGet {
			permission = "worker.access.manage"
		}
		target, err := s.workerTarget(st, r, env, permission, p)
		if err != nil {
			return nil, 0, err
		}
		// Writes return the resulting policy, including its membership rules.
		if permission == "worker.access.manage" {
			read, err := authorization.Authorize(st, p, "worker.access.read", target)
			if err != nil {
				return nil, 0, err
			}
			if !read.Allowed {
				return nil, 0, forbidden()
			}
		}
		if !s.Config.Access.Enabled {
			if action == "get" {
				return map[string]bool{"enabled": false}, 200, nil
			}
			return nil, 0, domain.Unavailable("ACCESS_DISABLED", "Access is not configured")
		}
		if env == config.WorkerBaseline {
			if _, exists := st.Workers.Workers[target.ID].Environments[env]; !exists {
				return nil, 0, domain.Conflict("ACCESS_ENVIRONMENT_NOT_READY", "Select a network profile before configuring access")
			}
		}
		if action != "get" {
			change, secret, err := s.decodeAccessChange(action, r)
			if err != nil {
				return nil, 0, err
			}
			if err = s.Store.ChangeAccess(r.Context(), target.ID, env, change); err != nil {
				return nil, 0, err
			}
			s.runtimeResources().Invalidate(domain.ResourceRef{Kind: "access_policy", ID: target.ID + "/" + env})
			if secret != "" {
				return struct {
					domain.AccessServiceToken
					Secret string `json:"client_secret"`
				}{change.Token, secret}, 201, nil
			}
		}
		return s.accessResponse(st, p, r, target)
	}
}

func (s *Server) decodeAccessChange(action string, r *http.Request) (storage.AccessChange, string, error) {
	c := storage.AccessChange{Action: action}
	switch action {
	case "update":
		// Accept read-only fields echoed back from GET .../access so older CLIs and
		// get->edit->set workflows stay compatible when new read-only fields are added,
		// while still rejecting unknown fields via strict JSON decoding.
		var in accessPolicyResponse
		if err := body(r, &in); err != nil {
			return c, "", err
		}
		settings, err := access.Normalize(s.Config.Access, in.AccessSettings)
		c.Settings = settings
		return c, "", err
	case "revoke":
		var in struct {
			Mode string `json:"mode"`
		}
		if err := body(r, &in); err != nil {
			return c, "", err
		}
		if in.Mode != "revoke" && in.Mode != "reauthenticate" {
			return c, "", domain.Invalid("ACCESS_REVOKE_INVALID", "Expected revoke or reauthenticate")
		}
		c.Action = in.Mode
	case "token.create":
		var in struct {
			Name      string    `json:"name"`
			ExpiresAt time.Time `json:"expires_at"`
		}
		if err := body(r, &in); err != nil {
			return c, "", err
		}
		name := strings.TrimSpace(in.Name)
		if name == "" || len(name) > 128 || strings.ContainsAny(name, "\r\n\x00") || !in.ExpiresAt.After(time.Now()) {
			return c, "", domain.Invalid("ACCESS_TOKEN_INVALID", "Expected a name and a future expiration time")
		}
		secret := securetoken.Random()
		c.Token = domain.AccessServiceToken{Name: name, ExpiresAt: in.ExpiresAt.UTC(), ClientID: securetoken.NewID("svc"), SecretHash: securetoken.Digest(secret)}
		return c, secret, nil
	case "token.revoke":
		c.Token.ClientID = r.PathValue("client_id")
	default:
		return c, "", notFound()
	}
	return c, "", nil
}

func (s *Server) accessResponse(st *State, p Principal, r *http.Request, t Target) (any, int, error) {
	cfg := s.Config.Access
	policy, domains, err := s.Store.AccessPolicyDetail(r.Context(), t.ID, t.Environment)
	if err != nil {
		return nil, 0, err
	}
	if policy.Aud == "" {
		policy.IdentityDelivery = cfg.DefaultIdentityDelivery
		policy.SessionDuration = cfg.DefaultSessionDuration
	}
	decision, err := authorization.Authorize(st, p, "worker.access.manage", t)
	if err != nil {
		return nil, 0, err
	}
	out := accessPolicyResponse{
		AccessPolicy: policy, Enabled: true, CanManage: decision.Allowed,
		Domains: domains.All(), PrimaryDomains: domains.Primary, FixedDomains: domains.Fixed,
		Issuer: cfg.PublicURL, JWKSURL: cfg.PublicURL + "/cdn-cgi/access/certs", RuleTypes: cfg.RuleTypes,
		MaxRules: cfg.MaxRulesPerPolicy, AvailableRuleTypes: []string{}, AvailableProviders: []string{},
	}
	for _, rule := range cfg.RuleTypes {
		out.AvailableRuleTypes = append(out.AvailableRuleTypes, rule.Type)
	}
	for _, provider := range cfg.Providers {
		out.AvailableProviders = append(out.AvailableProviders, provider.ID)
	}
	return out, 200, nil
}

// Static URLs carry a digest but no environment. A single protected environment
// therefore closes this alternate entry point for the entire Worker.
func (s *Server) workerAccessStatic(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.workerRuntimeServingPool(r); !ok || !s.Config.Access.Enabled {
		s.writeError(w, r, forbidden())
		return
	}
	var in struct{ Host, Path, Organization, Service, Digest string }
	if err := bodyWithLimit(r, &in, 8192); err != nil {
		s.writeError(w, r, err)
		return
	}
	if in.Service == "" || in.Organization == "" || strings.ContainsAny(in.Organization+in.Service, "/\\") ||
		len(in.Digest) != 64 || strings.Trim(in.Digest, "0123456789abcdef") != "" ||
		!strings.HasPrefix(in.Path, "/"+in.Organization+"/"+in.Service+"/"+in.Digest+"/") {
		s.writeError(w, r, forbidden())
		return
	}
	allowed, err := s.Store.StaticAccessAllowed(r.Context(), in.Organization, in.Service)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	s.json(w, 200, map[string]bool{"allowed": allowed})
}
