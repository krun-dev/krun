package cfcompat

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/krun-dev/krun/internal/access"
	"github.com/krun-dev/krun/internal/authorization"
	appconfig "github.com/krun-dev/krun/internal/config"
	"github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/storage"
	workerapp "github.com/krun-dev/krun/internal/workers"
)

type cfAccessDestinationOverride struct {
	Behavior    string `json:"behavior"`
	PathPattern string `json:"path_pattern"`
}

type cfAccessDestination struct {
	Type      string                        `json:"type,omitempty"`
	URI       string                        `json:"uri,omitempty"`
	Overrides []cfAccessDestinationOverride `json:"overrides,omitempty"`
}

type cfAccessRuleEntry struct {
	Everyone *struct{} `json:"everyone,omitempty"`
	Email    *struct {
		Email string `json:"email"`
	} `json:"email,omitempty"`
	EmailDomain *struct {
		Domain string `json:"domain"`
	} `json:"email_domain,omitempty"`
	Group *struct {
		ID string `json:"id"`
	} `json:"group,omitempty"`
}

type cfAccessPolicyInput struct {
	Name     string              `json:"name,omitempty"`
	Decision string              `json:"decision,omitempty"`
	Include  []cfAccessRuleEntry `json:"include,omitempty"`
	Exclude  []cfAccessRuleEntry `json:"exclude,omitempty"`
}

type cfAccessAppInput struct {
	Name            string                `json:"name"`
	Type            string                `json:"type,omitempty"`
	Domain          string                `json:"domain,omitempty"`
	Environment     string                `json:"environment,omitempty"`
	SessionDuration string                `json:"session_duration,omitempty"`
	AllowedIDPs     []string              `json:"allowed_idps,omitempty"`
	Destinations    []cfAccessDestination `json:"destinations,omitempty"`
	Policies        []cfAccessPolicyInput `json:"policies,omitempty"`
	BypassPaths     []string              `json:"bypass_paths,omitempty"`
}

func cfAccessAppView(script domain.Resource, policy domain.AccessPolicy, hosts []string) map[string]any {
	primaryDomain := ""
	if len(hosts) > 0 {
		primaryDomain = hosts[0]
	}
	overrides := make([]cfAccessDestinationOverride, 0, len(policy.BypassPaths))
	for _, p := range policy.BypassPaths {
		overrides = append(overrides, cfAccessDestinationOverride{Behavior: "public", PathPattern: p})
	}
	destinations := make([]cfAccessDestination, 0, len(hosts))
	for _, h := range hosts {
		dest := cfAccessDestination{Type: "public", URI: h}
		if len(overrides) > 0 {
			dest.Overrides = overrides
		}
		destinations = append(destinations, dest)
	}
	include := []cfAccessRuleEntry{}
	exclude := []cfAccessRuleEntry{}
	if policy.Mode == "authenticated" {
		include = append(include, cfAccessRuleEntry{Everyone: &struct{}{}})
	} else {
		for _, r := range policy.Allow {
			if e, ok := toCFAccessRule(r); ok {
				include = append(include, e)
			}
		}
	}
	for _, r := range policy.Exclude {
		if e, ok := toCFAccessRule(r); ok {
			exclude = append(exclude, e)
		}
	}
	policies := []any{}
	if policy.Mode != "public" {
		policies = append(policies, map[string]any{
			"name":     script.Locator + " access",
			"decision": "allow",
			"include":  include,
			"exclude":  exclude,
		})
	}
	id := policy.Aud
	if id == "" {
		id = script.ID
	}
	return map[string]any{
		"id":                  id,
		"aud":                 policy.Aud,
		"name":                script.Locator,
		"type":                "self_hosted",
		"domain":              primaryDomain,
		"self_hosted_domains": hosts,
		"session_duration":    policy.SessionDuration,
		"allowed_idps":        policy.Providers,
		"destinations":        destinations,
		"policies":            policies,
	}
}

func toCFAccessRule(r domain.AccessRule) (cfAccessRuleEntry, bool) {
	switch r.Type {
	case "email":
		return cfAccessRuleEntry{Email: &struct {
			Email string `json:"email"`
		}{Email: r.Value}}, true
	case "email_domain":
		return cfAccessRuleEntry{EmailDomain: &struct {
			Domain string `json:"domain"`
		}{Domain: r.Value}}, true
	case "group":
		return cfAccessRuleEntry{Group: &struct {
			ID string `json:"id"`
		}{ID: r.Value}}, true
	default:
		return cfAccessRuleEntry{}, false
	}
}

