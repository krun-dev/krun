package upstream

import (
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestGitHubProxyTunnel(t *testing.T) {
	origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "api.github.com" || r.Header.Get("Authorization") != "Bearer fixture" {
			t.Error("expected GitHub credentials only inside the tunnel")
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer origin.Close()
	for _, scheme := range []string{"http", "https"} {
		t.Run(scheme, func(t *testing.T) {
			proxy := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "CONNECT" || r.Host != "api.github.com:443" || r.Header.Get("Authorization") != "" {
					t.Error("invalid CONNECT destination or leaked authorization")
					w.WriteHeader(http.StatusForbidden)
					return
				}
				upstream, err := net.DialTimeout("tcp", origin.Listener.Addr().String(), time.Second)
				if err != nil {
					t.Error(err)
					return
				}
				defer upstream.Close()
				downstream, buf, err := w.(http.Hijacker).Hijack()
				if err != nil {
					t.Error(err)
					return
				}
				defer downstream.Close()
				_, _ = io.WriteString(downstream, "HTTP/1.1 200 Connection Established\r\n\r\n")
				go func() { _, _ = io.Copy(upstream, buf); _ = upstream.Close() }()
				_, _ = io.Copy(downstream, upstream)
			}))
			if scheme == "https" {
				proxy.StartTLS()
			} else {
				proxy.Start()
			}
			defer proxy.Close()
			tr, err := NewGitHubProxyTransport(proxy.URL, "api.github.com")
			if err != nil {
				t.Fatal(err)
			}
			defer tr.CloseIdleConnections()
			roots := x509.NewCertPool()
			roots.AddCert(origin.Certificate())
			if scheme == "https" {
				roots.AddCert(proxy.Certificate())
			}
			// httptest's fixed certificate is issued for example.com.
			tr.TLSClientConfig = &tls.Config{RootCAs: roots, ServerName: "example.com"}
			req, err := http.NewRequest("GET", "https://api.github.com/user/repos", nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer fixture")
			client := http.Client{Transport: tr, Timeout: 5 * time.Second, CheckRedirect: RejectRedirect}
			res, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			if res.StatusCode != http.StatusNoContent {
				t.Fatal(res.StatusCode)
			}
		})
	}
}

func TestGitHubProxyConfinesDestination(t *testing.T) {
	const proxy = "https://proxy.example.com:8443"
	for _, host := range []string{"github.com.example.com", "github.com:8443", "gitlab.com", "example.com"} {
		if _, err := NewGitHubProxyTransport(proxy, host); err == nil {
			t.Fatalf("accepted %q", host)
		}
	}
	tr, err := NewGitHubProxyTransport(proxy, "github.com")
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{"https://api.github.com/", "https://github.com.example.com/", "http://github.com/", "https://github.com:8443/"} {
		req, err := http.NewRequest("GET", raw, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = tr.Proxy(req); err == nil {
			t.Fatalf("allowed tunnel to %s", raw)
		}
	}
}
