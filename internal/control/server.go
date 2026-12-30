package control

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/krun-dev/krun/internal/adapters/bucketobjects"
	"github.com/krun-dev/krun/internal/adapters/cfcompat"
	identityprovider "github.com/krun-dev/krun/internal/adapters/identity"
	mailer "github.com/krun-dev/krun/internal/adapters/mail"
	"github.com/krun-dev/krun/internal/adapters/storagecredentials"
	"github.com/krun-dev/krun/internal/audit"
	authapp "github.com/krun-dev/krun/internal/auth"
	"github.com/krun-dev/krun/internal/authorization"
	appconfig "github.com/krun-dev/krun/internal/config"
	"github.com/krun-dev/krun/internal/configfile"
	"github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/localize"
	"github.com/krun-dev/krun/internal/runtimeconfig"
	"github.com/krun-dev/krun/internal/securetoken"
	workerapp "github.com/krun-dev/krun/internal/workers"
)

const apiJSONBodyMax = 1 << 20

func body(r *http.Request, value any) error {
	return bodyWithLimit(r, value, apiJSONBodyMax)
}

func bodyWithLimit(r *http.Request, value any, limit int64) error {
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		return problem(415, "INVALID_REQUEST", "application/json required")
	}
	raw, e := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if e != nil || int64(len(raw)) > limit {
		return problem(413, "INVALID_REQUEST", "Request body too large")
	}
	if e = configfile.DecodeJSON(raw, value); e != nil {
		return problem(400, "INVALID_REQUEST", "Invalid or unknown JSON fields")
	}
	return nil
}

type Server struct {
	bucketObjects      *bucketobjects.Client
	storageCredentials *storagecredentials.Registry
	workers            *workerapp.Controller
	Config             appconfig.Config
	Store              *Store
	mux                *http.ServeMux
	cf                 *cfcompat.Server
	routeScopes        map[string]readScopeMode
	internalMux        *http.ServeMux
	accessMux          *http.ServeMux
	providers          map[string]*identityprovider.Provider
	trustedProxies     []*net.IPNet
	sendEmail          func(context.Context, string, string, string) error
	redirectServer     *Server
	runtimeHubOnce     sync.Once
	runtimeHub         *runtimeconfig.ResourceHub
	metrics            *controlMetrics
	cspHeader          string
	shuttingDown       atomic.Bool
}

func (s *Server) BeginShutdown() {
	s.shuttingDown.Store(true)
}

func NewServer(ctx context.Context, c appconfig.Config, store *Store) (*Server, error) {
	if e := c.Validate(); e != nil {
		return nil, e
	}
	if c.Workers != nil && !c.Access.Enabled && store != nil {
		active, err := store.HasProtectedEnvironments(ctx)
		if err != nil {
			return nil, err
		}
		if active {
			return nil, errors.New("access.enabled is required while protected environments exist")
		}
	}
	s := &Server{
		Config:    c,
		Store:     store,
		providers: map[string]*identityprovider.Provider{},
		metrics:   newControlMetrics(),
	}
	for _, cidr := range c.TrustedProxyCIDRs {
		_, network, _ := net.ParseCIDR(cidr) // Config.Validate already checked it.
		s.trustedProxies = append(s.trustedProxies, network)
	}
	s.sendEmail = mailer.New(c).Send
	client := identityprovider.NewHTTPClient(c)
	for _, pc := range c.Providers {
		if !pc.IsEnabled() {
			continue
		}
		p, e := identityprovider.New(ctx, c, pc, client)
		if e != nil {
			return nil, e
		}
		s.providers[pc.ID] = p
	}
	activeProviders := make([]appconfig.ProviderConfig, 0, len(s.providers))
	for _, provider := range s.providers {
		activeProviders = append(activeProviders, provider.Config)
	}
	if err := s.authApplication().RegisterSources(ctx, activeProviders); err != nil {
		return nil, err
	}
	if c.Workers != nil {
		var credentialErr error
		s.storageCredentials, credentialErr = storagecredentials.NewRegistry(c.Workers.ObjectStorage)
		if credentialErr != nil {
			return nil, credentialErr
		}
		s.bucketObjects = bucketobjects.New(c.Workers.ObjectStorage, s.storageCredentials)
		if err := workerapp.EnsureWorkerConfigCatalogue(ctx, store, c.Workers); err != nil {
			return nil, err
		}
		var err error
		s.workers, err = newWorkersController(s)
		if err != nil {
			return nil, err
		}
	}
	s.initCloudflare()
	s.cspHeader = s.consoleContentSecurityPolicy()
	s.routes()
	s.initRedirectServer()
	return s, nil
}

