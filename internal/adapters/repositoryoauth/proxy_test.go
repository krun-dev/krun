package repositoryoauth

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"

	appconfig "github.com/krun-dev/krun/internal/config"
)

func TestGitHubConnectProxyRouting(t *testing.T) {
	var mu sync.Mutex
	var targets []string
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect || r.Header.Get("Authorization") != "" || r.URL.RawQuery != "" {
			t.Error("expected CONNECT without provider credentials")
		}
		mu.Lock()
		targets = append(targets, r.Host)
		mu.Unlock()
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer proxy.Close()
	c := Client{Config: &appconfig.Config{}}
	p := appconfig.WorkerRepositoryProvider{Type: "github", ID: "github", ClientID: "fixture", ClientSecret: "fixture", GitHubProxyURL: proxy.URL}
	ctx := context.Background()
	if _, err := c.Exchange(ctx, p, "code"); !IsUnavailable(err) {
		t.Fatalf("proxy outage reported as rejection: %v", err)
	}
	if _, err := c.Refresh(ctx, p, Grant{RefreshToken: "refresh"}); err == nil {
		t.Fatal("refresh unexpectedly succeeded")
	}
	if _, _, err := c.Repositories(ctx, p, "token", 1); !errors.Is(err, ErrCatalogUnavailable) {
		t.Fatalf("catalog: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(targets) != 3 || targets[0] != "github.com:443" || targets[1] != "github.com:443" || targets[2] != "api.github.com:443" {
		t.Fatalf("unexpected CONNECT targets or extra credential probes: %v", targets)
	}
}

func TestNoImplicitRepositoryProxy(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "http://proxy.example.com")
	c := Client{Config: &appconfig.Config{}}
	for _, p := range []appconfig.WorkerRepositoryProvider{
		{Type: "github", BaseURL: "https://github.com"},
		{Type: "gitlab", BaseURL: "https://gitlab.com"},
	} {
		endpoint, err := url.Parse(p.BaseURL)
		if err != nil {
			t.Fatal(err)
		}
		tr, err := c.repositoryTransport(p, endpoint)
		if err != nil || tr.Proxy != nil {
			t.Fatalf("unexpected proxy for %s: %v", p.Type, err)
		}
	}
}

func TestExchangeDistinguishesRejectionAndOutage(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusTooManyRequests, http.StatusBadGateway} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"error":"invalid_client"}`))
		}))
		defer srv.Close()
		c := Client{Config: &appconfig.Config{Development: true}}
		p := appconfig.WorkerRepositoryProvider{ID: "gitlab", Type: "gitlab", BaseURL: srv.URL, ClientID: "client"}
		_, err := c.Exchange(context.Background(), p, "code")
		if err == nil || IsUnavailable(err) != (status != http.StatusUnauthorized) {
			t.Fatalf("status %d: %v", status, err)
		}
	}
}
