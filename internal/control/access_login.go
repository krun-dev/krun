package control

import (
	"errors"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/krun-dev/krun/internal/access"
	identity "github.com/krun-dev/krun/internal/adapters/identity"
	"github.com/krun-dev/krun/internal/config"
	"github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/securetoken"
)

const accessPrefix = "/cdn-cgi/access/"
const accessSSO = "__Host-krun_access_sso"

func (s *Server) accessRoutes() {
	for _, operation := range []string{"start", "exchange", "identity", "assertion"} {
		s.internalMux.HandleFunc("POST /api/internal/workers/access/"+operation, s.accessInternal(operation))
	}

	// The console router never exposes these endpoints. The authentication
	// host has a separate allowlist and no static or management API fallback.
	m := http.NewServeMux()
	m.HandleFunc("GET "+accessPrefix+"certs", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "public, max-age=60")
		_, _ = w.Write(s.Config.Access.JWKS())
	})
	m.HandleFunc("GET "+accessPrefix+"login", s.accessPage(s.accessLogin))
	m.HandleFunc("GET "+accessPrefix+"callback/{provider}", s.accessPage(s.accessCallback))
	m.HandleFunc("POST "+accessPrefix+"approve", s.accessPage(s.accessApprove))
	m.HandleFunc("GET "+accessPrefix+"logout", s.accessPage(s.accessLogout))
	m.HandleFunc("POST "+accessPrefix+"logout", s.accessPage(s.accessLogout))
	s.accessMux = m
}

func (s *Server) serveAccess(w http.ResponseWriter, r *http.Request) {
	r.Header.Set("X-Krun-Request-ID", randomID("req"))
	w.Header().Set("X-Request-ID", r.Header.Get("X-Krun-Request-ID"))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'")
	s.metrics.observe("access", w, func(rw http.ResponseWriter) {
		s.serveWithLogging("access", rw, r, s.accessMux.ServeHTTP)
	})
}

func (s *Server) accessPage(next func(http.ResponseWriter, *http.Request) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if r.Method == http.MethodPost && r.Header.Get("Origin") != s.Config.Access.PublicURL {
			http.Error(w, "Invalid origin", http.StatusForbidden)
			return
		}
		err := s.checkRateLimit(r)
		if err == nil {
			err = next(w, r)
		}
		if err == nil {
			return
		}
		status := http.StatusServiceUnavailable
		var apiError *APIError
		if errors.As(err, &apiError) {
			status = apiError.HTTPStatus()
		}
		renderAccess(w, status, visitorPage{Title: "暂时无法登录", Message: "请返回原应用重新登录。若问题持续，请联系服务负责人。"})
	}
}

func visitorCookie(r *http.Request, name string) string {
	cookies := r.CookiesNamed(name)
	if len(cookies) != 1 {
		return ""
	}
	return cookies[0].Value
}

func setVisitorCookie(w http.ResponseWriter, name, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name: name, Value: value, Path: "/", MaxAge: maxAge, Secure: true,
		HttpOnly: true, SameSite: http.SameSiteLaxMode,
	})
}

func (s *Server) accessSession(r *http.Request) (domain.AccessSession, error) {
	cookie := visitorCookie(r, accessSSO)
	if cookie == "" {
		return domain.AccessSession{}, nil
	}
	session, _, err := s.Store.AccessSessionByHash(r.Context(), digest(cookie))
	return session, err
}

func (s *Server) accessProvider(id string) (*identity.Provider, error) {
	for _, mapping := range s.Config.Access.Providers {
		if mapping.ID != id {
			continue
		}
		p := s.providers[mapping.ProviderRef]
		if p == nil || p.Oauth == nil {
			break
		}
		callback := s.Config.Access.PublicURL + accessPrefix + "callback/" + id
		return p.ForAccess(mapping, callback), nil
	}
	return nil, forbidden()
}

// Re-read the current policy before displaying an IdP or issuing a grant.
// A changed host binding invalidates the transaction even after a successful IdP login.
func (s *Server) accessLoginPolicy(r *http.Request, h *domain.AccessHandoff) (domain.AccessPolicy, error) {
	p, generation, err := s.Store.AccessPolicyByHost(r.Context(), h.Host)
	if err != nil {
		return domain.AccessPolicy{}, err
	}
	if p.Mode == "public" || p.WorkerID != h.WorkerID || p.Environment != h.Environment || p.Aud != h.Aud || h.RouteGeneration != generation {
		return domain.AccessPolicy{}, forbidden()
	}
	h.PolicyVersion = p.PolicyVersion
	return p, nil
}

// Each outstanding authentication or approval has a separate browser binding,
// allowing parallel tabs without storing a verifier or upstream token in the browser.
func flowCookie(state string) string { return "__Host-krun_access_flow_" + digest(state)[:20] }

