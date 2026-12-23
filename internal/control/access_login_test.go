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

// Use a TLS IdP with discovery, signed ID tokens, remote JWKS and PKCE, without
// exposing any endpoint or credential outside the local test process.
func newVisitorFixture(t *testing.T) *visitorFixture {
	t.Helper()
	store, workers, controller, host := seedRuntimeResourceSite(t)
	v := &visitorFixture{t: t}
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
				"jwks_uri": origin + "/certs", "id_token_signing_alg_values_supported": []string{"RS256"},
			})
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
			json.NewEncoder(w).Encode(map[string]any{"access_token": securetoken.Random(), "id_token": raw, "token_type": "Bearer"})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(idp.Close)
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
		Issuer: idp.URL, ClientID: "visitor", ClientSecret: securetoken.Random()}}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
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
	err = store.ChangeAccess(t.Context(), "site-000002", "production", storage.AccessChange{Actor: "admin", Action: "update", Settings: settings})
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
	change.Actor = "admin"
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
	match := regexp.MustCompile(`name="state" value="([^"]+)"`).FindStringSubmatch(page.Body.String())
	if len(match) != 2 {
		v.t.Fatal("missing CLI confirmation")
	}
	confirmed := v.page(v.server.Config.Access.PublicURL+accessPrefix+"approve", url.Values{"state": {match[1]}}, page.Result().Cookies()[0], 303)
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
