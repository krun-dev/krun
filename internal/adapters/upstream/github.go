package upstream

import (
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	appconfig "github.com/krun-dev/krun/internal/config"
)

// NewGitHubProxyTransport pins both ends of the tunnel. Only the operator's
// proxy is resolved locally. net/http verifies the proxy's TLS certificate
// (for HTTPS proxies) and the destination's certificate inside CONNECT.
func NewGitHubProxyTransport(raw, target string) (*http.Transport, error) {
	if target != "github.com" && target != "api.github.com" {
		return nil, errors.New("unexpected GitHub destination")
	}
	proxy, err := appconfig.ParseGitHubProxyURL(raw)
	if err != nil {
		return nil, err
	}
	port := proxy.Port()
	if port == "" {
		port = "80"
		if proxy.Scheme == "https" {
			port = "443"
		}
	}
	transport := NewTransport(Policy{
		CheckHost: func(host, actualPort string) error {
			if !strings.EqualFold(host, proxy.Hostname()) || actualPort != port {
				return errors.New("unexpected GitHub proxy address")
			}
			return nil
		},
		CheckIP: func(ip net.IP) error {
			if ip.IsUnspecified() || ip.IsLinkLocalUnicast() || ip.IsMulticast() {
				return errors.New("unsafe GitHub proxy address")
			}
			return nil
		},
	})
	transport.Proxy = func(req *http.Request) (*url.URL, error) {
		if req.URL.Scheme != "https" || req.URL.Host != target || req.Host != target {
			return nil, errors.New("unexpected GitHub tunnel destination")
		}
		return proxy, nil
	}
	transport.IdleConnTimeout = 30 * time.Second
	return transport, nil
}
