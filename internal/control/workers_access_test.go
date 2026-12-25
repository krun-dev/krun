package control

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/krun-dev/krun/internal/adapters/configstream"
	"github.com/krun-dev/krun/internal/config"
	"github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/securetoken"
	"github.com/krun-dev/krun/internal/storage"
)

func workerAccessFixture() config.AccessConfig {
	return config.AccessConfig{Enabled: true, PublicURL: "https://signin.example.org", DefaultIdentityDelivery: "headers",
		DefaultSessionDuration: "24h", MaxRulesPerPolicy: 3, Providers: []config.AccessProvider{{ID: "corp", UserIDClaim: "uid"}},
		RuleTypes: []config.AccessRuleType{{Type: "user"}}}
}

const accessInput = `{"mode":"restricted","providers":["corp"],"policy_version":1,
 "allow":[{"type":"user","value":"alice"}],"exclude":[{"type":"user","value":"bob"}],
 "identity_fields":["email"],"bypass_paths":["/healthz","/webhook/*"]}`

func TestWorkerAccessManagement(t *testing.T) {
	s, store, base := workerTestServer(t)
	path := base + "/environments/production/access"
	call := func(method, suffix, body string, status int) string {
		t.Helper()
		res := request(s, method, path+suffix, "krun_cli_admin", body)
		if res.Code != status || !strings.Contains(res.Header().Get("Cache-Control"), "no-store") {
			t.Fatalf("%s %s: %d %s", method, suffix, res.Code, res.Body.String())
		}
		if strings.Contains(res.Body.String(), `"propagation"`) {
			t.Fatal("Access response includes propagation state")
		}
		return res.Body.String()
	}
	if !strings.Contains(call("GET", "", "", 200), `"enabled":false`) {
		t.Fatal("unexpected activation")
	}
	call("PUT", "", accessInput, 503)
	s.Config.Access = workerAccessFixture()
	s.routes()
	if res := request(s, "PUT", path, "krun_cli_viewer", accessInput); res.Code != 403 {
		t.Fatalf("viewer write %d", res.Code)
	}
	if res := request(s, "GET", path, "krun_cli_viewer", ""); res.Code != 200 || !strings.Contains(res.Body.String(), `"can_manage":false`) {
		t.Fatalf("viewer read %d %s", res.Code, res.Body.String())
	}
	call("PUT", "", strings.Replace(accessInput, "/healthz", "/cdn-cgi/access/login", 1), 422)
	call("PUT", "", strings.Replace(accessInput, "/healthz", "/*", 1), 422)
	call("PUT", "", strings.Replace(accessInput, "user", "email", 1), 422)
	var out accessPolicyResponse
	if err := json.Unmarshal([]byte(call("PUT", "", accessInput, 200)), &out); err != nil || len(out.Aud) != 64 || out.PolicyVersion != 2 || !out.CanManage || out.Allow[0].Provider != "corp" {
		t.Fatalf("unexpected policy %+v: %v", out, err)
	}
	call("PUT", "", accessInput, 409)
	// Full GET responses (including read-only fields) must be accepted by PUT while unknown fields remain rejected.
	fullGet := call("GET", "", "", 200)
	var echoed accessPolicyResponse
	if err := json.Unmarshal([]byte(call("PUT", "", fullGet, 200)), &echoed); err != nil || echoed.PolicyVersion != 3 || echoed.Aud != out.Aud {
		t.Fatalf("echoed GET policy failed: %+v: %v", echoed, err)
	}
	call("PUT", "", `{"mode":"public","policy_version":3,"unknown_field":true}`, 400)
	payload := fmt.Sprintf(`{"name":"build","expires_at":%q}`, time.Now().UTC().Add(time.Hour).Format(time.RFC3339))
	var token struct {
		ID     string `json:"client_id"`
		Secret string `json:"client_secret"`
	}
	if err := json.Unmarshal([]byte(call("POST", "/service-tokens", payload, 201)), &token); err != nil || token.Secret == "" || token.ID == "" {
		t.Fatal("creation failed", err)
	}
	p, _, err := store.AccessPolicy(t.Context(), "svc-a", "production")
	if err != nil || p.PolicyVersion != 3 || len(p.ServiceTokens) != 1 || p.ServiceTokens[0].SecretHash != securetoken.Digest(token.Secret) {
		t.Fatal("incorrect stored service token", err)
	}
	for _, body := range []string{
		call("GET", "", "", 200),
		call("DELETE", "/service-tokens/"+token.ID, "", 200),
		call("POST", "/revoke", `{"mode":"revoke"}`, 200),
		call("POST", "/revoke", `{"mode":"reauthenticate"}`, 200),
	} {
		if strings.Contains(body, token.Secret) || strings.Contains(body, "secret_hash") || strings.Contains(body, securetoken.Digest(token.Secret)) {
			t.Fatal("leaked credential")
		}
	}
	call("DELETE", "/service-tokens/"+token.ID, "", 404)
	p, _, err = store.AccessPolicy(t.Context(), "svc-a", "production")
	if err != nil || p.RevokedBeforeMS == 0 || p.ReauthAfterMS == 0 || p.PolicyVersion != 5 || p.ServiceTokens[0].RevokedAt == nil {
		t.Fatal("revocation/version mismatch", err)
	}
	if other, _, err := store.AccessPolicy(t.Context(), "svc-a", "fix-demo"); err != nil || other.PolicyVersion != 1 || other.Mode != "public" {
		t.Fatal("environment leaked", err)
	}
}