func (s *Server) initCloudflare() {
	s.cf = &cfcompat.Server{
		Objects:     func() *bucketobjects.Client { return s.bucketObjects },
		Config:      &s.Config,
		Store:       s.Store,
		Workers:     s.workers,
		Application: s.workerApplication,
		IAM:         s.iam,
		DecodeBody:  body,
		ReadCredentials: func(r *http.Request) (cfcompat.Credentials, error) {
			credentials, err := s.readCredentials(r)
			return cfCredentials(credentials), err
		},
		ResolveAccount: s.resolveCloudflareAccount,
		ScopedRequest: func(r *http.Request, credentials cfcompat.Credentials) (*http.Request, error) {
			return s.scopedRequest(r, controlCredentials(credentials))
		},
		ProtectedPrincipal: func(st *State, credentials cfcompat.Credentials, r *http.Request, sessionOnly bool) (Principal, error) {
			return s.protectedPrincipal(st, controlCredentials(credentials), r, sessionOnly)
		},
		ProtectedIAM: func(sessionOnly bool, fn cfcompat.Endpoint) http.HandlerFunc {
			return s.protected(sessionOnly, endpoint(fn))
		},
		ProtectedWorkers: func(sessionOnly bool, limit int64, fn cfcompat.Endpoint) http.HandlerFunc {
			return s.protectedWorkersWithBodyLimit(sessionOnly, limit, func(st *State, p Principal, r *http.Request) (any, int, error) {
				return fn(st, p, r)
			})
		},
		Require:        s.require,
		WorkerTarget:   s.workerTarget,
		OrgTarget:      s.resourceContainer,
		ResourceTarget: s.resourceTarget,
		CheckRateLimit: s.checkRateLimit,
		InvalidateAccess: func(workerID, env string) {
			s.runtimeResources().Invalidate(domain.ResourceRef{Kind: "access_policy", ID: workerID + "/" + env})
		},
		JSON:       s.json,
		WriteError: s.writeError,
	}
}

