package control

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	identityprovider "github.com/krun-dev/krun/internal/adapters/identity"
	appconfig "github.com/krun-dev/krun/internal/config"
	"golang.org/x/oauth2"
)

func TestDomainRedirectAuthenticationOrigins(t *testing.T) {
	s := &Server{Config: appconfig.Config{
		PublicURL:      "https://public.example.com",
		DomainRedirect: &appconfig.DomainRedirect{TargetURL: "https://internal.example.com"},
	}}
	p := &identityprovider.Provider{
		Config: appconfig.ProviderConfig{ID: "company"},
		Oauth:  &oauth2.Config{RedirectURL: "https://public.example.com/api/auth/company/callback"},
	}
	s.providers = map[string]*identityprovider.Provider{"company": p}
	s.initRedirectServer()
	if got := s.redirectServer.repositoryApplication().Config.PublicURL; got != "https://internal.example.com" {
		t.Fatalf("repository OAuth origin = %q", got)
	}
	if s.redirectServer.Store != s.Store || s.redirectServer.workers != s.workers {
		t.Fatal("alternate origin must share the existing store and controller")
	}
	for _, tc := range []struct {
		host, origin, wantCallback string
		valid                      bool
	}{
		{"public.example.com", "https://public.example.com", "https://public.example.com/api/auth/company/callback", true},
		{"internal.example.com", "https://internal.example.com", "https://internal.example.com/api/auth/company/callback", true},
		{"internal.example.com", "https://public.example.com", "https://internal.example.com/api/auth/company/callback", false},
		{"evil.example.com", "https://internal.example.com", "https://public.example.com/api/auth/company/callback", false},
		{"evil.example.com", "", "https://public.example.com/api/auth/company/callback", false},
	} {
		r := httptest.NewRequest(http.MethodPost, "https://"+tc.host+"/api/auth/csrf", nil)
		r.Header.Set("Origin", tc.origin)
		r.Header.Set("X-CSRF-Token", "expected")
		selected := s
		if sameOriginHost(r.Host, s.redirectServer.Config.PublicURL) {
			selected = s.redirectServer
		}
		if got := selected.validCSRF(r, "expected"); got != tc.valid {
			t.Fatalf("host %s origin %s: validCSRF = %v", tc.host, tc.origin, got)
		}
		if got := selected.providers["company"].Oauth.RedirectURL; got != tc.wantCallback {
			t.Fatalf("host %s: callback = %q", tc.host, got)
		}
	}
	s.mux = http.NewServeMux()
	s.mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(s.Config.PublicURL)) })
	s.redirectServer.mux = http.NewServeMux()
	s.redirectServer.mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(s.redirectServer.Config.PublicURL))
	})
	for _, origin := range []string{"https://public.example.com", "https://internal.example.com"} {
		response := httptest.NewRecorder()
		s.ServeHTTP(response, httptest.NewRequest(http.MethodGet, origin+"/", nil))
		if response.Body.String() != origin {
			t.Fatalf("request to %s was served with origin %s", origin, response.Body.String())
		}
	}
	if p.Oauth.RedirectURL != "https://public.example.com/api/auth/company/callback" {
		t.Fatal("request changed the shared OAuth configuration")
	}
}