func TestDecodeAccessUpdateAllowsReadOnlyFields(t *testing.T) {
	s := &Server{Config: config.Config{Access: workerAccessFixture()}}
	echoed := accessPolicyResponse{
		AccessPolicy: domain.AccessPolicy{
			AccessSettings: accessSettingsFixture(),
			WorkerID:       "worker-123",
			Environment:    "production",
			Aud:            "aud-123",
		},
		Enabled:        true,
		CanManage:      true,
		Domains:        []string{"app.example.test"},
		PrimaryDomains: []string{"app.example.test"},
		FixedDomains:   []string{"d-123-app.example.test"},
	}
	raw, err := json.Marshal(echoed)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPut, "/", strings.NewReader(string(raw)))
	req.Header.Set("Content-Type", "application/json")
	change, _, err := s.decodeAccessChange("update", req)
	if err != nil {
		t.Fatalf("expected echoed GET payload to decode, got %v", err)
	}
	if change.Settings.PolicyVersion != 1 || change.Settings.Mode != "restricted" || len(change.Settings.Allow) != 1 {
		t.Fatalf("unexpected decoded settings: %+v", change.Settings)
	}

	badReq := httptest.NewRequest(http.MethodPut, "/", strings.NewReader(`{"mode":"public","policy_version":1,"unknown_field":true}`))
	badReq.Header.Set("Content-Type", "application/json")
	if _, _, err := s.decodeAccessChange("update", badReq); err == nil {
		t.Fatal("expected unknown field to be rejected")
	}
}

func accessSettingsFixture() domain.AccessSettings {
	return domain.AccessSettings{PolicyVersion: 1, Mode: "restricted", Providers: []string{"corp"}, IdentityDelivery: "headers", SessionDuration: "24h",
		IdentityFields: []string{"user_id"}, Allow: []domain.AccessRule{{Type: "user", Provider: "corp", Value: "private-identity"}}, Exclude: []domain.AccessRule{}, BypassPaths: []string{"/healthz", "/webhook/*"}}
}

func TestAccessConcurrentCAS(t *testing.T) {
	store, _, _, host := seedRuntimeResourceSite(t)
	ctx := t.Context()
	const id = "site-000002"
	if allowed, err := store.StaticAccessAllowed(ctx, "ws-tenant", id); err != nil || !allowed {
		t.Fatal("public asset", err)
	}
	results := make(chan error, 8)
	for range cap(results) {
		go func() {
			results <- store.ChangeAccess(ctx, id, "production", storage.AccessChange{Action: "update", Settings: accessSettingsFixture()})
		}()
	}
	wins := 0
	for range cap(results) {
		err := <-results
		if err == nil {
			wins++
		} else if e, ok := err.(*domain.APIError); !ok || e.Code != "ACCESS_VERSION_CONFLICT" {
			t.Fatal(err)
		}
	}
	if wins != 1 {
		t.Fatal("CAS winners", wins)
	}
	p, g, err := store.AccessPolicyByHost(ctx, host)
	if err != nil || p.PolicyVersion != 2 || p.RuntimePool != "default" || g < 1 {
		t.Fatalf("resolution %+v %d %v", p, g, err)
	}
	if allowed, err := store.StaticAccessAllowed(ctx, "ws-tenant", id); err != nil || allowed {
		t.Fatal("protected asset", err)
	}
}