func (s *Server) routes() {
	m := newRecordingMux()
	s.mux = m.mux
	none := m.scoped(scopeNone)
	actor := m.scoped(scopeActor)
	liveHandler := func(w http.ResponseWriter, _ *http.Request) {
		s.json(w, 200, map[string]string{"status": "ok"})
	}
	readyHandler := func(w http.ResponseWriter, r *http.Request) {
		if s.shuttingDown.Load() {
			s.writeError(w, r, problem(503, "CONTROL_SHUTTING_DOWN", "Control service is shutting down"))
			return
		}
		if e := s.Store.Ping(r.Context()); e != nil {
			s.writeError(w, r, e)
			return
		}
		s.json(w, 200, map[string]string{"status": "ok"})
	}
	none.HandleFunc("GET /api/healthz", readyHandler)
	none.HandleFunc("GET /api/livez", liveHandler)
	none.HandleFunc("GET /api/readyz", readyHandler)
	none.HandleFunc("GET /api/auth/providers", s.providersHandler)
	none.HandleFunc("POST /api/auth/csrf", s.csrfHandler)
	none.HandleFunc("POST /api/auth/{provider}/login", s.loginHandler)
	none.HandleFunc("POST /api/auth/{provider}/email/code", s.emailCodeHandler)
	none.HandleFunc("POST /api/auth/{provider}/email/verify", s.emailVerifyHandler)
	none.HandleFunc("GET /api/auth/{provider}/callback", s.callbackHandler)
	actor.HandleFunc("GET /api/auth/me", s.protected(false, s.me))
	actor.HandleFunc("POST /api/auth/logout", s.protected(true, s.logout))
	s.oauthRoutes(m)
	s.apiRoutes(m)
	s.workersRoutes(m)
	s.cloudflareRoutes(m)
	none.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) { s.writeError(w, r, s.notFoundForRequest(r)) })
	s.routeScopes = m.scopes
	s.internalMux = http.NewServeMux()
	s.internalMux.HandleFunc("GET /healthz", readyHandler)
	s.internalMux.HandleFunc("GET /api/internal/healthz", readyHandler)
	s.internalMux.HandleFunc("GET /livez", liveHandler)
	s.internalMux.HandleFunc("GET /api/internal/livez", liveHandler)
	s.internalMux.HandleFunc("GET /readyz", readyHandler)
	s.internalMux.HandleFunc("GET /api/internal/readyz", readyHandler)
	s.internalMux.HandleFunc("GET /metrics", s.metricsHandler)
	s.internalMux.HandleFunc("GET /api/internal/metrics", s.metricsHandler)
	if s.Config.Workers != nil {
		s.internalMux.HandleFunc("POST /api/internal/workers/access/static", s.workerAccessStatic)
		if s.Config.Access.Enabled {
			s.accessRoutes()
		}
		s.internalMux.HandleFunc("GET /api/internal/workers/config/watch", s.workerRuntimeResourceWatch)
		s.internalMux.HandleFunc("POST /api/internal/workers/static-assets/{prefix}/{organization}/{worker}/{digest}/credentials", s.workerRuntimeStaticAssetCredentials)
		s.internalMux.HandleFunc("GET /api/internal/workers/versions/{version}/assets", s.workerRuntimeVersionAssets)
		s.internalMux.HandleFunc("POST /api/internal/workers/versions/{version}/assets/credentials", s.workerRuntimeAssetCredentials)
		s.internalMux.HandleFunc("GET /api/internal/workers/versions/{version}/secrets", s.workerRuntimeVersionSecrets)
		s.internalMux.HandleFunc("GET /api/internal/workers/versions/{version}/hyperdrive-direct", s.workerRuntimeHyperdrive)
		s.internalMux.HandleFunc("POST /api/internal/workers/versions/{version}/bindings/{binding}/credentials", s.workerRuntimeStorageCredentials)
		s.internalMux.HandleFunc("GET /api/internal/workers/artifacts/{artifact}", s.workerRuntimeArtifact)
		s.internalMux.HandleFunc("POST /api/internal/workers/version-overrides/authorize", s.workerRuntimeAuthorizeOverride)
		s.internalMux.HandleFunc("/api/internal/workers/service-invoke/{caller}/{binding}", s.workerRuntimeServiceInvoke)
		s.internalMux.HandleFunc("GET /api/internal/workers/service-descriptor/{version}", s.workerRuntimeServiceDescriptor)
	}
	s.internalMux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) { s.writeError(w, r, notFound()) })
	if s.Config.MergedDeployment {
		proxy := s.mergedRuntimeProxy()
		none.Handle("/api/internal/workers", proxy)
		none.Handle("/api/internal/workers/", proxy)
	}
	if s.Config.StaticDir == "" {
		none.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { s.writeError(w, r, s.notFoundForRequest(r)) })
		return
	}
	staticRoot := s.Config.StaticDir
	// The deployable frontend is deliberately isolated under dist/console so
	// uploading the console cannot accidentally include server binaries or
	// other repository output. For local all-in-one serving, accept the build
	// root (dist) and descend into that static artifact automatically.
	if _, err := os.Stat(filepath.Join(staticRoot, "index.html")); errors.Is(err, os.ErrNotExist) {
		consoleRoot := filepath.Join(staticRoot, "console")
		if _, consoleErr := os.Stat(filepath.Join(consoleRoot, "index.html")); consoleErr == nil {
			staticRoot = consoleRoot
		}
	}
	root := os.DirFS(staticRoot)
	files := http.FileServerFS(consoleFS{
		FS:     root,
		origin: strings.TrimSuffix(s.Config.PublicURL, "/"),
	})
	var docsPolicy string
	if image := docsCommunityImage(root); image != "" {
		docsPolicy = s.consolePolicyWithImage(image)
	}
	publicOrigin, _ := url.Parse(s.Config.PublicURL)
	redirect := s.consoleDomainRedirect(publicOrigin)
	none.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if isMistypedCloudflarePath(r.URL.Path) {
			s.writeError(w, r, s.notFoundForRequest(r))
			return
		}
		if r.Method != "GET" && r.Method != "HEAD" {
			s.writeError(w, r, notFound())
			return
		}
		if redirect != nil && redirect(w, r) {
			return
		}
		if s.Config.Development && r.Host != publicOrigin.Host {
			target := s.Config.PublicURL + r.URL.EscapedPath()
			if r.URL.RawQuery != "" {
				target += "?" + r.URL.RawQuery
			}
			w.Header().Set("Cache-Control", "no-store")
			http.Redirect(w, r, target, http.StatusSeeOther)
			return
		}
		if docsPolicy != "" && strings.HasPrefix(r.URL.Path, "/docs/") {
			w.Header().Set("Content-Security-Policy", docsPolicy)
		}
		files.ServeHTTP(w, r)
	})
}

func (s *Server) notFoundForRequest(r *http.Request) error {
	if isMistypedCloudflarePath(r.URL.Path) {
		return problem(404, "RESOURCE_NOT_FOUND", "Resource not found. For Cloudflare-compatible APIs (Wrangler/cf), set CLOUDFLARE_API_BASE_URL to <origin>/api/v1/cloudflare/client/v4")
	}
	return notFound()
}

func isMistypedCloudflarePath(path string) bool {
	if strings.HasPrefix(path, "/api/v1/cloudflare/") && !strings.HasPrefix(path, "/api/v1/cloudflare/client/v4/") {
		return true
	}
	return strings.HasPrefix(path, "/accounts/") ||
		strings.HasPrefix(path, "/client/v4/") ||
		strings.HasPrefix(path, "/api/cloudflare/")
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if s.accessMux != nil && sameOriginHost(r.Host, s.Config.Access.PublicURL) {
		s.serveAccess(w, r)
		return
	}
	if s.redirectServer != nil && sameOriginHost(r.Host, s.redirectServer.Config.PublicURL) {
		s.redirectServer.ServeHTTP(w, r)
		return
	}
	w.Header().Set("Content-Language", localize.RequestLanguage(r.Header.Get("Accept-Language")))
	w.Header().Add("Vary", "Accept-Language")
	r.Header.Set("X-Krun-Request-ID", randomID("req"))
	w.Header().Set("X-Request-ID", r.Header.Get("X-Krun-Request-ID"))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	csp := s.cspHeader
	if csp == "" {
		csp = s.consoleContentSecurityPolicy()
	}
	w.Header().Set("Content-Security-Policy", csp)
	if strings.HasPrefix(r.URL.Path, "/api/") {
		w.Header().Set("Cache-Control", "no-store")
	}
	s.metrics.observe("public", w, func(rw http.ResponseWriter) {
		s.serveWithLogging("public", rw, r, s.mux.ServeHTTP)
	})
}

