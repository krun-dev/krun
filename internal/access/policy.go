// Package access evaluates visitor permissions independently of console IAM.
package access

import (
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/krun-dev/krun/internal/config"
	"github.com/krun-dev/krun/internal/domain"
)

func Allowed(p domain.AccessPolicy, provider, subject, sub, userID, email string, verified bool, groups []string, groupMatch string) bool {
	if subject == "" || sub == "" || !slices.Contains(p.Providers, provider) {
		return false
	}
	matches := func(r domain.AccessRule) bool {
		if r.Provider != provider || r.Value == "" {
			return false
		}
		switch r.Type {
		case "subject":
			return r.Value == sub
		case "user":
			return r.Value == userID
		case "email":
			return verified && strings.EqualFold(email, r.Value)
		case "email_domain":
			local, host, ok := strings.Cut(email, "@")
			return verified && ok && local != "" && strings.EqualFold(host, r.Value)
		case "group":
			for _, g := range groups {
				if g == r.Value || groupMatch == "path_prefix" && strings.HasPrefix(g, r.Value+"/") {
					return true
				}
			}
		}
		return false
	}
	if slices.ContainsFunc(p.Exclude, matches) {
		return false
	}
	return p.Mode == "authenticated" || p.Mode == "restricted" && slices.ContainsFunc(p.Allow, matches)
}

var accessSubject = regexp.MustCompile(`^usr_[a-f0-9]{64}$`)
var bypassPattern = regexp.MustCompile(`^/[A-Za-z0-9_./~-]*\*?$`)

func validBypass(path string) bool {
	if len(path) > 1024 || !bypassPattern.MatchString(path) || strings.Contains(path, "//") ||
		strings.HasSuffix(path, "*") && (!strings.HasSuffix(path, "/*") || path == "/*") ||
		strings.HasPrefix(path, "/cdn-cgi/access") {
		return false
	}
	for _, part := range strings.Split(path, "/") {
		if part == "." || part == ".." {
			return false
		}
	}
	return true
}

func Normalize(c config.AccessConfig, in domain.AccessSettings) (domain.AccessSettings, error) {
	bad := func(message string) (domain.AccessSettings, error) {
		return domain.AccessSettings{}, domain.Invalid("ACCESS_POLICY_INVALID", message)
	}
	if !slices.Contains([]string{"public", "authenticated", "restricted"}, in.Mode) {
		return bad("Invalid access mode")
	}
	if in.PolicyVersion < 1 {
		return bad("Expected policy_version is required")
	}
	if in.SessionDuration == "" {
		in.SessionDuration = c.DefaultSessionDuration
	}
	ttl, err := time.ParseDuration(in.SessionDuration)
	if err != nil || ttl < time.Second || ttl > 30*24*time.Hour || ttl%time.Second != 0 {
		return bad("Invalid session duration")
	}
	if in.IdentityDelivery == "" {
		in.IdentityDelivery = c.DefaultIdentityDelivery
	}
	if !slices.Contains([]string{"none", "headers", "signed_jwt"}, in.IdentityDelivery) {
		return bad("Invalid identity delivery")
	}
	if in.IdentityFields == nil {
		in.IdentityFields = []string{}
	}
	if !unique(in.IdentityFields, []string{"email", "user_id", "groups"}) {
		return bad("Invalid identity fields")
	}
	if in.Providers == nil {
		in.Providers = []string{}
	}
	providers := make([]string, 0, len(c.Providers))
	for _, p := range c.Providers {
		providers = append(providers, p.ID)
	}
	if !unique(in.Providers, providers) || in.Mode != "public" && len(in.Providers) == 0 {
		return bad("Select a configured provider")
	}
	if in.BypassPaths == nil {
		in.BypassPaths = []string{}
	}
	if len(in.BypassPaths) > 100 {
		return bad("Too many bypass paths")
	}
	for _, path := range in.BypassPaths {
		if !validBypass(path) {
			return bad("Use an exact path or a prefix ending in /*")
		}
	}
	if in.Allow == nil {
		in.Allow = []domain.AccessRule{}
	}
	if in.Exclude == nil {
		in.Exclude = []domain.AccessRule{}
	}
	if len(in.Allow)+len(in.Exclude) > c.MaxRulesPerPolicy {
		return bad("Too many access rules")
	}
	for _, rules := range [][]domain.AccessRule{in.Allow, in.Exclude} {
		for i := range rules {
			r := &rules[i]
			if r.Provider == "" && len(in.Providers) == 1 {
				r.Provider = in.Providers[0]
			}
			if !slices.Contains(in.Providers, r.Provider) || !slices.ContainsFunc(c.RuleTypes, func(t config.AccessRuleType) bool { return t.Type == r.Type }) {
				return bad("Invalid rule provider or rule type")
			}
			if len(r.Value) > 1024 || strings.TrimSpace(r.Value) == "" || strings.TrimSpace(r.Value) != r.Value || strings.ContainsAny(r.Value, "\n\r\x00") {
				return bad("Invalid rule value")
			}
			if r.Type == "subject" && !accessSubject.MatchString(r.Value) {
				return bad("Use the stable Krun sub from the access page")
			}
			if r.Type == "email_domain" && strings.ContainsAny(r.Value, "@/* ") || r.Type == "email" && strings.Count(r.Value, "@") != 1 {
				return bad("Invalid email or domain")
			}
		}
	}
	return in, nil
}

func unique(values, allowed []string) bool {
	seen := map[string]bool{}
	for _, v := range values {
		if seen[v] || !slices.Contains(allowed, v) {
			return false
		}
		seen[v] = true
	}
	return true
}
