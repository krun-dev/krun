package access

import (
	"testing"

	"github.com/krun-dev/krun/internal/config"
	"github.com/krun-dev/krun/internal/domain"
)

func TestAccessRules(t *testing.T) {
	settings := domain.AccessSettings{Mode: "restricted", Providers: []string{"corp", "external"}}
	p := domain.AccessPolicy{AccessSettings: settings}
	matches := func(source string, verified bool, groupMatch string) bool {
		return Allowed(p, source, "id", "usr_stable", "account", "dev@EXAMPLE.org", verified, []string{"/team/infra"}, groupMatch)
	}
	for _, tt := range []struct {
		kind, value string
		want        bool
	}{
		{"user", "account", true}, {"subject", "usr_stable", true}, {"subject", "id", false}, {"email", "Dev@example.org", true},
		{"email_domain", "example.org", true}, {"email_domain", "ample.org", false}, {"group", "/team", true}, {"group", "/tea", false},
	} {
		p.Allow = []domain.AccessRule{{Provider: "corp", Type: tt.kind, Value: tt.value}}
		if matches("corp", true, "path_prefix") != tt.want || matches("external", true, "path_prefix") {
			t.Errorf("unexpected match %v", tt)
		}
		if (tt.kind == "email" || tt.kind == "email_domain") && matches("corp", false, "exact") {
			t.Fatal("unverified email grant")
		}
		if tt.kind == "group" && matches("corp", true, "exact") {
			t.Fatal("implicit ancestor grant")
		}
	}
	p.Allow = []domain.AccessRule{{Provider: "corp", Type: "user", Value: "account"}}
	p.Exclude = []domain.AccessRule{{Provider: "corp", Type: "group", Value: "/team"}}
	for _, p.Mode = range []string{"authenticated", "restricted"} {
		if matches("corp", true, "path_prefix") {
			t.Fatal("exclusion was ignored")
		}
	}
	p.Mode = "restricted"
	p.Allow = nil
	if matches("corp", true, "exact") {
		t.Fatal("empty allow")
	}
}

func TestAccessBypassValidation(t *testing.T) {
	c := config.AccessConfig{Providers: []config.AccessProvider{{ID: "a"}, {ID: "b"}}, RuleTypes: []config.AccessRuleType{{Type: "group"}}, MaxRulesPerPolicy: 1, DefaultSessionDuration: "24h", DefaultIdentityDelivery: "headers"}
	in := domain.AccessSettings{Mode: "restricted", Providers: []string{"a"}, PolicyVersion: 1, BypassPaths: []string{"/healthz", "/webhook/*"}, Allow: []domain.AccessRule{{Type: "group", Value: "/team"}}}
	got, err := Normalize(c, in)
	if err != nil || got.Allow[0].Provider != "a" || got.IdentityDelivery != "headers" {
		t.Fatalf("%+v %v", got, err)
	}
	for _, path := range []string{"", "/*", "api/*", "/x/../y", "//x", "/api%2fxxx", "/a*b", "/a/**", "/x?ok", "/x#ok", "/cdn-cgi/access/*", "/a\\b", "/a/*/b"} {
		in.BypassPaths = []string{path}
		if _, err = Normalize(c, in); err == nil {
			t.Errorf("accepted %q", path)
		}
	}
	in.BypassPaths = nil
	in.Allow[0].Provider = ""
	in.Providers = []string{"a", "b"}
	if _, err = Normalize(c, in); err == nil {
		t.Fatal("missing provider")
	}
	in.Allow[0] = domain.AccessRule{Type: "email", Provider: "a", Value: "abc@example.org"}
	if _, err = Normalize(c, in); err == nil {
		t.Fatal("disabled rule")
	}
}
