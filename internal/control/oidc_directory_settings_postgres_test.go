package control

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/go-jose/go-jose/v4"
	identityprovider "github.com/krun-dev/krun/internal/adapters/identity"
	authapp "github.com/krun-dev/krun/internal/auth"
	appconfig "github.com/krun-dev/krun/internal/config"
	"github.com/krun-dev/krun/internal/domain"
	"golang.org/x/oauth2"
)

func TestOIDCDirectoryAdminSettingsAndLogin(t *testing.T) {
	s, _ := testServer(t)
	provider := newDirectoryTestProvider(t)
	s.providers[provider.Config.ID] = provider
	s.Config.Providers = append(s.Config.Providers, provider.Config, appconfig.ProviderConfig{
		ID: "company-b", Source: "company-b", Type: "oidc",
		Directory: &appconfig.DirectorySyncConfig{Namespace: "existing-directory"},
	})
	const admin = "krun_cli_admin"
	const viewer = "krun_cli_viewer"
	const base = "/api/v1/system/oidc-providers"
	path := base + "/" + provider.Config.ID + "/directory-sync"
	settings := `{"revision":0,"enabled":true,"user_id_claim":"preferred_username","settings":{
		"organization":{"id_claim":"division","name_claim":"division_label","auto_create":true},
		"workspace":{"id_claim":"team_code","name_claim":"team_label","auto_create":true,"auto_membership":true}}}`

	var list struct{ Items []oidcDirectoryProvider }
	mustWorkspaceRequest(t, s, "GET", base, viewer, "", 403, nil)
	mustWorkspaceRequest(t, s, "GET", base, admin, "", 200, &list)
	if len(list.Items) != 2 || list.Items[0].DirectorySync.Enabled || !list.Items[1].DirectorySync.Enabled {
		t.Fatalf("wrong provider defaults: %+v", list)
	}
	if response := request(s, "GET", base, admin, ""); strings.Contains(response.Body.String(), provider.Config.ClientSecret) {
		t.Fatal("OIDC client secret leaked")
	}
	mustWorkspaceRequest(t, s, "PUT", path, viewer, settings, 403, nil)
	mustWorkspaceRequest(t, s, "PUT", path, admin, `{"revision":0,"enabled":true,"settings":{"organization":{"auto_create":true}}}`, 422, nil)

	begin := func() (string, []*http.Cookie) {
		t.Helper()
		csrf := browserRequest(s, "POST", "/api/auth/csrf", nil, nil)
		var result struct {
			Token string `json:"csrf_token"`
		}
		if err := json.Unmarshal(csrf.Body.Bytes(), &result); csrf.Code != 200 || err != nil {
			t.Fatalf("CSRF response %d: %v", csrf.Code, err)
		}
		cookies := csrf.Result().Cookies()
		start := browserRequest(s, "POST", "/api/auth/"+provider.Config.ID+"/login", url.Values{
			"csrf_token": {result.Token},
		}, cookies)
		redirect, err := url.Parse(start.Header().Get("Location"))
		if err != nil || start.Code != 303 || redirect.Query().Get("nonce") == "" {
			t.Fatalf("OIDC login start %d: %s", start.Code, start.Body.String())
		}
		callback := url.Values{"state": {redirect.Query().Get("state")}, "code": {redirect.Query().Get("nonce")}}
		return "/api/auth/" + provider.Config.ID + "/callback?" + callback.Encode(), cookies
	}

	stale, staleCookies := begin()
	var updated oidcDirectorySettings
	mustWorkspaceRequest(t, s, "PUT", path, admin, settings, 200, &updated)
	if updated.Revision != 1 || updated.Settings.Namespace != provider.Config.Source {
		t.Fatalf("wrong settings revision or namespace: %+v", updated)
	}
	mustWorkspaceRequest(t, s, "PUT", path, admin, settings, 409, nil)
	mustWorkspaceRequest(t, s, "GET", base, admin, "", 200, &list)
	if list.Items[0].DirectorySync != updated || list.Items[1].DirectorySync.Settings.Namespace != "existing-directory" {
		t.Fatalf("settings were not persisted per provider: %+v", list)
	}
	if result := browserRequest(s, "GET", stale, nil, staleCookies); !strings.Contains(result.Header().Get("Location"), "AUTH_STATE_INVALID") {
		t.Fatalf("a callback started with stale settings was accepted: %s", result.Header().Get("Location"))
	}

	callback, cookies := begin()
	complete := browserRequest(s, "GET", callback, nil, cookies)
	if complete.Code != 303 || complete.Header().Get("Location") != "/" {
		t.Fatalf("OIDC callback: %d %s", complete.Code, complete.Header().Get("Location"))
	}
	sessionCookies := append(cookies, complete.Result().Cookies()...)
	me := browserRequest(s, "GET", "/api/auth/me", nil, sessionCookies)
	if me.Code != 200 || !strings.Contains(me.Body.String(), `"external_id":"directory-user"`) {
		t.Fatalf("configured ID Token claim was not stored: %d %s", me.Code, me.Body.String())
	}
	err := s.authApplication().CommitLogin(t.Context(), authapp.LoginInput{
		Provider: provider.Config, Identity: domain.ExternalIdentity{Subject: "different-sub", ExternalID: "directory-user"},
		SessionToken: "duplicate-user-id",
	})
	if err == nil || err.Error() != "AUTH_USER_ID_CONFLICT" {
		t.Fatalf("duplicate external ID with a different subject returned: %v", err)
	}
	workspaces := browserRequest(s, "GET", "/api/v1/me/workspaces", nil, sessionCookies)
	if workspaces.Code != 200 || !strings.Contains(workspaces.Body.String(), "Directory Team") {
		t.Fatalf("settings were not applied to login: %d %s", workspaces.Code, workspaces.Body.String())
	}

	updated.Enabled = false
	disabled, err := json.Marshal(updated)
	if err != nil {
		t.Fatal(err)
	}
	mustWorkspaceRequest(t, s, "PUT", path, admin, string(disabled), 200, nil)
	effective, revision, err := s.providerWithDirectorySettings(t.Context(), provider)
	if err != nil || effective.Config.Directory != nil || revision.Revision != 2 {
		t.Fatalf("disabled settings still active: %+v %v", revision, err)
	}
	err = s.authApplication().CommitLogin(t.Context(), authapp.LoginInput{
		Provider: provider.Config, Identity: domain.ExternalIdentity{Subject: "stale-directory-user"},
		OIDCDirectoryRevision: &domain.OIDCDirectoryRevision{ProviderID: provider.Config.ID, SourceID: provider.Config.Source, Revision: 1},
		SessionToken:          "stale-directory-session",
	})
	if err == nil || err.Error() != "AUTH_STATE_INVALID" {
		t.Fatalf("login committed across a concurrent configuration change: %v", err)
	}
}