// serveInternal fronts the runtime-only listener: /api/internal/* only, never static files.
func (s *Server) serveInternal(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("X-Krun-Request-ID") == "" {
		r.Header.Set("X-Krun-Request-ID", randomID("req"))
	}
	w.Header().Set("X-Request-ID", r.Header.Get("X-Krun-Request-ID"))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	s.metrics.observe("internal", w, func(rw http.ResponseWriter) {
		s.serveWithLogging("internal", rw, r, s.internalMux.ServeHTTP)
	})
}

func (s *Server) json(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if status != 204 {
		_ = json.NewEncoder(w).Encode(v)
	}
}

func (s *Server) writeError(w http.ResponseWriter, r *http.Request, e error) {
	a := &APIError{Status: 503, Code: "AUTHORIZATION_UNAVAILABLE", Message: "Control service unavailable"}
	var target *APIError
	if errors.As(e, &target) {
		a = target
		if a.HTTPStatus() >= 500 {
			slog.Error(
				"api error",
				"code", a.Code,
				"message", a.Message,
				"status", a.HTTPStatus(),
				"request_id", r.Header.Get("X-Krun-Request-ID"),
				"method", r.Method,
				"path", r.URL.Path,
			)
		}
	} else {
		// Keep internal details out of the response, but preserve enough server-side
		// context to correlate a generic 503 with the actual storage/runtime error.
		slog.Error("request failed", "error", e, "request_id", r.Header.Get("X-Krun-Request-ID"), "method", r.Method, "path", r.URL.Path)
	}
	recordRequestErrorCode(w, a.Code)
	s.json(w, a.HTTPStatus(), map[string]any{"error": map[string]string{"code": a.Code, "message": localize.Text(localize.RequestLanguage(r.Header.Get("Accept-Language")), a.Message)}, "request_id": r.Header.Get("X-Krun-Request-ID")})
}

func (s *Server) secureCookies() bool {
	scheme, _, _ := strings.Cut(s.Config.PublicURL, "://")
	return strings.EqualFold(scheme, "https")
}

func (s *Server) cookieName(kind string) string {
	if !s.secureCookies() {
		return "krun_dev_" + kind
	}
	return "__Host-krun_" + kind
}

func (s *Server) setCookie(w http.ResponseWriter, kind, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: s.cookieName(kind), Value: value, Path: "/", HttpOnly: true, Secure: s.secureCookies(), SameSite: http.SameSiteLaxMode, MaxAge: maxAge})
}

func (s *Server) cookie(r *http.Request, kind string) string {
	c, e := r.Cookie(s.cookieName(kind))
	if e != nil {
		return ""
	}
	return c.Value
}

func (s *Server) validCSRF(r *http.Request, expected string) bool {
	if !matchesBrowserOrigin(r, s.Config.PublicURL) {
		return false
	}
	value := r.Header.Get("X-CSRF-Token")
	if value == "" && strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") {
		value = r.FormValue("csrf_token")
	}
	return value != "" && expected != "" && subtle.ConstantTimeCompare([]byte(value), []byte(expected)) == 1
}

func (s *Server) sourceEnabled(source string) bool {
	for _, p := range s.providers {
		if p.Config.Source == source {
			return true
		}
	}
	return false
}

// credentials are the single-row lookups resolved before the IAM snapshot is
// loaded. Keeping them separate is what makes an authenticated read cost one
// session lookup instead of a whole-document write.
type authCredentials struct {
	session     Session
	sessionHash string
	hasSession  bool
	isKey       bool
	keyID       string
	keyOwner    string
	hasKeyOwner bool
	keyRevision int
}

func (s *Server) readCredentials(r *http.Request) (authCredentials, error) {
	c := authCredentials{}
	cookie := s.cookie(r, "session")
	auth := r.Header.Get("Authorization")
	if len(r.Header.Values("Authorization")) > 1 {
		return c, problem(400, "AMBIGUOUS_CREDENTIAL", "Use one credential")
	}
	if cookie != "" && auth != "" {
		return c, problem(400, "AMBIGUOUS_CREDENTIAL", "Use one credential")
	}
	token := cookie
	if auth != "" {
		if !strings.HasPrefix(auth, "Bearer ") || strings.Count(auth, " ") != 1 {
			return c, problem(401, "UNAUTHENTICATED", "Authentication required")
		}
		token = strings.TrimPrefix(auth, "Bearer ")
	}
	switch {
	case strings.HasPrefix(token, "krun_key_"):
		c.isKey = true
		keyID, owner, revision, ok, err := s.Store.APIKeyCredential(r.Context(), digest(token))
		if err != nil {
			return c, err
		}
		if ok {
			c.keyID = keyID
			c.keyOwner = owner
			c.hasKeyOwner = true
			c.keyRevision = revision
		}
	case token != "":
		tokenHash := digest(token)
		session, ok, err := s.Store.SessionByHash(r.Context(), tokenHash)
		if err != nil {
			return c, err
		}
		c.session, c.hasSession = session, ok
		c.sessionHash = tokenHash
	}
	return c, nil
}

