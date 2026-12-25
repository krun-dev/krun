package access

import (
	"testing"
	"time"

	"github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/securetoken"
	"golang.org/x/oauth2"
)

func TestAccessLoginBindings(t *testing.T) {
	for _, path := range []string{"", "//other.example", "https://other.example", "/%2Fother", "/%5cevil", "/a/../b", "/x#fragment", "/cdn-cgi/access/login", "/%0aLocation"} {
		if ValidRedirect(path) {
			t.Errorf("bad redirect accepted %q", path)
		}
	}
	h := domain.AccessHandoff{RedirectPath: "/a?b=1", Login: &domain.AccessLoginContext{State: securetoken.Random()}}
	web, err := ExchangeBinding(h.Login.State, "")
	if err != nil || ValidateStart(h) != nil || Binding(*h.Login) != web {
		t.Fatal("browser binding mismatch")
	}
	if _, err := ExchangeBinding(h.Login.State, securetoken.Random()); err == nil {
		t.Fatal("ambiguous credential")
	}
	v := securetoken.Random()
	h.Login = &domain.AccessLoginContext{CLICallback: "http://127.0.0.1:50000/callback", CLIState: securetoken.Random(), Challenge: oauth2.S256ChallengeFromVerifier(v)}
	cli, err := ExchangeBinding("", v)
	if err != nil || ValidateStart(h) != nil || Binding(*h.Login) != cli || web == cli {
		t.Fatal("CLI binding mismatch")
	}
	for _, u := range []string{"https://example.org/callback", "http://localhost:50000/callback", "http://127.0.0.1:80/callback", "http://127.0.0.1:50000/callback?other=1"} {
		h.Login.CLICallback = u
		if ValidateStart(h) == nil {
			t.Errorf("bad CLI callback accepted %q", u)
		}
	}
}

func TestServiceClaimsMatchCloudflareSpec(t *testing.T) {
	now := time.Now().UTC()
	secret := securetoken.Random()
	policy := domain.AccessPolicy{
		Aud: "aud-123",
		ServiceTokens: []domain.AccessServiceToken{{
			ClientID:   "svc-ci",
			SecretHash: securetoken.Digest(secret),
			ExpiresAt:  now.Add(time.Hour),
		}},
	}
	claims, err := ServiceClaims(policy, "svc-ci", secret, now)
	if err != nil {
		t.Fatal(err)
	}
	if claims.Subject != "" || claims.Type != "app" || claims.CommonName != "svc-ci" {
		t.Fatalf("unexpected service claims: %+v", claims)
	}
}
