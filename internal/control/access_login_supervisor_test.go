//go:build accessintegration

package control

import (
	"bufio"
	"context"
	"net/http/httputil"
	"net/url"
	"regexp"

	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/krun-dev/krun/internal/cli"
	"github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/securetoken"
	"github.com/krun-dev/krun/internal/storage"
)

// Run the actual control plane, PostgreSQL, Rust supervisor and an isolated
// workerd echo handler. Only cluster discovery and the upstream IdP are fixtures.
func TestAccessSupervisor(t *testing.T) {
	v := newVisitorFixture(t)
	c := v.server
	configureResourceSessionIdentity(t, c.workers, c.Config.Workers)
	ready := make(chan struct{})
	backend := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-ready:
			c.serveInternal(w, r)
		case <-r.Context().Done():
		}
	}))
	if runtime.GOOS == "linux" {
		ln, err := net.Listen("tcp4", "0.0.0.0:0")
		if err != nil {
			t.Fatal(err)
		}
		backend.Listener = ln
	}
	backend.Start()
	defer backend.Close()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	pool := c.Config.Workers.DefaultRuntimePool()
	controlOrigin := strings.Replace(strings.Replace(backend.URL, "127.0.0.1", "host.docker.internal", 1), "0.0.0.0", "host.docker.internal", 1)
	cfg, err := json.Marshal(map[string]any{
		"control_url": controlOrigin + "/api/internal/workers/config/watch",
		"pool":        pool.ID, "token_file": "/access/runtime", "pod_file": "/access/pod",
		"limits": map[string]int{"frame_bytes": 262144, "resource_bytes": 4194304, "pod_cache_bytes": 67108864, "pod_cache_entries": 65536, "pod_cold_concurrency": 4},
	})
	if err != nil {
		t.Fatal(err)
	}
	script := `using W = import "/workerd/workerd.capnp";
const config :W.Config = (services=[(name="entry", worker=(
   compatibilityDate="2026-09-01", modules=[(name="index.js", esModule=embed "/access/echo.js")],
   bindings=[(name="SLOT",text="krun-unassigned-slot")]))],
   sockets=[(name="management", http=(), service="entry"),
   (name="private", http=(), service="entry"),(name="metrics", http=(), service="entry")]);`
	for name, value := range map[string]string{
		"runtime": pool.RuntimeToken, "management": pool.ManagementToken, "pod": "pod-resource",
		"runtime.capnp": "# krun-config-agent " + string(cfg) + "\n" + script,
		"echo.js": `export default {
            async fetch(req) {
                if (new URL(req.url).pathname === "/ready") {
                    const head = await req.json();
                    return Response.json({}, { headers: { "x-krun-config-epoch": head.config_epoch } });
                }
                return Response.json(Object.fromEntries(req.headers));
            },
        };`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(value), 0644); err != nil {
			t.Fatal(err)
		}
	}
	args := []string{"run", "-d", "--read-only", "--tmpfs", "/tmp:rw,mode=1777", "--cpus", "4", "--memory", "8g",
		"-p", "127.0.0.1::8081", "-p", "127.0.0.1::8083", "-v", dir + ":/access:ro",
		"-e", "POOL_ORDINARY=1", "-e", "POOL_COMPUTE=0", "-e", "POOL_WATCHDOG_INTERVAL_MS=0",
		"-e", "POOL_MANAGEMENT_TOKEN_FILE=/access/management", "-e", "POOL_MEMORY_RESERVE_MIB=64",
		"-e", "POOL_CPU_HIGH_MCPU=5000"}
	if runtime.GOOS == "linux" {
		args = append(args, "--add-host=host.docker.internal:host-gateway")
	}
	if binary := os.Getenv("KRUN_TEST_ACCESS_SUPERVISOR"); binary != "" {
		args = append(args, "-v", binary+":/usr/local/bin/krun-runtime-supervisor:ro")
	}
	image := os.Getenv("KRUN_TEST_ACCESS_RUNTIME_IMAGE")
	if image == "" {
		image = "krun-worker-runtime:test"
	}
	args = append(args, image, "krun-runtime-supervisor", "--serving", "/app/node_modules/.bin/workerd", "/access/runtime.capnp")
	docker := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("docker", args...)
		var log strings.Builder
		cmd.Stderr = &log
		output, err := cmd.Output()
		if err != nil {
			t.Fatalf("docker %s: %v %s", args[0], err, log.String())
		}
		if args[0] == "logs" {
			return log.String()
		}
		return strings.TrimSpace(string(output))
	}
	container := docker(args...)
	defer func() {
		if t.Failed() {
			t.Log(docker("logs", "--tail", "25", container))
		}
		docker("rm", "-f", container)
	}()
	endpoint := "http://" + docker("port", container, "8081/tcp")
	management := "http://" + docker("port", container, "8083/tcp")
	// Route the signed pod identity challenge to the actual management port.
	c.workers.Http = &http.Client{Transport: validationTransport{target: management, base: http.DefaultTransport}}
	close(ready)
	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DialContext: (&net.Dialer{Timeout: time.Second}).DialContext},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	defer client.CloseIdleConnections()
	request := func(path string, headers map[string]string, status int) (*http.Response, map[string]any) {
		t.Helper()
		deadline := time.Now().Add(20 * time.Second)
		for {
			req, err := http.NewRequest("GET", endpoint+path, nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Host = v.target.Host
			for k, val := range headers {
				req.Header.Set(k, val)
			}
			resp, err := client.Do(req)
			if err == nil {
				data, _ := io.ReadAll(resp.Body)
				resp.Body.Close()
				if resp.StatusCode == status {
					var out map[string]any
					json.Unmarshal(data, &out)
					return resp, out
				}
				if time.Now().After(deadline) {
					t.Fatalf("%s: got %d, want %d", req.URL.Path, resp.StatusCode, status)
				}
			} else if time.Now().After(deadline) {
				t.Fatal(err)
			}
			time.Sleep(150 * time.Millisecond)
		}
	}
	request("/", nil, 401)
	start, _ := request("/cdn-cgi/access/login?redirect_url=%2Freports", nil, 302)
	login, err := start.Location()
	if err != nil {
		t.Fatal(err)
	}
	grant := visitorLocation(t, v.authenticate(login.String(), "alice", 303))
	app, _ := request(grant.RequestURI(), map[string]string{"Cookie": start.Cookies()[0].String()}, 303)
	if app.Header.Get("Location") != "/reports" {
		t.Fatal("incorrect return path")
	}
	token := app.Cookies()[0].Value
	_, info := request("/cdn-cgi/access/get-identity", map[string]string{"cf-access-token": token}, 200)
	if info["user_id"] != "alice" {
		t.Fatal("get-identity failed")
	}
	_, echo := request("/reports", map[string]string{"Cookie": "CF_Authorization=" + token + "; other=value", "X-Krun-Access-Sub": "forged"}, 200)
	if echo["x-krun-access-sub"] != info["sub"] || echo["cookie"] != "other=value" || echo["cf-access-jwt-assertion"] == nil {
		t.Fatal("incorrect visitor identity")
	}
	request("/reports", map[string]string{"cf-access-token": echo["cf-access-jwt-assertion"].(string)}, 401)
	personal := v.cliToken(endpoint)
	_, echo = request("/reports", map[string]string{"cf-access-token": personal}, 200)
	if echo["x-krun-access-sub"] != info["sub"] || echo["cf-access-token"] != nil {
		t.Fatal("CLI credential was forwarded or identified incorrectly")
	}
	secret := securetoken.Random()
	service := domain.AccessServiceToken{ClientID: securetoken.NewID("svc"), Name: "automation", SecretHash: securetoken.Digest(secret), ExpiresAt: now().Add(5 * time.Minute)}
	v.change(storage.AccessChange{Action: "token.create", Token: service})
	machine := map[string]string{"CF-Access-Client-Id": service.ClientID, "CF-Access-Client-Secret": secret}
	_, echo = request("/reports", machine, 200)
	if echo["x-krun-access-sub"] != nil || echo["cf-access-client-secret"] != nil || echo["cf-access-jwt-assertion"] == nil {
		t.Fatal("incorrect machine identity")
	}
	browser := map[string]string{"Cookie": "CF_Authorization=" + token}
	request("/reports", browser, 200)
	v.change(storage.AccessChange{Action: "token.revoke", Token: service})
	request("/reports", machine, 401)
	request("/reports", browser, 200)
	request("/reports", map[string]string{"cf-access-token": personal}, 200)
	v.change(storage.AccessChange{Action: "revoke"})
	request("/reports", browser, 401)
}