func (s *Server) saveVisitorFlow(w http.ResponseWriter, r *http.Request, kind string, h domain.AccessHandoff) (string, error) {
	state := securetoken.Random()
	cookie := securetoken.Random()
	if err := s.Store.PutAccessHandoff(r.Context(), digest(kind+":"+state), digest(cookie), h); err != nil {
		return "", err
	}
	setVisitorCookie(w, flowCookie(state), cookie, 600)
	return state, nil
}

func (s *Server) takeVisitorFlow(w http.ResponseWriter, r *http.Request, kind, state string) (domain.AccessHandoff, error) {
	cookie := visitorCookie(r, flowCookie(state))
	if cookie == "" || state == "" {
		return domain.AccessHandoff{}, forbidden()
	}
	setVisitorCookie(w, flowCookie(state), "", -1)
	return s.Store.AccessLogin(r.Context(), digest(kind+":"+state), digest(cookie))
}

func (s *Server) accessLogin(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	requestID := q.Get("request")
	h, err := s.Store.AccessLogin(r.Context(), digest("start:"+requestID), "")
	if err != nil {
		return err
	}
	h.Login.RequestID = requestID
	p, err := s.accessLoginPolicy(r, &h)
	if err != nil {
		return err
	}
	session, err := s.accessSession(r)
	if err != nil {
		return err
	}
	sameProvider := session.ID != "" && slices.Contains(p.Providers, session.ProviderID)
	switchAccount := q.Get("switch") == "1"
	if sameProvider && !switchAccount && session.AuthenticatedAtMS >= p.ReauthAfterMS {
		return s.finishVisitorLogin(w, r, h, p, session)
	}
	providerID := q.Get("provider")
	if providerID == "" && len(p.Providers) == 1 {
		providerID = p.Providers[0]
	}
	if providerID == "" {
		page := visitorPage{Title: "登录以访问服务", Host: h.Host}
		for _, id := range p.Providers {
			source, err := s.accessProvider(id)
			if err != nil {
				return err
			}
			q.Set("provider", id)
			page.Actions = append(page.Actions, visitorAction{Label: source.Config.Name, URL: accessPrefix + "login?" + q.Encode()})
		}
		renderAccess(w, http.StatusOK, page)
		return nil
	}
	if !slices.Contains(p.Providers, providerID) {
		return forbidden()
	}
	provider, err := s.accessProvider(providerID)
	if err != nil {
		return err
	}
	flow := h.Login
	flow.Provider = providerID
	flow.Fingerprint = config.LoginFingerprint(provider.Config)
	flow.Verifier = securetoken.Random()
	flow.Nonce = securetoken.Random()
	flow.StartedAtMS = now().UnixMilli()
	flow.Reauth = p.ReauthAfterMS > 0
	state, err := s.saveVisitorFlow(w, r, "oauth", h)
	if err != nil {
		return err
	}
	dest, err := url.Parse(provider.Begin(state, flow.Verifier, flow.Nonce))
	if err != nil {
		return err
	}
	if provider.Oidc != nil {
		params := dest.Query()
		if flow.Reauth {
			params.Set("prompt", "login")
			params.Set("max_age", "0")
		} else if switchAccount {
			params.Set("prompt", "select_account")
		}
		dest.RawQuery = params.Encode()
	}
	http.Redirect(w, r, dest.String(), http.StatusFound)
	return nil
}

// OIDC auth_time has second precision and comes from the IdP's clock.
// Only allow skew on the upstream timestamp, never on the local revocation cutoff.
func validAccessAuthTime(flow *domain.AccessLoginContext, authTime int64, at time.Time) bool {
	const skewSeconds = 30
	return authTime >= 0 && authTime <= at.Unix()+skewSeconds &&
		(!flow.Reauth || authTime > 0 && authTime >= flow.StartedAtMS/1000-skewSeconds)
}

