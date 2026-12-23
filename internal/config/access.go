package config

import (
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/krun-dev/krun/internal/securetoken"
)

type AccessConfig struct {
	Enabled                 bool             `json:"enabled"`
	PublicURL               string           `json:"public_url"`
	SigningKey              string           `json:"signing_key"`
	Providers               []AccessProvider `json:"providers"`
	RuleTypes               []AccessRuleType `json:"rule_types"`
	MaxRulesPerPolicy       int              `json:"max_rules_per_policy"`
	CenterSessionTTL        string           `json:"center_session_ttl"`
	DefaultSessionDuration  string           `json:"default_session_duration"`
	DefaultIdentityDelivery string           `json:"default_identity_delivery"`
	AssertionTTL            string           `json:"assertion_ttl"`
	HandoffTTL              string           `json:"handoff_ttl"`

	key   *rsa.PrivateKey
	keyID string
	jwks  []byte
}

type AccessRuleType struct {
	Type        string `json:"type"`
	Label       string `json:"label,omitempty"`
	Placeholder string `json:"placeholder,omitempty"`
}

type AccessProvider struct {
	ID                 string   `json:"id"`
	ProviderRef        string   `json:"provider_ref"`
	UserIDClaim        string   `json:"user_id_claim,omitempty"`
	GroupsClaims       []string `json:"groups_claims,omitempty"`
	GroupMatch         string   `json:"group_match,omitempty"`
	EmailVerifiedClaim string   `json:"email_verified_claim,omitempty"`
}

func (a AccessConfig) JWKS() []byte { return slices.Clone(a.jwks) }

func (a AccessConfig) SigningMaterial() (*rsa.PrivateKey, string) {
	return a.key, a.keyID
}

func (c *Config) validateAccess() error {
	a := &c.Access
	if !a.Enabled {
		return nil
	}
	if c.Workers == nil {
		return errors.New("access requires Workers")
	}
	a.PublicURL = strings.TrimSuffix(a.PublicURL, "/")
	origin, err := url.Parse(a.PublicURL)
	if err != nil || origin.Scheme != "https" || origin.Hostname() == "" || origin.User != nil ||
		origin.Host != origin.Hostname() || strings.HasSuffix(origin.Host, ".") || a.PublicURL != "https://"+origin.Host {
		return errors.New("access.public_url must be an HTTPS origin with a dedicated hostname")
	}
	for _, base := range []string{c.PublicURL, c.accessRedirectURL()} {
		other, _ := url.Parse(base)
		if strings.EqualFold(strings.TrimSuffix(other.Hostname(), "."), origin.Hostname()) {
			return errors.New("access.public_url must not use a console hostname")
		}
	}
	for _, d := range c.Workers.Domains {
		host := strings.ToLower(origin.Hostname())
		if host == d.StaticDomain || host == d.Domain || strings.HasSuffix(host, "."+d.Domain) && !slices.Contains(d.ReservedHosts, host) {
			return errors.New("reserve the access.public_url host in Workers domains")
		}
	}
	if a.MaxRulesPerPolicy == 0 {
		a.MaxRulesPerPolicy = 200
	}
	if a.MaxRulesPerPolicy < 1 || a.MaxRulesPerPolicy > 10000 {
		return errors.New("access.max_rules_per_policy must be between 1 and 10000")
	}
	if a.DefaultIdentityDelivery == "" {
		a.DefaultIdentityDelivery = "headers"
	}
	if !slices.Contains([]string{"headers", "none", "signed_jwt"}, a.DefaultIdentityDelivery) {
		return errors.New("invalid access.default_identity_delivery")
	}
	for _, item := range []struct {
		name     string
		value    *string
		fallback string
		max      time.Duration
	}{
		{"center_session_ttl", &a.CenterSessionTTL, "24h", 30 * 24 * time.Hour},
		{"default_session_duration", &a.DefaultSessionDuration, "24h", 30 * 24 * time.Hour},
		{"assertion_ttl", &a.AssertionTTL, "5m", 5 * time.Minute},
		{"handoff_ttl", &a.HandoffTTL, "60s", time.Minute},
	} {
		if *item.value == "" {
			*item.value = item.fallback
		}
		d, err := time.ParseDuration(*item.value)
		if err != nil || d < time.Second || d%time.Second != 0 || d > item.max {
			return fmt.Errorf("access.%s requires a whole number of seconds between 1s and %s", item.name, item.max)
		}
	}
	if err := a.validateProviders(c.Providers); err != nil {
		return err
	}
	return a.loadKey()
}