func TestDomainRedirectPlatformInfo(t *testing.T) {
	s, _ := testServer(t)
	const target = "https://internal.example.com"
	s.Config.DomainRedirect = &appconfig.DomainRedirect{TargetURL: target}
	s.metrics.startedAt = time.Now().Add(-time.Minute)
	s.initRedirectServer()

	w := request(s, http.MethodGet, target+"/api/v1/system/reports/info", "krun_cli_admin", "")
	if w.Code != http.StatusOK {
		t.Fatalf("platform info returned %d: %s", w.Code, w.Body.String())
	}
	var info struct {
		UptimeSeconds int64 `json:"uptime_seconds"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &info); err != nil {
		t.Fatal(err)
	}
	if info.UptimeSeconds < 60 {
		t.Fatalf("alternate origin did not use server uptime: %ds", info.UptimeSeconds)
	}
	if got := s.metrics.public.status2xx.Load(); got != 1 {
		t.Fatalf("public 2xx requests = %d, want 1", got)
	}
}

func TestConsoleDomainRedirect(t *testing.T) {
	const source = "https://console.example.com"
	const destination = "https://console-internal.example.com"
	dir := t.TempDir()
	for _, path := range []string{"index.html", "install.sh", "downloads/manifest.json", "downloads/krun-linux-amd64", "assets/app.js", "brand/logo.png"} {
		filename := filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(filename), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filename, []byte("console"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	_, proxy, err := net.ParseCIDR("192.0.2.0/24")
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{
		Config: appconfig.Config{
			PublicURL: source,
			StaticDir: dir,
			DomainRedirect: &appconfig.DomainRedirect{
				IPs:       []string{"198.51.100.10", "198.51.100.11", "2001:0db8::10"},
				TargetURL: destination + "/",
			},
		},
		trustedProxies: []*net.IPNet{proxy},
	}
	s.routes()

	for _, uri := range []string{
		"/?oauth=request-id",
		"/?oauth_device=1",
		"/install.sh",
		"/downloads/manifest.json",
		"/downloads/krun-linux-amd64",
		"/assets/app.js",
		"/brand/logo.png",
	} {
		t.Run(uri, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, source+uri, nil)
			req.RemoteAddr = "192.0.2.4:12345"
			req.Header.Set("X-Forwarded-For", "198.51.100.10")
			res := httptest.NewRecorder()
			s.ServeHTTP(res, req)
			if res.Code != http.StatusOK || res.Body.String() != "console" {
				t.Fatalf("got status %d Location %q, want original file", res.Code, res.Header().Get("Location"))
			}
		})
	}

	for _, tc := range []struct {
		name     string
		origin   string
		uri      string
		method   string
		remote   string
		headers  http.Header
		status   int
		location string
	}{
		{
			name: "trusted_chain_preserves_request_uri", uri: "/docs/a%2Fb?q=a%2Bb&next=%2F",
			headers: http.Header{"X-Forwarded-For": {"198.51.100.10", "192.0.2.5"}},
			status:  http.StatusFound, location: destination + "/docs/a%2Fb?q=a%2Bb&next=%2F",
		},
		{
			name: "legacy_forward_for", headers: http.Header{"X-Forward-For": {"198.51.100.11"}},
			status: http.StatusFound, location: destination + "/",
		},
		{
			name: "head_and_real_ipv6", method: http.MethodHead, uri: "/?",
			headers: http.Header{"X-Real-Ip": {"2001:db8::10"}},
			status:  http.StatusFound, location: destination + "/?",
		},
		{
			name: "untrusted_peer", remote: "203.0.113.6:12345",
			headers: http.Header{"X-Forwarded-For": {"198.51.100.10"}, "X-Real-Ip": {"198.51.100.10"}},
			status:  http.StatusOK,
		},
		{
			name: "spoofed_forwarded_prefix_and_real_ip",
			headers: http.Header{
				"X-Forwarded-For": {"198.51.100.10, 203.0.113.6, 192.0.2.5"},
				"X-Real-Ip":       {"198.51.100.10"},
			},
			status: http.StatusOK,
		},
		{
			name: "malformed_forwarded_chain",
			headers: http.Header{
				"X-Forwarded-For": {"198.51.100.10, invalid"},
				"X-Real-Ip":       {"198.51.100.10"},
			},
			status: http.StatusOK,
		},
		{
			name:    "conflicting_real_ip",
			headers: http.Header{"X-Real-Ip": {"198.51.100.10", "203.0.113.6"}},
			status:  http.StatusOK,
		},
		{
			name: "destination_host", origin: destination,
			headers: http.Header{"X-Real-Ip": {"198.51.100.10"}},
			status:  http.StatusOK,
		},
		{
			name: "api", uri: "/api/auth/providers",
			headers: http.Header{"X-Real-Ip": {"198.51.100.10"}},
			status:  http.StatusOK,
		},
		{
			name: "post", method: http.MethodPost,
			headers: http.Header{"X-Real-Ip": {"198.51.100.10"}},
			status:  http.StatusNotFound,
		},
		{
			name: "missing_headers", status: http.StatusOK,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			origin, uri, method, remote := tc.origin, tc.uri, tc.method, tc.remote
			if origin == "" {
				origin = source
			}
			if uri == "" {
				uri = "/"
			}
			if method == "" {
				method = http.MethodGet
			}
			if remote == "" {
				remote = "192.0.2.4:12345"
			}
			req := httptest.NewRequest(method, origin+uri, nil)
			req.RemoteAddr = remote
			for name, values := range tc.headers {
				for _, value := range values {
					req.Header.Add(name, value)
				}
			}
			res := httptest.NewRecorder()
			s.ServeHTTP(res, req)
			if location := res.Header().Get("Location"); res.Code != tc.status || location != tc.location {
				t.Fatalf("got status %d Location %q, want %d %q", res.Code, location, tc.status, tc.location)
			}
			if tc.status == http.StatusFound && res.Header().Get("Cache-Control") != "no-store" {
				t.Fatal("IP-specific redirect must not be cached")
			}
		})
	}
}

func TestBrowserOriginSerialization(t *testing.T) {
	for _, tc := range []struct {
		configured string
		browser    string
		want       bool
	}{
		{"https://Console.Example.org:443", "https://console.example.org", true},
		{"https://Access.Example.org", "https://access.example.org", true},
		{"http://LOCALHOST:80", "http://localhost", true},
		{"https://console.example.org:8443", "https://console.example.org:8443", true},
		{"https://console.example.org:8443", "https://console.example.org", false},
		{"https://console.example.org", "http://console.example.org", false},
		{"https://console.example.org", "https://other.example.org", false},
		{"https://console.example.org", "null", false},
	} {
		s := &Server{Config: appconfig.Config{PublicURL: tc.configured}}
		r := httptest.NewRequest(http.MethodPost, "/api/auth/csrf", nil)
		r.Header.Set("Origin", tc.browser)
		r.Header.Set("X-CSRF-Token", "expected")
		if got := s.validCSRF(r, "expected"); got != tc.want {
			t.Errorf("configured %q, browser %q: validCSRF = %v", tc.configured, tc.browser, got)
		}
	}
	req := httptest.NewRequest(http.MethodPost, "/", nil)
	req.Header.Add("Origin", "https://console.example.org")
	req.Header.Add("Origin", "https://other.example.org")
	if matchesBrowserOrigin(req, "https://console.example.org") {
		t.Error("ambiguous Origin accepted")
	}
	if !sameOriginHost("console.example.org", "https://Console.Example.org:443") ||
		sameOriginHost("console.example.org:8443", "https://console.example.org") {
		t.Error("alternate console routing must distinguish non-default ports")
	}
}