func (s *Server) accessCallback(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	if len(q["state"]) != 1 || len(q["code"]) != 1 || q.Get("code") == "" || q.Has("error") {
		return forbidden()
	}
	h, err := s.takeVisitorFlow(w, r, "oauth", q.Get("state"))
	if err != nil {
		return err
	}
	flow := h.Login
	p, err := s.accessLoginPolicy(r, &h)
	if err != nil {
		return err
	}
	if r.PathValue("provider") != flow.Provider || !slices.Contains(p.Providers, flow.Provider) {
		return forbidden()
	}
	provider, err := s.accessProvider(flow.Provider)
	if err != nil || flow.Fingerprint != config.LoginFingerprint(provider.Config) {
		return forbidden()
	}
	id, err := provider.Complete(r.Context(), q.Get("code"), flow.Verifier, flow.Nonce)
	if err != nil || id.Visitor == nil {
		return domain.Problem(401, "ACCESS_UPSTREAM_INVALID", "Identity verification failed")
	}
	at := now()
	if flow.StartedAtMS < p.ReauthAfterMS {
		return forbidden()
	}
	if provider.Oidc != nil {
		// A fresh token from another application may represent an old IdP
		// session. Only max_age=0 plus a current auth_time proves reauthentication.
		if p.ReauthAfterMS > 0 && !flow.Reauth || !validAccessAuthTime(flow, id.Visitor.AuthTime, at) {
			return forbidden()
		}
	}
	prior, err := s.accessSession(r)
	if err != nil {
		return err
	}
	session := access.NewSession(s.Config.Access, flow.Provider, id, at)
	if provider.Oidc != nil && !flow.Reauth {
		// auth_time is optional for a normal OIDC login. Missing claims
		// must not satisfy another environment's forced-login timestamp.
		session.AuthenticatedAtMS = min(at.UnixMilli(), id.Visitor.AuthTime*1000)
	}
	previousHash := ""
	if prior.ID != "" && prior.ProviderID == session.ProviderID && prior.Subject == session.Subject && prior.Sub == session.Sub {
		session.ID = prior.ID
		session.AuthenticatedAtMS = max(session.AuthenticatedAtMS, prior.AuthenticatedAtMS)
		previousHash = digest(visitorCookie(r, accessSSO))
	}
	cookie := securetoken.Random()
	if err := s.Store.SaveAccessSession(r.Context(), session, digest(cookie), previousHash); err != nil {
		return err
	}
	setVisitorCookie(w, accessSSO, cookie, int(session.ExpiresAt.Sub(at)/time.Second))
	flow.Verifier = ""
	flow.Nonce = ""
	return s.finishVisitorLogin(w, r, h, p, session)
}

func (s *Server) finishVisitorLogin(w http.ResponseWriter, r *http.Request, h domain.AccessHandoff, p domain.AccessPolicy, session domain.AccessSession) error {
	if !access.Eligible(s.Config.Access, p, session) {
		renderAccess(w, http.StatusForbidden, visitorPage{
			Title: "没有访问权限", Host: h.Host, Session: session, Message: "请联系服务负责人申请访问权限。",
			Actions: []visitorAction{
				{"切换账号", accessPrefix + "login?request=" + url.QueryEscape(h.Login.RequestID) + "&switch=1"},
				{"退出登录", accessPrefix + "logout"},
			},
		})
		return nil
	}
	if h.Login.CLICallback != "" {
		h.Login.ConsentSession = session.ID
		state, err := s.saveVisitorFlow(w, r, "approve", h)
		if err != nil {
			return err
		}
		renderAccess(w, http.StatusOK, visitorPage{
			Title: "授权本机 Krun CLI", Host: h.Host, Session: session, Approval: state,
			Message: "允许本机终端以你的身份访问此服务。仅在你刚刚运行 krun access token 时确认。",
		})
		return nil
	}
	return s.redirectVisitor(w, r, h, session)
}

func (s *Server) accessApprove(w http.ResponseWriter, r *http.Request) error {
	r.Body = http.MaxBytesReader(w, r.Body, 1024)
	if err := r.ParseForm(); err != nil {
		return forbidden()
	}
	h, err := s.takeVisitorFlow(w, r, "approve", r.PostForm.Get("state"))
	if err != nil {
		return err
	}
	session, err := s.accessSession(r)
	if err != nil {
		return err
	}
	p, err := s.accessLoginPolicy(r, &h)
	if err != nil {
		return err
	}
	if h.Login.CLICallback == "" || session.ID == "" || session.ID != h.Login.ConsentSession || !access.Eligible(s.Config.Access, p, session) {
		return forbidden()
	}
	return s.redirectVisitor(w, r, h, session)
}

func (s *Server) redirectVisitor(w http.ResponseWriter, r *http.Request, h domain.AccessHandoff, session domain.AccessSession) error {
	code := securetoken.Random()
	flow := *h.Login
	h.Login = nil
	h.SessionID = session.ID
	ttl, _ := time.ParseDuration(s.Config.Access.HandoffTTL)
	h.ExpiresAt = now().Add(ttl)
	if err := s.Store.PutAccessHandoff(r.Context(), digest("exchange:"+code), access.Binding(flow), h); err != nil {
		return err
	}
	dest := "https://" + h.Host + accessPrefix + "callback"
	state := flow.State
	if flow.CLICallback != "" {
		dest = flow.CLICallback
		state = flow.CLIState
	}
	params := url.Values{"code": {code}, "state": {state}}
	http.Redirect(w, r, dest+"?"+params.Encode(), http.StatusSeeOther)
	return nil
}

func (s *Server) accessLogout(w http.ResponseWriter, r *http.Request) error {
	if cookie := visitorCookie(r, accessSSO); cookie != "" {
		if err := s.Store.RevokeAccessSession(r.Context(), digest(cookie)); err != nil {
			return err
		}
	}
	setVisitorCookie(w, accessSSO, "", -1)
	renderAccess(w, http.StatusOK, visitorPage{Title: "已安全退出", Message: "请返回原应用重新登录。"})
	return nil
}