// A loopback origin gives the real CLI a routable name for the test host.
// It forwards requests unchanged except for the virtual-host routing key.
func (v *visitorFixture) cliToken(endpoint string) string {
	t := v.t
	t.Helper()
	dest, err := url.Parse(endpoint)
	if err != nil {
		t.Fatal(err)
	}
	app := httptest.NewServer(&httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
		r.SetURL(dest)
		r.Out.Host = v.target.Host
	}})
	defer app.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	var output strings.Builder
	reader, writer := io.Pipe()
	defer reader.Close()
	done := make(chan error, 1)
	go func() {
		defer writer.Close()
		done <- cli.Run(ctx, []string{"access", "token", "--url", app.URL, "--browser=false"}, nil, &output, writer)
	}()
	bufReader := bufio.NewReader(reader)
	line, err := bufReader.ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	// Drain remaining stderr notices (e.g. cf-access-token usage hint) so io.Pipe does not block cli.Run.
	go func() { _, _ = io.Copy(io.Discard, bufReader) }()
	location := strings.TrimSpace(strings.TrimPrefix(line, "Open "))
	if !strings.HasPrefix(location, app.URL+accessPrefix+"login?") {
		t.Fatal("CLI returned the wrong login origin")
	}
	browser := http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	begin, err := browser.Get(location)
	if err != nil {
		t.Fatal(err)
	}
	begin.Body.Close()
	center, err := begin.Location()
	if err != nil || center.Host != "access.example.org" {
		t.Fatal("Supervisor did not redirect to Access")
	}
	page := v.page(center.String(), nil, nil, 200)
	match := regexp.MustCompile(`name="state" value="([^"]+)"`).FindStringSubmatch(page.Body.String())
	if len(match) != 2 {
		t.Fatal("missing approval form")
	}
	approved := v.page(v.server.Config.Access.PublicURL+accessPrefix+"approve", url.Values{"state": {match[1]}}, page.Result().Cookies()[0], 303)
	callback := visitorLocation(t, approved)
	if callback.Hostname() != "127.0.0.1" {
		t.Fatal("incorrect callback origin")
	}
	result, err := browser.Get(callback.String())
	if err != nil {
		t.Fatal(err)
	}
	result.Body.Close()
	if result.StatusCode != 200 {
		t.Fatal("CLI rejected browser callback")
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(output.String())
}