func TestAccessWatchAndRevocation(t *testing.T) {
	store, c, controller, host := seedRuntimeResourceSite(t)
	configureResourceSessionIdentity(t, controller, c)
	s := &Server{Store: store, Config: config.Config{Workers: c, Access: workerAccessFixture()}, workers: controller}
	server := httptest.NewServer(http.HandlerFunc(s.workerRuntimeResourceWatch))
	defer server.Close()
	ctx := t.Context()
	h := http.Header{"X-Runtime-Pool": []string{"default"}, "Authorization": []string{"Bearer " + c.RuntimePools[0].RuntimeToken}}
	url := "ws" + strings.TrimPrefix(server.URL, "http")
	if conn, res, err := websocket.Dial(ctx, url, &websocket.DialOptions{HTTPHeader: h}); err == nil || res == nil || res.StatusCode != 403 {
		if conn != nil {
			conn.CloseNow()
		}
		t.Fatal("accepted obsolete protocol", err)
	}
	h.Set("X-Krun-Access-Protocol", "1")
	conn, res, err := websocket.Dial(ctx, url, &websocket.DialOptions{HTTPHeader: h})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	if res.Header.Get("X-Krun-Access-Protocol") != "1" {
		t.Fatal("missing negotiation header")
	}
	write := func(f configstream.Frame) {
		t.Helper()
		if err := conn.Write(ctx, websocket.MessageBinary, configstream.Marshal(f)); err != nil {
			t.Fatal(err)
		}
	}
	read := func() configstream.Frame {
		t.Helper()
		bounded, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		_, raw, err := conn.Read(bounded)
		if err != nil {
			t.Fatal(err)
		}
		f, err := configstream.Unmarshal(raw)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	write(configstream.Frame{Type: "hello", PodUID: "pod-resource", SessionProof: strings.Repeat("a", 64)})
	welcome := read()
	write(configstream.Frame{Type: "resolve", Epoch: welcome.Epoch, RequestID: 1, Refs: []domain.ResourceRef{{Kind: "route", ID: "default/" + host}}})
	const id = "site-000002"
	if _, err := postgresTestPool(store).Exec(ctx, `INSERT INTO krun_access_service_tokens
		(worker_id,env_name,client_id,name,secret_hash,expires_at)
		VALUES('site-000002','production','expired-build','old','expired-hash',now()-interval '1 day')`); err != nil {
		t.Fatal(err)
	}
	var previous domain.ResourceRef
	for i, step := range []struct {
		action  string
		version int
	}{{"", 1}, {"update", 2}, {"reauthenticate", 3}, {"token.create", 3}, {"token.revoke", 3}} {
		op := step.action
		if i > 0 {
			change := storage.AccessChange{Action: op, Settings: accessSettingsFixture(), Token: domain.AccessServiceToken{ClientID: "build", SecretHash: securetoken.Digest("sample"), ExpiresAt: time.Now().Add(time.Hour)}}
			if err := store.ChangeAccess(ctx, id, "production", change); err != nil {
				t.Fatal(err)
			}
			s.runtimeResources().Invalidate(domain.ResourceRef{Kind: "access_policy", ID: id + "/production"})
		}
		var f configstream.Frame
		var payload string
		for attempts := 0; attempts < 10 && payload == ""; attempts++ {
			f = read()
			for _, resource := range f.Resources {
				if resource.Kind == "access_policy" {
					if previous.Incarnation == resource.Incarnation && resource.Generation <= previous.Generation {
						t.Fatalf("%s did not advance the runtime generation", op)
					}
					previous = resource.ResourceRef
					payload = string(resource.Payload)
				}
			}
		}
		if !strings.Contains(payload, fmt.Sprintf(`"policy_version":%d`, step.version)) ||
			strings.Contains(payload, "private-identity") || strings.Contains(payload, "exclude") ||
			strings.Contains(payload, "expired-hash") || strings.Contains(payload, securetoken.Digest("sample")) != (op == "token.create") {
			t.Fatalf("projection %s: %s", op, payload)
		}
		write(configstream.Frame{Type: "ack", Epoch: welcome.Epoch, Refs: f.Refs})
		if i == 0 {
			write(configstream.Frame{Type: "ready", Epoch: welcome.Epoch})
		}
	}
}