// authenticate resolves credentials against the loaded IAM state. It performs
// no writes: refreshing last-seen is a separate throttled statement issued by
// protected() only after the request succeeds.
func (s *Server) authenticate(st *State, c authCredentials, r *http.Request) (Principal, error) {
	return s.authApplication().Authenticate(st, authapp.Credentials{IsKey: c.isKey, HasSession: c.hasSession, Bearer: r.Header.Get("Authorization") != "", KeyID: c.keyID, KeyRevision: c.keyRevision, Session: c.session})
}

type endpoint func(*State, Principal, *http.Request) (any, int, error)

// Shared credential and CSRF checks for handlers that use a state transaction.
func (s *Server) protectedPrincipal(st *State, c authCredentials, r *http.Request, sessionOnly bool) (Principal, error) {
	principal, err := s.authenticate(st, c, r)
	if err != nil {
		return Principal{}, err
	}
	if c.session.OAuthGrant != "" && !strings.Contains(" "+c.session.OAuthScope+" ", " krun:control ") && !strings.HasPrefix(r.URL.Path, cfPrefix+"/") && r.URL.Path != "/api/auth/me" && r.URL.Path != "/api/auth/logout" {
		return Principal{}, forbidden()
	}
	if principal.Key != nil && principal.Key.ScopeKind == "workspace" {
		path := r.URL.Path
		discovery := r.Method == http.MethodGet && (path == "/api/auth/me" ||
			path == "/api/v1/me/workspaces" || path == cfPrefix+"/accounts" ||
			path == cfPrefix+"/user/tokens/verify")
		// Zone routes resolve their synthetic Zone ID by looking up the
		// hostname permissions of each visible account.
		zoneRoute := path == cfPrefix+"/zones" || strings.HasPrefix(path, cfPrefix+"/zones/")
		if !discovery && !zoneRoute && r.PathValue("workspace") != principal.Key.Workspace {
			return Principal{}, notFound()
		}
	}
	if sessionOnly && principal.Kind == "api_key" {
		return Principal{}, forbidden()
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead && principal.Kind == "session" {
		if !c.hasSession || !s.validCSRF(r, c.session.CSRF) {
			return Principal{}, problem(403, "CSRF_INVALID", "CSRF verification failed")
		}
	}
	return principal, nil
}

func (s *Server) protected(sessionOnly bool, fn endpoint) http.HandlerFunc {
	return s.protectedWith(sessionOnly, PartitionIAM, PartitionIAM, apiJSONBodyMax, fn)
}

func (s *Server) protectedWorkersWithBodyLimit(sessionOnly bool, bodyLimit int64, fn endpoint) http.HandlerFunc {
	return s.protectedWith(sessionOnly, PartitionAll, PartitionWorkers, bodyLimit, fn)
}

func (s *Server) protectedWith(sessionOnly bool, load, persist StatePartition, bodyLimit int64, fn endpoint) http.HandlerFunc {
	return s.protectedHandler(sessionOnly, load, persist, bodyLimit, fn, nil)
}

type mutation func(context.Context, func(*State) error) error

func (s *Server) protectedHandler(sessionOnly bool, load, persist StatePartition, bodyLimit int64, fn endpoint, write mutation) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, e := s.readCredentials(r)
		if e != nil {
			s.writeError(w, r, e)
			return
		}
		// Credential lookups above are single-row indexed reads. Reject a
		// missing or unknown credential before reading a potentially slow body
		// or loading an IAM/Workers snapshot.
		if !c.hasSession && c.keyID == "" {
			s.writeError(w, r, problem(401, "UNAUTHENTICATED", "Authentication required"))
			return
		}
		r, e = s.scopedRequest(r, c)
		if e != nil {
			s.writeError(w, r, e)
			return
		}
		// Read the bounded request outside the state transaction; slow clients
		// must not hold a database transaction open.
		var raw []byte
		if r.Body != nil && r.Method != "GET" && r.Method != "HEAD" {
			raw, e = io.ReadAll(io.LimitReader(r.Body, bodyLimit+1))
			if e != nil {
				var timeout net.Error
				if errors.As(e, &timeout) && timeout.Timeout() {
					s.writeError(w, r, problem(408, "REQUEST_TIMEOUT", "Request body upload timed out"))
				} else {
					s.writeError(w, r, problem(400, "INVALID_REQUEST", "Could not read request body"))
				}
				return
			}
			if int64(len(raw)) > bodyLimit {
				s.writeError(w, r, problem(413, "INVALID_REQUEST", "Request body too large"))
				return
			}
		}
		// A read must never write, including on authorization denial.
		requestPersist := persist
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			requestPersist = 0
		}
		var out any
		status := 200
		var appErr error
		apply := func(st *State) error {
			// A retried creation needs both a fresh principal and the original body.
			if raw != nil {
				r.Body = io.NopCloser(bytes.NewReader(raw))
			}
			p, e := s.protectedPrincipal(st, c, r, sessionOnly)
			if e != nil {
				appErr = e
				return nil
			}
			if requestPersist == 0 {
				p = authorization.ForReadSnapshot(st, p)
			}
			out, status, appErr = fn(st, p, r)
			if appErr != nil {
				if r.Method != http.MethodGet && r.Method != http.MethodHead && !hasDeniedAudit(st.PendingAudits) {
					s.audit(st, p, r, failedRequestAuditAction(r), r.PathValue("org"), false)
				}
			}
			return appErr
		}
		var err error
		if write != nil && requestPersist != 0 {
			err = write(r.Context(), apply)
		} else {
			err = s.Store.Mutate(r.Context(), load, requestPersist, apply)
		}
		if err != nil {
			appErr = err
		}
		if deferred, ok := out.(deferredRunner); ok && appErr == nil {
			out, status, appErr = deferred.Run(r.Context())
		}
		if appErr != nil {
			s.writeError(w, r, appErr)
			return
		}
		// Last-seen is best-effort and throttled; skip the database update
		// completely when the loaded session timestamp is still within the
		// throttle window.
		if c.hasSession && (c.session.Seen.IsZero() || now().Sub(c.session.Seen) >= sessionTouchThrottle) {
			if e := s.Store.TouchSession(r.Context(), c.sessionHash); e != nil && r.Context().Err() == nil {
				slog.Warn("session touch failed", "error", e)
			}
		}
		if r.URL.Path == "/api/auth/logout" {
			s.setCookie(w, "session", "", -1)
		}
		if redirect, ok := out.(repositoryBrowserRedirect); ok {
			s.setCookie(w, "browser", redirect.browserToken, 900)
			http.Redirect(w, r, redirect.url, http.StatusSeeOther)
			return
		}
		if redirect, ok := out.(objectRedirect); ok {
			w.Header().Set("Cache-Control", "private, no-store")
			w.Header().Set("Referrer-Policy", "no-referrer")
			http.Redirect(w, r, string(redirect), http.StatusFound)
			return
		}
		if result, ok := out.(buildLogResponse); ok {
			w.Header().Set("Cache-Control", "private, no-store")
			if result.active {
				w.Header().Set("X-Log-Poll-Interval", "10")
			}
			out = result.body
		}
		if data, ok := out.(auditCSVResponse); ok {
			w.Header().Set("Content-Type", "text/csv; charset=utf-8")
			w.Header().Set("Content-Disposition", `attachment; filename="krun-audit.csv"`)
			w.WriteHeader(status)
			_, _ = w.Write(data)
			return
		}
		s.json(w, status, out)
	}
}

