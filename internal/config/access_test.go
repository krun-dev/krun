package config

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-jose/go-jose/v4"
)

func TestAccessLoadsThroughMainConfig(t *testing.T) {
	setExampleCredentials(t)
	t.Setenv("KRUN_DATABASE_URL", "postgres://fixture/krun_test")
	t.Setenv("KRUN_OIDC_SECRET", rand.Text())
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("KRUN_ACCESS_SIGNING_KEY", string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})))
	raw, err := os.ReadFile(filepath.Join("..", "..", "config", "example.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Replace(string(raw), "access:\n  enabled: false", "access:\n  enabled: true", 1)
	text = strings.Replace(text, "name: 公司 SSO\n    enabled: false", "name: 公司 SSO\n    enabled: true", 1)
	file := filepath.Join(t.TempDir(), "main.yaml")
	if err = os.WriteFile(file, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(file)
	if err != nil {
		t.Fatal(err)
	}
	a := cfg.Access
	var jwks jose.JSONWebKeySet
	if !a.Enabled || len(a.RuleTypes) != 5 || json.Unmarshal(a.JWKS(), &jwks) != nil ||
		len(jwks.Keys) != 1 || !jwks.Keys[0].IsPublic() || jwks.Keys[0].KeyID == "" || jwks.Keys[0].Algorithm != "RS256" {
		t.Fatal("expected a public-only JWKS and configured Access rule types")
	}
	cfg.Access = AccessConfig{Enabled: true, PublicURL: a.PublicURL, Providers: a.Providers, SigningKey: a.SigningKey}
	if err := cfg.Validate(); err != nil || cfg.Access.HandoffTTL != "60s" || cfg.Access.DefaultIdentityDelivery != "headers" ||
		cfg.Access.DefaultSessionDuration != "24h" || cfg.Access.MaxRulesPerPolicy != 200 || len(cfg.Access.RuleTypes) != 4 {
		t.Fatalf("invalid Access defaults: %v", err)
	}
	for name, change := range map[string]func(*AccessConfig){
		"key":                func(a *AccessConfig) { a.SigningKey = "invalid" },
		"console host":       func(a *AccessConfig) { a.PublicURL = cfg.PublicURL },
		"insecure":           func(a *AccessConfig) { a.PublicURL = "http://access.example.org" },
		"unknown provider":   func(a *AccessConfig) { a.Providers = []AccessProvider{{ID: "p", ProviderRef: "other"}} },
		"duplicate provider": func(a *AccessConfig) { a.Providers = []AccessProvider{a.Providers[0], a.Providers[0]} },
		"empty claim": func(a *AccessConfig) {
			a.Providers = []AccessProvider{{ID: "p", ProviderRef: "company", GroupsClaims: []string{""}}}
		},
		"unsupported rule": func(a *AccessConfig) { a.RuleTypes = []AccessRuleType{{Type: "invalid"}} },
		"ttl":              func(a *AccessConfig) { a.CenterSessionTTL = "-1m" },
		"assertion":        func(a *AccessConfig) { a.AssertionTTL = "6m" },
		"mode":             func(a *AccessConfig) { a.DefaultIdentityDelivery = "all" },
	} {
		t.Run(name, func(t *testing.T) {
			c := cfg
			change(&c.Access)
			if err := c.validateAccess(); err == nil {
				t.Fatal("invalid access config accepted")
			}
		})
	}
}
