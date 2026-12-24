package control

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/krun-dev/krun/internal/access"
	identity "github.com/krun-dev/krun/internal/adapters/identity"
	"github.com/krun-dev/krun/internal/config"
	"github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/securetoken"
	"github.com/krun-dev/krun/internal/storage"
	"golang.org/x/oauth2"
)

type visitorFixture struct {
	t      *testing.T
	server *Server
	target domain.AccessTarget
	grants sync.Map
	sso    *http.Cookie
}

func visitorConfig(t *testing.T, issuer string) config.Config {
	t.Helper()
	setExampleCredentials(t)
	t.Setenv("KRUN_DATABASE_URL", "postgres://fixture/krun_test")
	cfg, err := config.LoadConfig(filepath.Join("..", "..", "config", "example.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	appKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Access = config.AccessConfig{Enabled: true, PublicURL: "https://access.example.org",
		SigningKey: string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(appKey)})),
		Providers:  []config.AccessProvider{{ID: "company", ProviderRef: "corp", UserIDClaim: "uid", GroupsClaims: []string{"groups"}, GroupMatch: "path_prefix"}},
	}
	cfg.Providers = []config.ProviderConfig{{ID: "corp", Source: "source", Name: "Corporate login", Type: "oidc",
		Issuer: issuer, ClientID: "visitor", ClientSecret: securetoken.Random()}}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	return cfg
}

// Use a TLS IdP with discovery, signed ID tokens, remote JWKS and PKCE, without
// exposing any endpoint or credential outside the local test process.
func newVisitorFixture(t *testing.T) *visitorFixture {
	t.Helper()
	store, workers, controller, host := seedRuntimeResourceSite(t)
	v := &visitorFixture{t: t}
	var userInfoTokens sync.Map
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: key}, new(jose.SignerOptions).WithHeader("kid", "fixture"))
	if err != nil {
		t.Fatal(err)
	}
	idp := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		origin := "https://" + r.Host
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			json.NewEncoder(w).Encode(map[string]any{
				"issuer": origin, "authorization_endpoint": origin + "/authorize", "token_endpoint": origin + "/token",
				"userinfo_endpoint": origin + "/userinfo",
				"jwks_uri":          origin + "/certs", "id_token_signing_alg_values_supported": []string{"RS256"},
			})
		case "/authorize":
			// The browser test follows the redirect instead of extracting the grant manually.
			q := r.URL.Query()
			v.grants.Store("alice", q)
			params := url.Values{"state": {q.Get("state")}, "code": {"alice"}}
			http.Redirect(w, r, q.Get("redirect_uri")+"?"+params.Encode(), http.StatusFound)
		case "/certs":
			json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &key.PublicKey, KeyID: "fixture", Use: "sig", Algorithm: "RS256"}}})
		case "/token":
			user := r.FormValue("code")
			grant, ok := v.grants.LoadAndDelete(user)
			if !ok {
				http.Error(w, "unknown code", 400)
				return
			}
			q := grant.(url.Values)
			if q.Get("code_challenge_method") != "S256" || oauth2.S256ChallengeFromVerifier(r.FormValue("code_verifier")) != q.Get("code_challenge") ||
				r.FormValue("redirect_uri") != q.Get("redirect_uri") {
				http.Error(w, "wrong binding", 400)
				return
			}
			if user == "badnonce" {
				q.Set("nonce", "invalid")
			}
			authTime := now().Unix()
			if user == "stale" {
				authTime -= 3600
			} else if q.Get("max_age") == "0" {
				// The upstream clock may be a few seconds behind Krun.
				authTime -= 5
			}
			groups := []string{"/engineering/platform"}
			for i := range 250 {
				groups = append(groups, fmt.Sprintf("department-%05d-long-name", i))
			}
			raw, err := jwt.Signed(signer).Claims(map[string]any{
				"iss": origin, "aud": "visitor", "iat": now().Unix(), "exp": now().Add(time.Minute).Unix(),
				"sub": user, "email": user + "@example.org", "email_verified": true,
				"groups": groups, "nonce": q.Get("nonce"), "auth_time": authTime, "uid": user,
			}).Serialize()
			if err != nil {
				t.Error(err)
				w.WriteHeader(500)
				return
			}
			token := securetoken.Random()
			userInfoTokens.Store("Bearer "+token, user)
			json.NewEncoder(w).Encode(map[string]any{"access_token": token, "id_token": raw, "token_type": "Bearer"})
		case "/userinfo":
			user, ok := userInfoTokens.LoadAndDelete(r.Header.Get("Authorization"))
			if !ok || r.Method != "GET" || user == "unavailable" {
				http.Error(w, "unavailable", http.StatusUnauthorized)
				return
			}
			profile := map[string]any{
				"sub": user, "uid": "ignored", "auth_time": 1,
				"teams": map[string]any{"path": "/engineering/platform"},
			}
			switch user {
			case "mismatch":
				profile["sub"] = "another-user"
			case "missing":
				delete(profile, "teams")
			case "invalid":
				profile["teams"] = map[string]any{"path": 42}
			case "neighbor":
				profile["teams"] = map[string]any{"path": "/engineering-labs/platform"}
			case "sibling":
				profile["teams"] = map[string]any{"path": "/engineering2/platform"}
			case "multiple":
				profile["teams"] = map[string]any{"path": []string{"/engineering", "/support", "/engineering"}}
			}
			json.NewEncoder(w).Encode(profile)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(idp.Close)
	cfg := visitorConfig(t, idp.URL)
	cfg.Workers = workers
	provider, err := identity.New(t.Context(), cfg, cfg.Providers[0], idp.Client())
	if err != nil {
		t.Fatal(err)
	}
	v.server = &Server{Store: store, Config: cfg, workers: controller, providers: map[string]*identity.Provider{"corp": provider}}
	v.server.initCloudflare()
	v.server.routes()

	settings, err := access.Normalize(cfg.Access, domain.AccessSettings{
		Mode: "restricted", PolicyVersion: 1, Providers: []string{"company"},
		Allow:          []domain.AccessRule{{Type: "group", Value: "/engineering"}},
		IdentityFields: []string{"user_id", "groups"}, IdentityDelivery: "signed_jwt",
	})
	if err != nil {
		t.Fatal(err)
	}
	err = store.ChangeAccess(t.Context(), "site-000002", "production", storage.AccessChange{Action: "update", Settings: settings})
	if err != nil {
		t.Fatal(err)
	}
	v.use(host)
	return v
}