func (c Config) accessRedirectURL() string {
	if c.DomainRedirect == nil {
		return ""
	}
	return c.DomainRedirect.TargetURL
}

func (a *AccessConfig) validateProviders(available []ProviderConfig) error {
	if len(a.Providers) == 0 {
		return errors.New("access.providers must not be empty")
	}
	byID := map[string]ProviderConfig{}
	for _, p := range available {
		if p.IsEnabled() && p.Type != "dev" && p.Type != "email" {
			byID[p.ID] = p
		}
	}
	seen := map[string]bool{}
	supports := map[string]bool{"subject": true}
	for i := range a.Providers {
		p := &a.Providers[i]
		source, ok := byID[p.ProviderRef]
		if !Slug.MatchString(p.ID) || seen[p.ID] || !ok {
			return errors.New("access.providers require unique IDs and enabled OIDC or OAuth2 provider_ref")
		}
		seen[p.ID] = true
		if p.GroupMatch == "" {
			p.GroupMatch = "exact"
		}
		if p.GroupMatch != "exact" && p.GroupMatch != "path_prefix" {
			return errors.New("access group_match must be exact or path_prefix")
		}
		if p.UserIDClaim == "" {
			p.UserIDClaim = source.OIDCUserIDClaim
		}
		if source.Type == "oidc" && p.EmailVerifiedClaim != "" {
			return errors.New("OIDC Access providers always use email_verified")
		}
		for _, claim := range append([]string{p.UserIDClaim, p.EmailVerifiedClaim}, p.GroupsClaims...) {
			if claim == "" {
				continue
			}
			for _, part := range strings.Split(claim, ".") {
				if !claimName.MatchString(part) {
					return errors.New("invalid access claim path")
				}
			}
		}
		if slices.Contains(p.GroupsClaims, "") {
			return errors.New("empty access groups_claims entry")
		}
		supports["group"] = supports["group"] || len(p.GroupsClaims) > 0
		supports["user"] = supports["user"] || p.UserIDClaim != ""
		supports["email"] = supports["email"] || source.Type == "oidc" || p.EmailVerifiedClaim != "" && source.EmailPath != ""
	}
	supports["email_domain"] = supports["email"]
	if a.RuleTypes == nil {
		for _, name := range []string{"email", "email_domain", "user", "group"} {
			if supports[name] {
				a.RuleTypes = append(a.RuleTypes, AccessRuleType{Type: name})
			}
		}
		if len(a.RuleTypes) == 0 {
			a.RuleTypes = []AccessRuleType{{Type: "subject"}}
		}
	}
	for _, rule := range a.RuleTypes {
		if !supports[rule.Type] {
			return fmt.Errorf("unsupported or duplicate access rule type %q", rule.Type)
		}
		delete(supports, rule.Type)
	}
	return nil
}

func (a *AccessConfig) loadKey() error {
	block, rest := pem.Decode([]byte(a.SigningKey))
	if block == nil || len(strings.TrimSpace(string(rest))) > 0 {
		return errors.New("access.signing_key requires one PEM encoded RSA private key")
	}
	var key *rsa.PrivateKey
	switch block.Type {
	case "PRIVATE KEY":
		parsed, _ := x509.ParsePKCS8PrivateKey(block.Bytes)
		key, _ = parsed.(*rsa.PrivateKey)
	case "RSA PRIVATE KEY":
		key, _ = x509.ParsePKCS1PrivateKey(block.Bytes)
	}
	if key == nil || key.N.BitLen() < 2048 || key.N.BitLen() > 4096 || key.Validate() != nil {
		return errors.New("access.signing_key requires a valid 2048 to 4096 bit RSA private key")
	}
	a.key = key
	a.keyID = securetoken.DigestBytes(x509.MarshalPKCS1PublicKey(&key.PublicKey))
	public := jose.JSONWebKey{Key: &key.PublicKey, KeyID: a.keyID, Algorithm: string(jose.RS256), Use: "sig"}
	var err error
	a.jwks, err = json.Marshal(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{public}})
	return err
}