func fromCFAccessRules(entries []cfAccessRuleEntry, defaultProvider string) ([]domain.AccessRule, bool, error) {
	rules := []domain.AccessRule{}
	everyone := false
	for _, e := range entries {
		switch {
		case e.Everyone != nil:
			everyone = true
		case e.Email != nil:
			rules = append(rules, domain.AccessRule{Type: "email", Provider: defaultProvider, Value: e.Email.Email})
		case e.EmailDomain != nil:
			rules = append(rules, domain.AccessRule{Type: "email_domain", Provider: defaultProvider, Value: e.EmailDomain.Domain})
		case e.Group != nil:
			rules = append(rules, domain.AccessRule{Type: "group", Provider: defaultProvider, Value: e.Group.ID})
		default:
			return nil, false, domain.Invalid("ACCESS_POLICY_INVALID", "Unsupported Cloudflare Access rule type")
		}
	}
	return rules, everyone, nil
}

func (s *Server) cfAccessApps(st *domain.State, p authorization.Principal, r *http.Request) (any, int, error) {
	if !s.Config.Access.Enabled {
		return nil, 0, domain.Unavailable("ACCESS_DISABLED", "Access is not configured")
	}
	scripts, _ := r.Context().Value(cfScriptsContext{}).([]domain.Resource)
	appID := r.PathValue("app_id")

	switch r.Method {
	case http.MethodGet:
		return s.cfAccessAppsGet(r.Context(), st, p, r, scripts, appID)
	case http.MethodPost:
		return s.cfAccessAppWrite(r.Context(), st, p, r, scripts, "")
	case http.MethodPut:
		return s.cfAccessAppWrite(r.Context(), st, p, r, scripts, appID)
	case http.MethodDelete:
		return s.cfAccessAppDelete(r.Context(), st, p, r, scripts, appID)
	default:
		return nil, 0, domain.NotFound()
	}
}

func (s *Server) cfAccessAppsGet(ctx context.Context, st *domain.State, p authorization.Principal, r *http.Request, scripts []domain.Resource, appID string) (any, int, error) {
	items := []any{}
	for _, script := range scripts {
		ref := workerapp.WorkerRef{Organization: script.Organization, Workspace: script.Workspace, Worker: script.ID, Environment: appconfig.WorkerBaseline}
		target, err := s.Application(r).WorkerTarget(st, ref, appconfig.WorkerBaseline, "worker.access.read", p)
		if err != nil {
			continue
		}
		policy, hosts, err := s.Store.AccessPolicy(ctx, target.ID, appconfig.WorkerBaseline)
		if err != nil {
			continue
		}
		if policy.Aud == "" {
			policy.IdentityDelivery = s.Config.Access.DefaultIdentityDelivery
			policy.SessionDuration = s.Config.Access.DefaultSessionDuration
		}
		if appID != "" {
			if policy.Aud == appID || script.ID == appID || script.Locator == appID {
				return cfAccessAppView(script, policy, hosts), 200, nil
			}
			continue
		}
		if policy.Mode != "public" {
			items = append(items, cfAccessAppView(script, policy, hosts))
		}
	}
	if appID != "" {
		return nil, 0, domain.NotFound()
	}
	return items, 200, nil
}

func (s *Server) resolveAccessAppScript(ctx context.Context, st *domain.State, p authorization.Principal, r *http.Request, scripts []domain.Resource, appID string, in cfAccessAppInput) (domain.Resource, string, domain.AccessPolicy, []string, error) {
	env := in.Environment
	if env == "" {
		env = appconfig.WorkerBaseline
	}
	if !appconfig.WorkerEnvValid(env) {
		return domain.Resource{}, "", domain.AccessPolicy{}, nil, domain.NotFound()
	}
	targetDomain := strings.ToLower(strings.TrimSpace(in.Domain))
	for _, script := range scripts {
		ref := workerapp.WorkerRef{Organization: script.Organization, Workspace: script.Workspace, Worker: script.ID, Environment: env}
		if _, err := s.Application(r).WorkerTarget(st, ref, env, "worker.access.read", p); err != nil {
			continue
		}
		policy, hosts, err := s.Store.AccessPolicy(ctx, script.ID, env)
		if err != nil {
			continue
		}
		if appID != "" {
			if policy.Aud == appID || script.ID == appID || script.Locator == appID {
				return script, env, policy, hosts, nil
			}
			continue
		}
		if in.Name != "" && (script.Locator == in.Name || script.ID == in.Name) {
			return script, env, policy, hosts, nil
		}
		if targetDomain != "" && slices.Contains(hosts, targetDomain) {
			return script, env, policy, hosts, nil
		}
	}
	return domain.Resource{}, "", domain.AccessPolicy{}, nil, domain.NotFound()
}