func newDirectoryTestProvider(t *testing.T) *identityprovider.Provider {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: jose.JSONWebKey{Key: key, KeyID: "directory-test"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var issuer string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			_ = json.NewEncoder(w).Encode(map[string]string{
				"issuer": issuer, "authorization_endpoint": issuer + "/authorize",
				"token_endpoint": issuer + "/token", "jwks_uri": issuer + "/jwks",
			})
		case "/jwks":
			_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{
				Keys: []jose.JSONWebKey{{Key: &key.PublicKey, KeyID: "directory-test", Algorithm: "RS256"}},
			})
		case "/token":
			payload, _ := json.Marshal(map[string]any{
				"iss": issuer, "sub": "admin-config-test-user", "aud": "directory-client",
				"exp": time.Now().Add(time.Hour).Unix(), "nonce": r.FormValue("code"),
				"division": "division-id", "division_label": "Directory Division", "preferred_username": "directory-user",
				"team_code": "team-id", "team_label": "Directory Team",
			})
			signed, _ := signer.Sign(payload)
			idToken, _ := signed.CompactSerialize()
			_ = json.NewEncoder(w).Encode(map[string]string{
				"access_token": "directory-test-token", "token_type": "Bearer", "id_token": idToken,
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(upstream.Close)
	issuer = upstream.URL
	idp, err := oidc.NewProvider(oidc.ClientContext(t.Context(), upstream.Client()), issuer)
	if err != nil {
		t.Fatal(err)
	}
	config := appconfig.ProviderConfig{
		ID: "company-a", Source: "company-a", Type: "oidc", Registration: "jit",
		ClientID: "directory-client", ClientSecret: "directory-test-client-secret",
	}
	return &identityprovider.Provider{
		Config: config, Client: upstream.Client(), Oidc: idp,
		Oauth: &oauth2.Config{ClientID: config.ClientID, ClientSecret: config.ClientSecret,
			Endpoint: oauth2.Endpoint{AuthURL: issuer + "/authorize", TokenURL: issuer + "/token", AuthStyle: oauth2.AuthStyleInParams}},
	}
}