func (s *Server) audit(st *State, p Principal, r *http.Request, action, target string, allowed bool) {
	audit.Record(st, p, r.Header.Get("X-Krun-Request-ID"), action, target, allowed)
}

func hasDeniedAudit(entries []Audit) bool {
	for _, entry := range entries {
		if !entry.Allowed {
			return true
		}
	}
	return false
}

func failedRequestAuditAction(r *http.Request) string {
	pattern := strings.TrimSpace(r.Pattern)
	if pattern == "" {
		return r.Method + " " + r.URL.Path
	}
	if strings.HasPrefix(pattern, r.Method+" ") {
		return pattern
	}
	return r.Method + " " + pattern
}

func (s *Server) require(st *State, p Principal, r *http.Request, action string, t Target) error {
	d, e := Authorize(st, p, action, t)
	if e != nil {
		return e
	}
	// Reads, including denials, never append audit rows. A caller can otherwise
	// turn an inexpensive forbidden GET into an unbounded database write path.
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		s.audit(st, p, r, action, t.ID, d.Allowed)
	}
	if !d.Allowed {
		if d.Reason == "WORKSPACE_REQUIRED" && action == "worker.create" {
			return problem(http.StatusForbidden, "WORKSPACE_REQUIRED", "Create the Worker in a workspace. Use krun workspace list to find its ID.")
		}
		return forbidden()
	}
	return nil
}

func (s *Server) checkRateLimit(r *http.Request) error {
	exceeded, err := s.Store.RateLimitExceeded(r.Context(), "auth", s.clientIP(r), time.Minute, 120)
	if err != nil {
		return err
	}
	if exceeded {
		return problem(429, "RATE_LIMITED", "Try again later")
	}
	return nil
}

