package config

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"math/big"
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
	if a.Providers[0].GroupsSource != "id_token" {
		t.Fatal("expected ID token groups in example")
	}
	withUserInfo := strings.Replace(text, "groups_source: id_token", "groups_source: userinfo", 1)
	if err := os.WriteFile(file, []byte(withUserInfo), 0600); err != nil {
		t.Fatal(err)
	}
	userInfoConfig, err := LoadConfig(file)
	if err != nil || userInfoConfig.Access.Providers[0].GroupsSource != "userinfo" {
		t.Fatalf("failed to configure UserInfo groups: %v", err)
	}
	var jwks jose.JSONWebKeySet
	if !a.Enabled || len(a.RuleTypes) != 5 || json.Unmarshal(a.JWKS(), &jwks) != nil ||
		len(jwks.Keys) != 1 || !jwks.Keys[0].IsPublic() || jwks.Keys[0].KeyID == "" || jwks.Keys[0].Algorithm != "RS256" {
		t.Fatal("expected a public-only JWKS and configured Access rule types")
	}
	next, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(&next.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("KRUN_ACCESS_VERIFICATION_KEY", string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})))
	text = strings.Replace(text, "  # verification_keys:\n  #   - ", "  verification_keys:\n    - ", 1)
	if err = os.WriteFile(file, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	rotating, err := LoadConfig(file)
	if err != nil {
		t.Fatal(err)
	}
	loaded := rotating.Access.VerificationKey(accessKeyID(&next.PublicKey))
	if json.Unmarshal(rotating.Access.JWKS(), &jwks) != nil || len(jwks.Keys) != 2 ||
		!jwks.Keys[0].IsPublic() || !jwks.Keys[1].IsPublic() ||
		loaded == nil || !loaded.Equal(&next.PublicKey) {
		t.Fatal("expected both current and prepublished public keys")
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
		"unknown groups source": func(a *AccessConfig) {
			a.Providers = []AccessProvider{{ID: "p", ProviderRef: "company", GroupsSource: "other", GroupsClaims: []string{"teams"}}}
		},
		"missing group mapping": func(a *AccessConfig) {
			a.Providers = []AccessProvider{{ID: "p", ProviderRef: "company", GroupsSource: "userinfo"}}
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

func TestAccessInvalidVerificationKeys(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	encode := func(kind string, der []byte) string {
		return string(pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: der}))
	}
	private := encode("RSA PRIVATE KEY", x509.MarshalPKCS1PrivateKey(key))
	public := encode("RSA PUBLIC KEY", x509.MarshalPKCS1PublicKey(&key.PublicKey))
	other, err := x509.MarshalPKIXPublicKey(make(ed25519.PublicKey, ed25519.PublicKeySize))
	if err != nil {
		t.Fatal(err)
	}
	invalidRSA := func(bits, exponent int) string {
		n := new(big.Int).SetBit(big.NewInt(1), bits-1, 1)
		return encode("RSA PUBLIC KEY", x509.MarshalPKCS1PublicKey(&rsa.PublicKey{N: n, E: exponent}))
	}
	for name, value := range map[string]string{
		"empty":         "",
		"invalid":       "not a PEM",
		"multiple":      public + public,
		"trailing":      public + "unexpected",
		"private":       private,
		"non-RSA":       encode("PUBLIC KEY", other),
		"invalid DER":   encode("PUBLIC KEY", []byte("invalid")),
		"too short":     invalidRSA(1024, 65537),
		"too long":      invalidRSA(4097, 65537),
		"even exponent": invalidRSA(2048, 4),
	} {
		t.Run(name, func(t *testing.T) {
			cfg := AccessConfig{SigningKey: private, VerificationKeys: []string{public, value}}
			if err := cfg.loadKeys(); err == nil || !strings.Contains(err.Error(), "access.verification_keys[1]") {
				t.Fatal("expected an indexed verification key error")
			}
		})
	}
}
