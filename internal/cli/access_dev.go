package cli

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/krun-dev/krun/internal/securetoken"
)

const devAccessPath = "/cdn-cgi/access/"

type devAccess struct {
	origin   string
	aud      string
	delivery string
	user     string
	email    string
	groups   []string
	status   int
	signer   jose.Signer
	keys     jose.JSONWebKeySet
}

func (c *Client) accessDev(ctx context.Context, args []string) error {
	f := flags("access dev", c.Err)
	var dev devAccess
	f.StringVar(&dev.delivery, "delivery", "headers", "Identity delivery: headers, signed_jwt or none")
	f.StringVar(&dev.user, "user", "developer", "Mock user ID")
	f.StringVar(&dev.email, "email", "", "Mock email")
	groups := f.String("groups", "", "Comma-separated group names or paths")
	port := f.Int("port", 8788, "Loopback proxy port (0 selects a free port)")
	upstream := f.String("target", "http://127.0.0.1:8787", "Loopback development server origin")
	anonymous := f.Bool("anonymous", false, "Respond with 401")
	denied := f.Bool("denied", false, "Respond with 403")
	var command []string
	if i := slices.Index(args, "--"); i >= 0 {
		command = args[i+1:]
		if len(command) == 0 {
			return errors.New("a command is required after --")
		}
		args = args[:i]
	}
	if err := parseFlags(f, args); err != nil {
		return err
	}
	if !slices.Contains([]string{"none", "headers", "signed_jwt"}, dev.delivery) {
		return errors.New("--delivery must be none, headers or signed_jwt")
	}
	if strings.TrimSpace(dev.user) == "" || strings.IndexFunc(dev.user+dev.email, unicode.IsControl) >= 0 {
		return errors.New("invalid user or email")
	}
	if *anonymous && *denied {
		return errors.New("choose either --anonymous or --denied")
	}
	if *anonymous {
		dev.status = http.StatusUnauthorized
	}
	if *denied {
		dev.status = http.StatusForbidden
	}
	dev.groups = []string{}
	for group := range strings.SplitSeq(*groups, ",") {
		if group = strings.TrimSpace(group); group != "" {
			dev.groups = append(dev.groups, group)
		}
	}
	target, err := url.Parse(*upstream)
	if err != nil || validateEndpoint(*upstream) != nil || !loopbackHost(target.Hostname()) || target.Port() == "" || target.RawPath != "" || target.ForceQuery {
		return errors.New("--target must be a loopback HTTP(S) origin with a port")
	}
	listener, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(*port)))
	if err != nil {
		return err
	}
	defer listener.Close()
	if p, _ := strconv.Atoi(target.Port()); p == listener.Addr().(*net.TCPAddr).Port || p <= 0 || p > 65535 {
		return errors.New("choose a valid target port distinct from the proxy port")
	}
	dev.origin = "http://" + listener.Addr().String()
	if dev.delivery == "signed_jwt" {
		dev.aud = securetoken.Digest("krun-access-dev:" + dev.origin)
		if err := dev.initSigner(); err != nil {
			return err
		}
	}
	server := &http.Server{Handler: dev.handler(target), ReadHeaderTimeout: 10 * time.Second}
	defer server.Close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 2)
	go func() { done <- server.Serve(listener) }()
	fmt.Fprintf(c.Err, "Proxy: %s\nTarget: %s\nDelivery: %s\n", dev.origin, target, dev.delivery)
	childEnv := []string{"PORT=" + target.Port()}
	if dev.signer != nil {
		jwksURL := dev.origin + devAccessPath + "certs"
		fmt.Fprintf(c.Err, "Issuer: %s\nAudience: %s\nJWKS: %s\n", dev.origin, dev.aud, jwksURL)
		childEnv = append(childEnv, "ACCESS_ISSUER="+dev.origin, "ACCESS_AUD="+dev.aud, "ACCESS_JWKS_URL="+jwksURL)
	}
	fmt.Fprintf(c.Err, "Identity: %s\n", dev.user)
	if len(command) > 0 {
		cmd := exec.CommandContext(ctx, command[0], command[1:]...)
		cmd.Stdin = c.In
		cmd.Stdout = c.Out
		cmd.Stderr = c.Err
		cmd.Env = append(cmd.Environ(), childEnv...)
		cmd.WaitDelay = 2 * time.Second
		if err := cmd.Start(); err != nil {
			return err
		}
		go func() { done <- cmd.Wait() }()
	}
	select {
	case <-ctx.Done():
		return nil
	case err := <-done:
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
}

