package identity

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/krun-dev/krun/internal/config"
	"github.com/krun-dev/krun/internal/securetoken"
	"golang.org/x/oauth2"
)

func TestAccessOAuthMapping(t *testing.T) {
	token := securetoken.Random()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/token":
			if r.FormValue("redirect_uri") != "https://access.example.org/cdn-cgi/access/callback/corp" {
				t.Error("wrong callback")
			}
			json.NewEncoder(w).Encode(map[string]any{"access_token": token, "token_type": "Bearer"})
		case "/me":
			if r.Header.Get("Authorization") != "Bearer "+token {
				t.Error("missing UserInfo credential")
			}
			json.NewEncoder(w).Encode(map[string]any{
				"subject": "u42", "profile": map[string]any{"id": 42, "email": "alice@example.org", "verified": r.URL.Query().Get("verified") == "true"},
				"groups": []string{"infra", "security"}, "departments": []string{"infra", "cloud"},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	p := config.ProviderConfig{ID: "corp", Type: "oauth2", UserInfoURL: srv.URL + "/me?verified=true", TokenURL: srv.URL + "/token",
		SubjectPath: "subject", EmailPath: "profile.email", TokenAuth: "client_secret_post", ClientID: "test", ClientSecret: securetoken.Random()}
	base, err := New(t.Context(), config.Config{PublicURL: "https://console.example.org"}, p, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	mapping := config.AccessProvider{UserIDClaim: "profile.id", EmailVerifiedClaim: "profile.verified", GroupsClaims: []string{"groups", "departments"}}
	provider := base.ForAccess(mapping, "https://access.example.org/cdn-cgi/access/callback/corp")
	id, err := provider.Complete(t.Context(), "access", oauth2.GenerateVerifier(), "")
	if err != nil || !id.EmailVerified || id.Email != "alice@example.org" || id.ExternalID != "42" ||
		id.Visitor == nil || !reflect.DeepEqual(id.Visitor.Groups, []string{"infra", "security", "cloud"}) {
		t.Fatalf("failed OAuth2 identity mapping: %v", err)
	}
	if base.Oauth.RedirectURL != "https://console.example.org/api/auth/corp/callback" || base.visitor != nil {
		t.Fatal("Access mutated the console provider")
	}
	bad := map[string]any{"profile": map[string]any{"id": "42", "verified": "true"}}
	user, err := provider.visitorIdentity(Identity{Subject: "u42"}, bad, bad)
	if err != nil || user.EmailVerified {
		t.Fatal("non-boolean verification accepted")
	}
	bad["groups"] = []any{map[string]any{"name": "infra"}}
	if _, err := provider.visitorIdentity(Identity{Subject: "u42"}, bad, bad); err == nil {
		t.Fatal("invalid groups accepted")
	}
}