func (s *Server) cfAccessAppWrite(ctx context.Context, st *domain.State, p authorization.Principal, r *http.Request, scripts []domain.Resource, appID string) (any, int, error) {
	var in cfAccessAppInput
	if err := s.body(r, &in); err != nil {
		return nil, 0, err
	}
	if in.Type != "" && in.Type != "self_hosted" {
		return nil, 0, domain.Invalid("ACCESS_POLICY_INVALID", "Only self_hosted Access applications are supported")
	}
	script, env, current, _, err := s.resolveAccessAppScript(ctx, st, p, r, scripts, appID, in)
	if err != nil {
		return nil, 0, err
	}
	ref := workerapp.WorkerRef{Organization: script.Organization, Workspace: script.Workspace, Worker: script.ID, Environment: env}
	if _, err := s.Application(r).WorkerTarget(st, ref, env, "worker.access.manage", p); err != nil {
		return nil, 0, err
	}

	settings := current.AccessSettings
	if settings.PolicyVersion < 1 {
		settings.PolicyVersion = 1
	}
	if in.SessionDuration != "" {
		settings.SessionDuration = in.SessionDuration
	}
	if len(in.AllowedIDPs) > 0 {
		settings.Providers = in.AllowedIDPs
	} else if len(settings.Providers) == 0 {
		for _, prov := range s.Config.Access.Providers {
			settings.Providers = append(settings.Providers, prov.ID)
		}
	}
	defaultProvider := ""
	if len(settings.Providers) > 0 {
		defaultProvider = settings.Providers[0]
	}

	if in.Destinations != nil || in.BypassPaths != nil {
		bypasses := append([]string{}, in.BypassPaths...)
		for _, d := range in.Destinations {
			for _, o := range d.Overrides {
				if o.Behavior == "public" && o.PathPattern != "" && !slices.Contains(bypasses, o.PathPattern) {
					bypasses = append(bypasses, o.PathPattern)
				}
			}
		}
		settings.BypassPaths = bypasses
	}

	if in.Policies != nil {
		allow := []domain.AccessRule{}
		exclude := []domain.AccessRule{}
		everyone := false
		for _, pol := range in.Policies {
			if pol.Decision != "" && pol.Decision != "allow" {
				return nil, 0, domain.Invalid("ACCESS_POLICY_INVALID", "Only allow Access policies are supported")
			}
			inc, all, err := fromCFAccessRules(pol.Include, defaultProvider)
			if err != nil {
				return nil, 0, err
			}
			if all {
				everyone = true
			}
			allow = append(allow, inc...)
			exc, _, err := fromCFAccessRules(pol.Exclude, defaultProvider)
			if err != nil {
				return nil, 0, err
			}
			exclude = append(exclude, exc...)
		}
		if everyone || len(allow) == 0 && len(in.Policies) == 0 {
			settings.Mode = "authenticated"
			settings.Allow = []domain.AccessRule{}
		} else {
			settings.Mode = "restricted"
			settings.Allow = allow
		}
		settings.Exclude = exclude
	} else if settings.Mode == "" || settings.Mode == "public" {
		settings.Mode = "authenticated"
	}

	normalized, err := access.Normalize(s.Config.Access, settings)
	if err != nil {
		return nil, 0, err
	}
	if err := s.Store.ChangeAccess(ctx, script.ID, env, storage.AccessChange{Action: "update", Settings: normalized}); err != nil {
		return nil, 0, err
	}
	if s.InvalidateAccess != nil {
		s.InvalidateAccess(script.ID, env)
	}
	updated, hosts, err := s.Store.AccessPolicy(ctx, script.ID, env)
	if err != nil {
		return nil, 0, err
	}
	return cfAccessAppView(script, updated, hosts), 200, nil
}

func (s *Server) cfAccessAppDelete(ctx context.Context, st *domain.State, p authorization.Principal, r *http.Request, scripts []domain.Resource, appID string) (any, int, error) {
	script, env, current, _, err := s.resolveAccessAppScript(ctx, st, p, r, scripts, appID, cfAccessAppInput{})
	if err != nil {
		return nil, 0, err
	}
	ref := workerapp.WorkerRef{Organization: script.Organization, Workspace: script.Workspace, Worker: script.ID, Environment: env}
	if _, err := s.Application(r).WorkerTarget(st, ref, env, "worker.access.manage", p); err != nil {
		return nil, 0, err
	}
	settings := domain.AccessSettings{
		Mode:             "public",
		Providers:        []string{},
		Allow:            []domain.AccessRule{},
		Exclude:          []domain.AccessRule{},
		BypassPaths:      []string{},
		IdentityDelivery: current.IdentityDelivery,
		IdentityFields:   []string{},
		SessionDuration:  current.SessionDuration,
		PolicyVersion:    current.PolicyVersion,
	}
	if settings.PolicyVersion < 1 {
		settings.PolicyVersion = 1
	}
	normalized, err := access.Normalize(s.Config.Access, settings)
	if err != nil {
		return nil, 0, err
	}
	if err := s.Store.ChangeAccess(ctx, script.ID, env, storage.AccessChange{Action: "update", Settings: normalized}); err != nil {
		return nil, 0, err
	}
	if s.InvalidateAccess != nil {
		s.InvalidateAccess(script.ID, env)
	}
	id := current.Aud
	if id == "" {
		id = script.ID
	}
	return map[string]string{"id": id}, 200, nil
}