func (s *Server) trustedProxy(ip net.IP) bool {
	for _, network := range s.trustedProxies {
		if network.Contains(ip) {
			return true
		}
	}
	return false
}

func requestPeerHost(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func (s *Server) clientIP(r *http.Request) string {
	host := requestPeerHost(r)
	if s.trustedProxy(net.ParseIP(host)) {
		if ip := s.forwardedClientIP(r.Header.Values("X-Forwarded-For")); ip != nil {
			return ip.String()
		}
	}
	return host
}

// forwardedClientIP walks a trusted forwarding chain from the nearest hop
// toward the browser. A malformed chain is ignored in full.
func (s *Server) forwardedClientIP(values []string) net.IP {
	raw := strings.Join(values, ",")
	parts := strings.Split(raw, ",")
	chain := make([]net.IP, 0, len(parts))
	for _, part := range parts {
		ip := net.ParseIP(strings.TrimSpace(part))
		if ip == nil {
			return nil
		}
		chain = append(chain, ip)
	}
	for i := len(chain) - 1; i >= 0; i-- {
		if !s.trustedProxy(chain[i]) || i == 0 {
			return chain[i]
		}
	}
	return nil
}

// cleanup is gone from the request path: expired sessions, browsers and login
// transactions are deleted by the background retention loop in retention.go.
func (s *Server) me(st *State, p Principal, r *http.Request) (any, int, error) {
	// A workspace key represents a machine, not the user who issued it.
	if key := p.Key; key != nil && key.ScopeKind == "workspace" {
		return map[string]string{
			"credential_kind": p.Kind,
			"scope_kind":      key.ScopeKind,
			"workspace_id":    key.Workspace,
			"key_id":          key.ID,
		}, http.StatusOK, nil
	}
	return map[string]any{"user": p.User, "credential_kind": p.Kind, "system_admin": isAdmin(st, p.User, ""), "revision": st.Revision, "workers_configured": s.Config.Workers != nil, "hyperdrive_configured": s.Config.Workers != nil && s.Config.Workers.SecretsActiveKey != ""}, 200, nil
}

// logout deletes this session row and bumps the browser generation so a
// concurrent login cannot be replayed onto the just-closed browser.
func (s *Server) logout(st *State, p Principal, r *http.Request) (any, int, error) {
	return nil, 204, s.authApplication().Logout(r.Context(), st, p, digest(s.cookie(r, "browser")), r.Header.Get("X-Krun-Request-ID"))
}

func (s *Server) providersHandler(w http.ResponseWriter, r *http.Request) {
	out := []map[string]string{}
	for _, pc := range s.Config.Providers {
		if !pc.IsEnabled() {
			continue
		}
		out = append(out, map[string]string{"id": pc.ID, "type": pc.Type, "name": pc.Name})
	}
	s.json(w, 200, map[string]any{"providers": out, "development": s.Config.Development, "organization_self_service": s.Config.OrganizationSelfService})
}

// csrfHandler issues the token a browser needs before a mutating request. It
// touches only the session or browser row involved.
func (s *Server) csrfHandler(w http.ResponseWriter, r *http.Request) {
	if !matchesBrowserOrigin(r, s.Config.PublicURL) {
		s.writeError(w, r, problem(403, "CSRF_INVALID", "CSRF verification failed"))
		return
	}
	browser := s.cookie(r, "browser")
	out, err := s.authApplication().CSRF(r.Context(), digest(s.cookie(r, "session")), digest(browser), s.clientIP(r))
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	if out.BrowserToken != "" {
		s.setCookie(w, "browser", out.BrowserToken, 900)
	} else if browser == "" {
		// A signed-in browser can outlive its binding cookie. Give it a new
		// binding before the console submits a repository connection request.
		s.setCookie(w, "browser", securetoken.Random(), 900)
	}
	s.json(w, 200, map[string]string{"csrf_token": out.Token})
}

type ServerRole string

const (
	RoleAll     ServerRole = "all"
	RoleAPI     ServerRole = "api"
	RoleRuntime ServerRole = "runtime"
	RoleAccess  ServerRole = "access"
)

func ParseServerRole(raw string) (ServerRole, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", string(RoleAll):
		return RoleAll, nil
	case string(RoleAPI):
		return RoleAPI, nil
	case string(RoleAccess):
		return RoleAccess, nil
	case string(RoleRuntime):
		return RoleRuntime, nil
	default:
		return "", fmt.Errorf("invalid role %q; use all, api, access or runtime", raw)
	}
}

func validateServerRole(c appconfig.Config, role ServerRole) error {
	switch role {
	case RoleAll, RoleAPI, RoleAccess, RoleRuntime:
	default:
		return fmt.Errorf("invalid role %q; use all, api, access or runtime", role)
	}
	if (role == RoleAPI || role == RoleAccess) && c.MergedDeployment {
		return errors.New("merged_deployment requires role=all")
	}
	if c.Workers == nil || c.InternalListen == "" {
		return errors.New("krun-server requires workers configuration and internal_listen")
	}
	if _, err := c.Workers.WorkerSecretKey(c.Workers.SecretsActiveKey); err != nil {
		return errors.New("krun-server requires workers.secrets_active_key and a matching encryption key in workers.secrets_keys")
	}
	return nil
}

