package cli

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/krun-dev/krun/internal/securetoken"
)

func TestAccessManagement(t *testing.T) {
	file := filepath.Join(t.TempDir(), "policy.json")
	if err := os.WriteFile(file, []byte(`{"mode":"restricted","policy_version":2,"service_tokens":[],"can_manage":true,"domains":["qun.workers.test"],"primary_domains":["qun.workers.test"],"fixed_domains":["d-0a3770f8baeb9f1297a7-qun.workers.test"],"allow":[{"type":"user","value":"alice"}],"exclude":[{"type":"group","value":"guest"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	token := securetoken.Random()
	t.Setenv("KRUN_TOKEN", token)
	for _, tc := range []struct{ command, method, suffix, field, want string }{
		{"get", "GET", "", "", ""},
		{"set --file " + file, "PUT", "", "policy_version", "2"},
		{"revoke", "POST", "/revoke", "mode", "revoke"},
		{"revoke --reauthenticate", "POST", "/revoke", "mode", "reauthenticate"},
		{"service-tokens list", "GET", "", "", ""},
		{"service-tokens create --name deploy --ttl 1h", "POST", "/service-tokens", "name", "deploy"},
		{"service-tokens revoke --client-id svc-test", "DELETE", "/service-tokens/svc-test", "", ""},
	} {
		t.Run(strings.Fields(tc.command)[0], func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer "+token || r.Method != tc.method || r.URL.Path != "/api/v1/orgs/org-a/workspaces/ws-a/workers/reports/environments/production/access"+tc.suffix {
					t.Errorf("unexpected Access request: %s %s", r.Method, r.URL.Path)
				}
				if tc.field != "" {
					var in map[string]any
					if err := json.NewDecoder(r.Body).Decode(&in); err != nil || fmt.Sprint(in[tc.field]) != tc.want {
						t.Error("incorrect request payload")
					}
					if tc.method == "PUT" && (in["allow"] == nil || in["exclude"] == nil || in["service_tokens"] != nil || in["can_manage"] != nil || in["primary_domains"] != nil || in["fixed_domains"] != nil) {
						t.Error("rules dropped")
					}
					if tc.suffix == "/service-tokens" {
						expiry, err := time.Parse(time.RFC3339, fmt.Sprint(in["expires_at"]))
						if err != nil || time.Until(expiry) < 59*time.Minute {
							t.Error("TTL not applied")
						}
					}
				}
				fmt.Fprint(w, `{"mode":"restricted","service_tokens":[{"client_id":"svc-test"}]}`)
			}))
			defer srv.Close()
			var out, notices bytes.Buffer
			args := append([]string{"access"}, strings.Fields(tc.command)...)
			args = append(args, "--env", "production", "--worker", "org-a/workspaces/ws-a/workers/reports", "--endpoint", srv.URL, "--profile", filepath.Join(t.TempDir(), "cli.yaml"))
			if err := Run(t.Context(), args, strings.NewReader(""), &out, &notices); err != nil {
				t.Fatal(err)
			}
			if strings.Contains(notices.String(), "krun access token") != (tc.method == "PUT") {
				t.Fatalf("unexpected credential notice: %s", notices.String())
			}
			if !json.Valid(out.Bytes()) || strings.Contains(out.String(), token) {
				t.Error("invalid or sensitive output")
			}
			if tc.command == "service-tokens list" && (!strings.Contains(out.String(), "svc-test") || strings.Contains(out.String(), "mode")) {
				t.Error("list returned policy")
			}
		})
	}
}

func TestAccessTokenPKCE(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	raw := securetoken.Random()
	challenge := make(chan string, 1)
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || r.Method != "POST" || r.URL.Path != "/cdn-cgi/access/token" {
			t.Error("unexpected token exchange or console credential")
		}
		var input map[string]string
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil || input["code"] != "code" {
			t.Error("invalid code input")
		}
		digest := sha256.Sum256([]byte(input["code_verifier"]))
		if len(input["code_verifier"]) != 43 || base64.RawURLEncoding.EncodeToString(digest[:]) != <-challenge {
			t.Error("invalid PKCE proof")
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"token": raw})
	}))
	defer app.Close()
	t.Setenv("KRUN_TOKEN", securetoken.Random())
	var out bytes.Buffer
	reader, writer := io.Pipe()
	defer reader.Close()
	done := make(chan error, 1)
	go func() {
		defer writer.Close()
		done <- Run(ctx, []string{"access", "token", "--url", app.URL, "--browser=false"}, strings.NewReader(""), &out, writer)
	}()
	bufReader := bufio.NewReader(reader)
	line, err := bufReader.ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	launch, err := url.Parse(strings.TrimSpace(strings.TrimPrefix(line, "Open ")))
	if err != nil || launch.Path != "/cdn-cgi/access/login" {
		t.Fatal("invalid login address")
	}
	query := launch.Query()
	challenge <- query.Get("code_challenge")
	state := query.Get("cli_state")
	if len(state) != 43 {
		t.Fatal("missing login state")
	}
	for _, tc := range []struct {
		query  string
		status int
	}{
		{"state=invalid&code=code", 403},
		{"state=" + state + "&code=first&code=second", 400},
		{"state=" + state + "&code=code", 200},
	} {
		response, err := http.Get(query.Get("cli_callback") + "?" + tc.query)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != tc.status {
			t.Fatalf("callback status %d", response.StatusCode)
		}
	}
	hint, err := io.ReadAll(bufReader)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(hint), "cf-access-token:") {
		t.Fatalf("expected cf-access-token usage hint on stderr, got %q", string(hint))
	}
	if strings.TrimSpace(out.String()) != raw {
		t.Fatal("expected only the access token on stdout")
	}
}

func TestAccessDevProxy(t *testing.T) {
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ws" {
			conn, err := websocket.Accept(w, r, nil)
			if err != nil {
				t.Error(err)
				return
			}
			defer conn.CloseNow()
			_ = conn.Write(r.Context(), websocket.MessageText, []byte(r.Header.Get("X-Krun-Access-User-Id")))
			return
		}
		if r.URL.Path == "/events" {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintf(w, "data: %s\n\n", r.Header.Get("X-Krun-Access-User-Id"))
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			return
		}
		_ = json.NewEncoder(w).Encode(r.Header)
	}))
	defer app.Close()
	for _, mode := range []string{"headers", "signed_jwt", "none", "anonymous", "denied"} {
		t.Run(mode, func(t *testing.T) {
			args := []string{"access", "dev", "--target", app.URL, "--port", "0", "--user", "alice", "--email", "alice@example.org", "--groups", "infra, 部门"}
			if mode == "anonymous" || mode == "denied" {
				args = append(args, "--"+mode)
			} else if mode != "headers" {
				args = append(args, "--delivery", mode)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
			reader, writer := io.Pipe()
			done := make(chan error, 1)
			go func() {
				defer writer.Close()
				done <- Run(ctx, args, strings.NewReader(""), io.Discard, writer)
			}()
			defer func() {
				cancel()
				reader.Close()
				if err := <-done; err != nil {
					t.Error(err)
				}
			}()
			summary := map[string]string{}
			scanner := bufio.NewScanner(reader)
			for scanner.Scan() {
				key, v, _ := strings.Cut(scanner.Text(), ": ")
				summary[key] = v
				if key == "Identity" {
					break
				}
			}
			origin := summary["Proxy"]
			if !strings.HasPrefix(origin, "http://127.0.0.1:") || summary["Identity"] != "alice" {
				t.Fatal("invalid proxy startup information")
			}
			for _, field := range []string{"Issuer", "Audience", "JWKS"} {
				if _, shown := summary[field]; shown != (mode == "signed_jwt") {
					t.Fatalf("unexpected %s visibility in mode %s", field, mode)
				}
			}
			client := &http.Client{Timeout: 5 * time.Second}
			if mode == "headers" || mode == "none" {
				res, err := client.Get(origin + devAccessPath + "certs")
				if err != nil {
					t.Fatal(err)
				}
				res.Body.Close()
				if res.StatusCode != http.StatusNotFound {
					t.Fatalf("unexpected JWKS response in mode %s: %d", mode, res.StatusCode)
				}
			}
			request, err := http.NewRequestWithContext(ctx, "GET", origin+"/test", nil)
			if err != nil {
				t.Fatal(err)
			}
			for _, key := range []string{"CF-Access-Client-Secret", "cf-access-token", "X-Krun-Access-Debug", "X-Krun-Access-User-Id", "Cf-Access-Jwt-Assertion"} {
				request.Header.Set(key, "untrusted")
			}
			request.Header.Set("Connection", "X-Krun-Access-User-Id, Cf-Access-Jwt-Assertion")
			request.Header.Set("Cookie", "a=1; CF_Authorization=untrusted; __Host-krun_access_state=untrusted; b=2")
			res, err := client.Do(request)
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			if mode == "anonymous" || mode == "denied" {
				if mode == "anonymous" && res.StatusCode != 401 || mode == "denied" && res.StatusCode != 403 {
					t.Fatal(res.StatusCode)
				}
				return
			}
			var h http.Header
			if err := json.NewDecoder(res.Body).Decode(&h); err != nil {
				t.Fatal(err)
			}
			if h.Get("Cookie") != "a=1; b=2" || strings.Contains(fmt.Sprint(h), "untrusted") {
				t.Error("reserved inputs not removed")
			}
			identity, err := client.Get(origin + devAccessPath + "get-identity")
			if err != nil {
				t.Fatal(err)
			}
			defer identity.Body.Close()
			if mode == "none" {
				if identity.StatusCode != 403 || h.Get("X-Krun-Access-Sub") != "" {
					t.Error("none exposed visitor")
				}
				return
			}
			if h.Get("X-Krun-Access-Sub") != "dev:alice" || h.Get("Cf-Access-Authenticated-User-Email") != "alice@example.org" {
				t.Error("missing identity")
			}
			var user struct {
				Groups []string
				Type   string
			}
			if err := json.NewDecoder(identity.Body).Decode(&user); err != nil || user.Type != "" || strings.Join(user.Groups, ",") != "infra,部门" {
				t.Error("incorrect groups")
			}
			token := h.Get("Cf-Access-Jwt-Assertion")
			if mode == "signed_jwt" {
				keyResponse, err := client.Get(summary["JWKS"])
				if err != nil {
					t.Fatal(err)
				}
				defer keyResponse.Body.Close()
				var keys jose.JSONWebKeySet
				if err := json.NewDecoder(keyResponse.Body).Decode(&keys); err != nil || len(keys.Keys) != 1 || !keys.Keys[0].IsPublic() {
					t.Fatal("invalid dev JWKS")
				}
				signed, err := jwt.ParseSigned(token, []jose.SignatureAlgorithm{jose.RS256})
				if err != nil {
					t.Fatal(err)
				}
				var claims jwt.Claims
				var raw struct {
					Aud  []string `json:"aud"`
					Type string   `json:"type"`
				}
				if err := signed.Claims(keys, &claims, &raw); err != nil {
					t.Fatal(err)
				}
				if raw.Type != "app" || len(raw.Aud) != 1 {
					t.Error("wrong assertion shape")
				}
				if signed.Headers[0].ExtraHeaders["typ"] != "krun-access-assertion+jwt" || claims.Expiry == nil || claims.Validate(jwt.Expected{Issuer: summary["Issuer"], AnyAudience: jwt.Audience{summary["Audience"]}, Subject: "dev:alice", Time: time.Now()}) != nil {
					t.Error("invalid dev claims")
				}
			} else if token != "" {
				t.Error("unexpected signed assertion")
			}
			ws, _, err := websocket.Dial(ctx, strings.Replace(origin, "http://", "ws://", 1)+"/ws", &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {origin}}})
			if err != nil {
				t.Fatal(err)
			}
			defer ws.CloseNow()
			_, data, err := ws.Read(ctx)
			if err != nil || string(data) != "alice" {
				t.Error("WebSocket identity missing")
			}
			events, err := client.Get(origin + "/events")
			if err != nil {
				t.Fatal(err)
			}
			defer events.Body.Close()
			if line, err := bufio.NewReader(events.Body).ReadString('\n'); err != nil || line != "data: alice\n" {
				t.Error("SSE stream blocked")
			}
		})
	}
}

func TestAccessDevChild(t *testing.T) {
	if mode := os.Getenv("KRUN_TEST_ACCESS_CHILD"); mode != "" {
		if os.Getenv("PORT") != "8787" {
			t.Fatal("missing target port")
		}
		issuer, aud, jwks := os.Getenv("ACCESS_ISSUER"), os.Getenv("ACCESS_AUD"), os.Getenv("ACCESS_JWKS_URL")
		if mode == "signed_jwt" {
			if aud == "" || issuer == "" || jwks != issuer+devAccessPath+"certs" {
				t.Fatal("child did not receive local verification settings")
			}
		} else if issuer != "" || aud != "" || jwks != "" {
			t.Fatal("unsigned mode injected verification settings")
		}
		return
	}
	for _, key := range []string{"ACCESS_ISSUER", "ACCESS_AUD", "ACCESS_JWKS_URL"} {
		t.Setenv(key, "")
	}
	for _, mode := range []string{"headers", "none", "signed_jwt"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("KRUN_TEST_ACCESS_CHILD", mode)
			args := []string{"access", "dev", "--port", "0", "--delivery", mode, "--", os.Args[0], "-test.run=^TestAccessDevChild$"}
			var out bytes.Buffer
			if err := Run(t.Context(), args, strings.NewReader(""), &out, io.Discard); err != nil {
				t.Fatalf("%v: %s", err, out.String())
			}
		})
	}
}

func TestAccessRejectsInvalidArguments(t *testing.T) {
	for _, args := range [][]string{
		{"dev", "--target", "https://outside.example.org:1234"},
		{"dev", "--target", "http://127.0.0.1:8788"},
		{"dev", "--anonymous", "--denied"},
		{"dev", "--delivery", "bogus"},
		{"token", "--url", "http://example.org"},
		{"token", "--url", "https://user@example.org"},
		{"token", "--url", "https://app.example.org/login"},
		{"service-tokens", "revoke", "--worker", "org-a/workers/test", "--env", "production", "--client-id", ".."},
	} {
		if err := Run(t.Context(), append([]string{"access"}, args...), strings.NewReader(""), io.Discard, io.Discard); err == nil {
			t.Fatalf("accepted %v", args)
		}
	}
}