func (d *devAccess) initSigner() error {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return err
	}
	jwk := jose.JSONWebKey{Key: key, KeyID: securetoken.NewID("dev"), Algorithm: "RS256", Use: "sig"}
	d.keys.Keys = []jose.JSONWebKey{jwk.Public()}
	d.signer, err = jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: jwk}, (&jose.SignerOptions{}).WithType("krun-access-assertion+jwt"))
	return err
}

func (d *devAccess) identity() map[string]any {
	id := map[string]any{"sub": "dev:" + d.user, "user_id": d.user}
	if d.email != "" {
		id["email"] = d.email
	}
	return id
}

func (d *devAccess) assertion() (string, error) {
	now := time.Now()
	claims := d.identity()
	claims["iss"] = d.origin
	claims["aud"] = []string{d.aud}
	claims["iat"] = now.Unix()
	claims["exp"] = now.Add(5 * time.Minute).Unix()
	claims["type"] = "app"
	claims["identity_provider"] = "dev"
	return jwt.Signed(d.signer).Claims(claims).Serialize()
}

func (d *devAccess) handler(target *url.URL) http.Handler {
	proxy := &httputil.ReverseProxy{
		Rewrite: func(p *httputil.ProxyRequest) {
			p.SetURL(target)
			stripDevAccess(p.Out)
			// Rewrite runs after the proxy removes client-designated hop-by-hop headers.
			if d.delivery != "none" {
				p.Out.Header.Set("X-Krun-Access-Sub", "dev:"+d.user)
				p.Out.Header.Set("X-Krun-Access-User-Id", d.user)
				if d.email != "" {
					p.Out.Header.Set("Cf-Access-Authenticated-User-Email", d.email)
				}
				if d.signer != nil {
					p.Out.Header.Set("Cf-Access-Jwt-Assertion", p.In.Header.Get("Cf-Access-Jwt-Assertion"))
				}
			}
			if p.In.Header.Get("Origin") == d.origin {
				p.Out.Header.Set("Origin", target.Scheme+"://"+target.Host)
			}
		},
		FlushInterval: -1,
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if "http://"+r.Host != d.origin || (origin != "" && origin != d.origin) {
			http.Error(w, "Unexpected local origin", http.StatusForbidden)
			return
		}
		if r.URL.Path == devAccessPath+"certs" && d.signer != nil {
			devAccessJSON(w, d.keys)
			return
		}
		if d.status != 0 {
			http.Error(w, http.StatusText(d.status), d.status)
			return
		}
		if r.URL.Path == devAccessPath+"get-identity" {
			if d.delivery == "none" {
				http.Error(w, "Forbidden", http.StatusForbidden)
				return
			}
			id := d.identity()
			id["groups"] = d.groups
			devAccessJSON(w, id)
			return
		}
		if strings.HasPrefix(r.URL.Path, devAccessPath) {
			http.NotFound(w, r)
			return
		}
		if d.signer != nil {
			token, err := d.assertion()
			if err != nil {
				http.Error(w, "Signing failed", http.StatusServiceUnavailable)
				return
			}
			r.Header.Set("Cf-Access-Jwt-Assertion", token)
		}
		proxy.ServeHTTP(w, r)
	})
}

func devAccessJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func stripDevAccess(r *http.Request) {
	for name := range r.Header {
		key := strings.ToLower(name)
		if strings.HasPrefix(key, "cf-access-") || strings.HasPrefix(key, "x-krun-access-") {
			delete(r.Header, name)
		}
	}
	cookies := r.Header.Values("Cookie")
	r.Header.Del("Cookie")
	var keep []string
	for _, line := range cookies {
		for part := range strings.SplitSeq(line, ";") {
			part = strings.TrimSpace(part)
			name, _, _ := strings.Cut(part, "=")
			name = strings.TrimSpace(name)
			if part != "" && name != "CF_Authorization" && !strings.HasPrefix(name, "__Host-krun_access_") {
				keep = append(keep, part)
			}
		}
	}
	if len(keep) != 0 {
		r.Header.Set("Cookie", strings.Join(keep, "; "))
	}
}