// accessOnly keeps visitor login and the platform probes live while
// management writers are drained. Never route a management request via
// the normal mux based on a path prefix or HTTP method alone.
func (s *Server) accessOnly(w http.ResponseWriter, r *http.Request) {
	if s.accessMux != nil && sameOriginHost(r.Host, s.Config.Access.PublicURL) {
		s.serveAccess(w, r)
		return
	}
	switch r.URL.Path {
	case "/api/readyz", "/api/livez", "/api/healthz":
		s.ServeHTTP(w, r)
		return
	}
	w.Header().Set("Retry-After", "10")
	s.writeError(w, r, problem(http.StatusServiceUnavailable, "CONTROL_DRAINED", "Management is temporarily paused for a schema upgrade"))
}

func buildHTTPServers(handler *Server, c appconfig.Config, role ServerRole) []*http.Server {
	var servers []*http.Server
	if role == RoleAll || role == RoleAPI || role == RoleAccess {
		var public http.Handler = handler
		if role == RoleAccess {
			public = http.HandlerFunc(handler.accessOnly)
		}
		servers = append(servers, &http.Server{
			Addr:              c.Listen,
			Handler:           public,
			ReadHeaderTimeout: 5 * time.Second,
			ReadTimeout:       20 * time.Second,
			WriteTimeout:      25 * time.Second,
			IdleTimeout:       60 * time.Second,
			MaxHeaderBytes:    32 << 10,
		})
	}
	if (role == RoleAll || role == RoleRuntime) && c.InternalListen != "" {
		servers = append(servers, &http.Server{
			Addr:              c.InternalListen,
			Handler:           http.HandlerFunc(handler.serveInternal),
			ReadHeaderTimeout: 5 * time.Second,
			ReadTimeout:       30 * time.Second,
			WriteTimeout:      35 * time.Second,
			IdleTimeout:       60 * time.Second,
			MaxHeaderBytes:    32 << 10,
		})
	}
	return servers
}

func ServeWithRole(ctx context.Context, c appconfig.Config, role ServerRole) error {
	if err := validateServerRole(c, role); err != nil {
		return err
	}
	runCtx, cancelRun := context.WithCancel(ctx)
	defer cancelRun()
	store, e := openRoleStore(ctx, c, role)
	if e != nil {
		return e
	}
	defer store.Close()
	handler, e := NewServer(runCtx, c, store)
	if e != nil {
		return e
	}
	runControlLoops := role == RoleAll || role == RoleAPI
	workersDone := make(chan struct{})
	if runControlLoops && handler.workers != nil {
		go func() {
			defer close(workersDone)
			handler.workers.Run(runCtx)
		}()
	} else {
		close(workersDone)
	}
	retentionCtx, stopRetention := context.WithCancel(runCtx)
	retentionDone := make(chan struct{})
	if runControlLoops {
		go func() {
			defer close(retentionDone)
			// Session / login expiry and every per-build, per-version row is pruned
			// here instead of on the request path.
			retain(retentionCtx, store, time.Minute)
		}()
	} else {
		close(retentionDone)
	}
	servers := buildHTTPServers(handler, c, role)
	if role == RoleRuntime {
		fmt.Printf("krun runtime control server: %s\n", c.InternalListen)
	} else {
		fmt.Print(localize.Format(localize.Language(ctx), "krun control server: %s/\n", c.PublicURL))
	}
	go func() {
		<-runCtx.Done()
		handler.BeginShutdown()
	}()
	err := serveHTTPServers(runCtx, servers)
	// Stop every background user of the Store before its deferred Close runs.
	// A listener bind failure follows the same order as a normal shutdown.
	cancelRun()
	stopRetention()
	<-retentionDone
	<-workersDone
	return err
}

// serveHTTPServers treats every configured listener as required. In
// particular, a failed internal runtime listener must fail the process instead
// of leaving a superficially healthy public server with a broken data plane.
func serveHTTPServers(ctx context.Context, servers []*http.Server) error {
	errCh := make(chan error, len(servers))
	var wg sync.WaitGroup
	for _, srv := range servers {
		wg.Add(1)
		go func(srv *http.Server) {
			defer wg.Done()
			err := srv.ListenAndServe()
			if errors.Is(err, http.ErrServerClosed) {
				err = nil
			}
			if err != nil {
				err = fmt.Errorf("listen %s: %w", srv.Addr, err)
			}
			errCh <- err
		}(srv)
	}
	var result error
	select {
	case <-ctx.Done():
	case result = <-errCh:
		if result == nil && ctx.Err() == nil {
			result = errors.New("HTTP listener stopped unexpectedly")
		}
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	for _, srv := range servers {
		_ = srv.Shutdown(shutdown)
	}
	cancel()
	wg.Wait()
	return result
}