func (v *visitorFixture) use(host string) domain.AccessPolicy {
	v.t.Helper()
	p, g, err := v.server.Store.AccessPolicyByHost(v.t.Context(), host)
	if err != nil {
		v.t.Fatal(err)
	}
	v.target = domain.AccessTarget{WorkerID: p.WorkerID, Environment: p.Environment, Host: host, PolicyVersion: p.PolicyVersion, Aud: p.Aud, RouteGeneration: g}
	return p
}

func (v *visitorFixture) internal(action string, in accessRuntimeRequest, status int) map[string]any {
	v.t.Helper()
	if in.Host == "" {
		in.AccessTarget = v.target
	}
	raw, err := json.Marshal(in)
	if err != nil {
		v.t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/internal/workers/access/"+action, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	pool := v.server.Config.Workers.DefaultRuntimePool()
	req.Header.Set("X-Runtime-Pool", pool.ID)
	req.Header.Set("Authorization", "Bearer "+pool.RuntimeToken)
	w := httptest.NewRecorder()
	v.server.serveInternal(w, req)
	if w.Code != status {
		v.t.Fatalf("internal %s: got %d, expected %d: %.130s", action, w.Code, status, w.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		v.t.Fatal(err)
	}
	return out
}

func (v *visitorFixture) page(location string, post url.Values, flow *http.Cookie, status int) *httptest.ResponseRecorder {
	v.t.Helper()
	req := httptest.NewRequest("GET", location, nil)
	if post != nil {
		req = httptest.NewRequest("POST", location, strings.NewReader(post.Encode()))
		req.Header.Set("Origin", v.server.Config.Access.PublicURL)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if v.sso != nil {
		req.AddCookie(v.sso)
	}
	if flow != nil {
		req.AddCookie(flow)
	}
	w := httptest.NewRecorder()
	v.server.ServeHTTP(w, req)
	if w.Code != status {
		v.t.Fatalf("%s: got %d, expected %d: %.150s", req.URL.Path, w.Code, status, w.Body.String())
	}
	for _, c := range w.Result().Cookies() {
		if c.Name == accessSSO {
			if !c.HttpOnly || !c.Secure || c.Domain != "" || c.Path != "/" || c.SameSite != http.SameSiteLaxMode {
				v.t.Fatal("unsafe SSO cookie")
			}
			v.sso = c
		}
	}
	return w
}

func visitorLocation(t *testing.T, w *httptest.ResponseRecorder) *url.URL {
	t.Helper()
	dest, err := w.Result().Location()
	if err != nil {
		t.Fatal(err)
	}
	return dest
}

func (v *visitorFixture) begin() string {
	v.t.Helper()
	return v.internal("start", accessRuntimeRequest{State: securetoken.Random(), RedirectPath: "/dashboard?a=1"}, 200)["location"].(string)
}

func (v *visitorFixture) authenticate(location, user string, status int) *httptest.ResponseRecorder {
	v.t.Helper()
	begin := v.page(location, nil, nil, 302)
	if got := begin.Result().Header.Get("Referrer-Policy"); got != "no-referrer" {
		v.t.Fatalf("login redirect Referrer-Policy = %q, want no-referrer", got)
	}
	grant := visitorLocation(v.t, begin).Query()
	if grant.Get("redirect_uri") != "https://access.example.org/cdn-cgi/access/callback/company" || grant.Get("nonce") == "" {
		v.t.Fatal("invalid OAuth request")
	}
	if user == "stale" && (grant.Get("prompt") != "login" || grant.Get("max_age") != "0") {
		v.t.Fatal("reauth was not enforced")
	}
	v.grants.Store(user, grant)
	callback := grant.Get("redirect_uri") + "?state=" + grant.Get("state") + "&code=" + user
	cookie := begin.Result().Cookies()[0]
	v.page(callback, nil, nil, 403)
	w := v.page(callback, nil, cookie, status)
	v.page(callback, nil, cookie, 401)
	return w
}

func (v *visitorFixture) exchange(w *httptest.ResponseRecorder) string {
	v.t.Helper()
	dest := visitorLocation(v.t, w)
	if dest.Host != v.target.Host || dest.Path != "/cdn-cgi/access/callback" {
		v.t.Fatal("handoff routed to unexpected domain")
	}
	grant := accessRuntimeRequest{Code: dest.Query().Get("code"), State: dest.Query().Get("state")}
	wrong := grant
	wrong.State = securetoken.Random()
	v.internal("exchange", wrong, 401)
	out := v.internal("exchange", grant, 200)
	v.internal("exchange", grant, 401)
	if out["redirect_path"] != "/dashboard?a=1" {
		v.t.Fatal("return path lost")
	}
	return out["token"].(string)
}

func TestAccessUserInfoGroups(t *testing.T) {
	v := newVisitorFixture(t)
	provider := &v.server.Config.Access.Providers[0]
	provider.GroupsSource = "userinfo"
	provider.GroupsClaims = []string{"teams.path"}
	for _, user := range []string{"mismatch", "missing", "invalid", "unavailable"} {
		v.authenticate(v.begin(), user, http.StatusUnauthorized)
	}
	// The signed token grants /engineering/platform for all users. Only
	// UserInfo may grant group membership when explicitly selected.
	for _, user := range []string{"neighbor", "sibling"} {
		v.sso = nil
		v.authenticate(v.begin(), user, http.StatusForbidden)
	}
	provider.GroupMatch = "exact"
	v.sso = nil
	v.authenticate(v.begin(), "child", http.StatusForbidden)
	provider.GroupMatch = "path_prefix"
	for user, want := range map[string]string{
		"child":    "/engineering/platform",
		"multiple": "/engineering,/support",
	} {
		v.sso = nil
		token := v.exchange(v.authenticate(v.begin(), user, http.StatusSeeOther))
		info := v.internal("identity", accessRuntimeRequest{Token: token}, http.StatusOK)
		var groups []string
		for _, group := range info["groups"].([]any) {
			groups = append(groups, group.(string))
		}
		if info["user_id"] != user || strings.Join(groups, ",") != want {
			t.Fatalf("unexpected identity for %s: %v", user, info)
		}
	}
}

func TestAccessBrowserAndCLI(t *testing.T) {
	v := newVisitorFixture(t)
	t.Run("isolated routes", func(t *testing.T) {
		v.page("https://console.example.com/cdn-cgi/access/certs", nil, nil, 404)
		v.page("https://access.example.org/api/auth/providers", nil, nil, 404)
		req := httptest.NewRequest("POST", "/api/internal/workers/access/start", nil)
		w := httptest.NewRecorder()
		v.server.serveInternal(w, req)
		if w.Code != 403 {
			t.Fatalf("unauthenticated runtime: %d", w.Code)
		}
	})
	v.internal("start", accessRuntimeRequest{RedirectPath: "//other.example", State: securetoken.Random()}, 400)
	v.authenticate(v.begin(), "badnonce", 401)
	token := v.exchange(v.authenticate(v.begin(), "alice", 303))
	if len(token) > 3968 || v.sso == nil {
		t.Fatal("missing center session or oversized token")
	}
	accessInfo := func(token string) map[string]any {
		return v.internal("identity", accessRuntimeRequest{Token: token}, 200)
	}
	info := accessInfo(token)
	if info["user_id"] != "alice" || info["email"] != nil || len(info["groups"].([]any)) != 251 {
		t.Fatal("wrong field filtering")
	}
	assertion := v.internal("assertion", accessRuntimeRequest{Token: token}, 200)["assertion"].(string)
	v.internal("identity", accessRuntimeRequest{Token: assertion}, 401)
	certs := v.page("https://access.example.org/cdn-cgi/access/certs", nil, nil, 200)
	var keys jose.JSONWebKeySet
	if err := json.Unmarshal(certs.Body.Bytes(), &keys); err != nil {
		t.Fatal(err)
	}
	signed, err := jwt.ParseSigned(assertion, []jose.SignatureAlgorithm{jose.RS256})
	if err != nil {
		t.Fatal(err)
	}
	var claims access.Claims
	if err = signed.Claims(keys, &claims); err != nil || claims.Subject != info["sub"] || claims.Session != "" ||
		claims.Email != "" || claims.Type != "app" || claims.Expiry > now().Add(5*time.Minute).Unix() {
		t.Fatalf("invalid assertion: %v", err)
	}
	const other = "reports.office.example.net"
	_, err = postgresTestPool(v.server.Store).Exec(t.Context(), `INSERT INTO worker_runtime_bindings(host,pool,worker_id,env_name,enabled,public) VALUES($1,'default',$2,$3,true,false)`, other, v.target.WorkerID, v.target.Environment)
	if err != nil {
		t.Fatal(err)
	}
	v.use(other)
	v.internal("identity", accessRuntimeRequest{Token: token}, 401)
	second := v.exchange(v.page(v.begin(), nil, nil, 303))
	if accessInfo(second)["sub"] != info["sub"] {
		t.Fatal("cross-domain SSO changed identity")
	}
	v.testCLI()
	switched := v.exchange(v.authenticate(v.begin()+"&switch=1", "bob", 303))
	if accessInfo(switched)["user_id"] != "bob" || accessInfo(second)["user_id"] != "alice" {
		t.Fatal("switching accounts mutated an existing sid")
	}

	time.Sleep(2 * time.Millisecond)
	v.change(storage.AccessChange{Action: "reauthenticate"})
	v.internal("identity", accessRuntimeRequest{Token: switched}, 401)
	v.authenticate(v.begin(), "stale", 403)
	refreshed := v.exchange(v.authenticate(v.begin(), "bob", 303))
	if accessInfo(refreshed)["user_id"] != "bob" {
		t.Fatal("reauthentication failed")
	}
	v.page("https://access.example.org/cdn-cgi/access/logout", nil, nil, 200)
	v.internal("identity", accessRuntimeRequest{Token: refreshed}, 403)
}

func (v *visitorFixture) change(change storage.AccessChange) {
	v.t.Helper()
	if err := v.server.Store.ChangeAccess(v.t.Context(), v.target.WorkerID, v.target.Environment, change); err != nil {
		v.t.Fatal(err)
	}
	v.use(v.target.Host)
}

func (v *visitorFixture) testCLI() {
	v.t.Helper()
	verifier := securetoken.Random()
	input := accessRuntimeRequest{RedirectPath: "/", CLICallback: "http://127.0.0.1:58545/callback",
		CLIState: securetoken.Random(), Challenge: oauth2.S256ChallengeFromVerifier(verifier)}
	start := v.internal("start", input, 200)
	page := v.page(start["location"].(string), nil, nil, 200)
	if got := page.Result().Header.Get("Referrer-Policy"); got != "strict-origin" {
		v.t.Fatalf("CLI approval Referrer-Policy = %q, want strict-origin", got)
	}
	match := regexp.MustCompile(`name="state" value="([^"]+)"`).FindStringSubmatch(page.Body.String())
	if len(match) != 2 {
		v.t.Fatal("missing CLI confirmation")
	}
	approve := v.server.Config.Access.PublicURL + accessPrefix + "approve"
	form := url.Values{"state": {match[1]}}
	flow := page.Result().Cookies()[0]
	for _, origin := range []string{"", "null", "https://other.example.org"} {
		req := httptest.NewRequest(http.MethodPost, approve, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		req.AddCookie(v.sso)
		req.AddCookie(flow)
		w := httptest.NewRecorder()
		v.server.ServeHTTP(w, req)
		if w.Code != http.StatusForbidden || strings.TrimSpace(w.Body.String()) != "Invalid origin" {
			v.t.Fatalf("expected origin rejection for %q, got status %d", origin, w.Code)
		}
	}
	confirmed := v.page(approve, form, flow, http.StatusSeeOther)
	dest := visitorLocation(v.t, confirmed)
	if dest.Query().Get("state") != input.CLIState || dest.Host != "127.0.0.1:58545" {
		v.t.Fatal("invalid CLI redirect")
	}
	grant := accessRuntimeRequest{Code: dest.Query().Get("code"), Verifier: securetoken.Random()}
	v.internal("exchange", grant, 401)
	grant.Verifier = verifier
	v.internal("exchange", grant, 200)
	v.internal("exchange", grant, 401)
}

func TestAccessRecheckOnExchange(t *testing.T) {
	v := newVisitorFixture(t)
	grant := visitorLocation(t, v.authenticate(v.begin(), "alice", 303)).Query()
	p := v.use(v.target.Host)
	p.Exclude = []domain.AccessRule{{Type: "user", Provider: "company", Value: "alice"}}
	v.change(storage.AccessChange{Action: "update", Settings: p.AccessSettings})
	v.internal("exchange", accessRuntimeRequest{Code: grant.Get("code"), State: grant.Get("state")}, 403)
	denied := v.page(v.begin(), nil, nil, 403)
	if !strings.Contains(denied.Body.String(), "alice") || strings.Contains(denied.Body.String(), "/engineering") {
		t.Fatal("denial must display user without policy")
	}
	secret := securetoken.Random()
	service := domain.AccessServiceToken{ClientID: securetoken.NewID("svc"), Name: "Automation", SecretHash: securetoken.Digest(secret), ExpiresAt: now().Add(time.Minute)}
	v.change(storage.AccessChange{Action: "token.create", Token: service})
	serviceInput := accessRuntimeRequest{ClientID: service.ClientID, ClientSecret: secret}
	v.internal("assertion", serviceInput, 200)
	v.change(storage.AccessChange{Action: "token.revoke", Token: service})
	v.internal("assertion", serviceInput, 401)
}

func TestAccessOIDCAuthTime(t *testing.T) {
	flow := &domain.AccessLoginContext{StartedAtMS: 1000123, Reauth: true}
	at := time.Unix(1005, 0)
	for _, tc := range []struct {
		seconds int64
		want    bool
	}{
		{-1, false},
		{0, false},
		{969, false},
		{970, true},
		{1000, true},
		{1035, true},
		{1036, false},
	} {
		if got := validAccessAuthTime(flow, tc.seconds, at); got != tc.want {
			t.Errorf("forced authentication at %d: got %t, want %t", tc.seconds, got, tc.want)
		}
	}
	flow.Reauth = false
	if !validAccessAuthTime(flow, 0, at) || !validAccessAuthTime(flow, 100, at) || validAccessAuthTime(flow, 1036, at) {
		t.Fatal("normal OIDC accepts a missing or earlier auth_time but rejects a future one")
	}
}

func TestAccessKeyRotation(t *testing.T) {
	old := visitorConfig(t, "https://idp.example.org")
	next := visitorConfig(t, "https://idp.example.org")
	public := func(c config.Config) string {
		key, _ := c.Access.SigningMaterial()
		return string(pem.EncodeToMemory(&pem.Block{Type: "RSA PUBLIC KEY", Bytes: x509.MarshalPKCS1PublicKey(&key.PublicKey)}))
	}
	// The entire public key set can be distributed before rolling out the
	// second private key. The active key appears only once in the JWKS.
	overlap := []string{public(old), public(next)}
	for _, cfg := range []*config.Config{&old, &next} {
		cfg.Access.VerificationKeys = overlap
		if err := cfg.Validate(); err != nil {
			t.Fatal(err)
		}
	}
	var set jose.JSONWebKeySet
	if !bytes.Equal(old.Access.JWKS(), next.Access.JWKS()) || json.Unmarshal(next.Access.JWKS(), &set) != nil || len(set.Keys) != 2 {
		t.Fatal("replicas must publish identical JWKS with two distinct public keys")
	}

	at := time.Now()
	host := "app.example.org"
	p := domain.AccessPolicy{
		Aud: "application",
		AccessSettings: domain.AccessSettings{
			Providers: []string{"company"}, Mode: "authenticated", SessionDuration: "1h", PolicyVersion: 1,
		},
	}
	session := domain.AccessSession{
		ID: "session", Subject: "alice", Sub: "visitor", ProviderID: "company", ExpiresAt: at.Add(time.Hour),
	}
	issue := func(signer, verifier config.AccessConfig) string {
		t.Helper()
		token, _, err := access.IssueSession(signer, p, session, host, at)
		if err != nil {
			t.Fatal(err)
		}
		c, err := access.VerifySession(verifier, p, host, token, at)
		if err != nil || c.Subject != session.Sub {
			t.Fatalf("session rejected by other replica: %v", err)
		}
		assertion, _, err := access.IssueAssertion(signer, c, at)
		if err != nil {
			t.Fatal(err)
		}
		parsed, err := jwt.ParseSigned(assertion, []jose.SignatureAlgorithm{jose.RS256})
		if err != nil {
			t.Fatal(err)
		}
		_, kid := signer.SigningMaterial()
		if parsed.Headers[0].KeyID != kid || parsed.Claims(set, &c) != nil || c.Type != "app" {
			t.Fatal("assertion must be signed by the active key and verifiable via shared JWKS")
		}
		return token
	}
	previous := issue(old.Access, next.Access)
	current := issue(next.Access, old.Access)
	next.Access.VerificationKeys = nil
	if err := next.Validate(); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(next.Access.JWKS(), &set); err != nil || len(set.Keys) != 1 {
		t.Fatal("retired public key still present in JWKS")
	}
	if _, err := access.VerifySession(next.Access, p, host, previous, at); err == nil {
		t.Fatal("retired signing key accepted")
	}
	if _, err := access.VerifySession(next.Access, p, host, current, at); err != nil {
		t.Fatal("active session lost after retiring old public key")
	}
}
