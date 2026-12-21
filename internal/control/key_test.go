package control

import (
	"context"
	"encoding/json"
	"github.com/krun-dev/krun/internal/domain"
	"testing"
	"time"
)

func TestUserWildcardKeysStayWithinCurrentPermissions(t *testing.T) {
	for _, scope := range []string{"organization", "system"} {
		t.Run(scope, func(t *testing.T) {
			s, store := testServer(t)
			selector := `{"kind":"*","all_in_system":true}`
			path := "/api/v1/system/api-keys"
			if scope == "organization" {
				selector = `{"organization_id":"org-a","kind":"*","all_in_organization":true}`
				path = "/api/v1/orgs/org-a/api-keys"
			}
			w := request(s, "POST", path, "krun_cli_viewer", `{"name":"wildcard","expires_in":0,"policy":{"schema_version":1,"statements":[{"effect":"allow","actions":["*"],"resource":`+selector+`,"conditions":{}}]}}`)
			if w.Code != 201 {
				t.Fatal(w.Code, w.Body.String())
			}
			var issued struct {
				ID, Key  string
				Expires  *time.Time `json:"expires_at"`
				Metadata APIKey     `json:"metadata"`
			}
			if e := json.Unmarshal(w.Body.Bytes(), &issued); e != nil || issued.Expires != nil || issued.Metadata.Expires != nil {
				t.Fatal("permanent expiry must be null", e)
			}
			update := `{"name":"renamed","expected_revision":1,"policy":{"schema_version":1,"statements":[{"effect":"allow","actions":["*"],"resource":` + selector + `,"conditions":{}}]}}`
			if request(s, "PATCH", "/api/v1/api-keys/"+issued.ID, "krun_cli_viewer", update).Code != 200 {
				t.Fatal("permanent key cannot update its policy")
			}
			if request(s, "GET", "/api/v1/orgs/org-a/models/model-a", issued.Key, "").Code != 200 {
				t.Fatal("viewer wildcard cannot read its service")
			}
			if request(s, "PATCH", "/api/v1/orgs/org-a/models/model-a", issued.Key, `{"name":"forbidden","expected_revision":1}`).Code != 403 {
				t.Fatal("wildcard escalated viewer to writer")
			}
			if request(s, "GET", "/api/v1/system/users", issued.Key, "").Code != 403 || request(s, "GET", "/api/v1/orgs/org-b/models/model-b", issued.Key, "").Code != 404 {
				t.Fatal("wildcard escaped user permissions")
			}
			if request(s, "POST", "/api/v1/orgs/org-a/groups", issued.Key, `{"name":"forbidden"}`).Code != 403 {
				t.Fatal("wildcard key accessed session-only IAM")
			}
			if request(s, "GET", "/api/v1/api-keys/"+issued.ID, "krun_cli_viewer", "").Code != 200 || request(s, "GET", "/api/v1/api-keys/"+issued.ID, "krun_cli_admin", "").Code != 200 {
				t.Fatal("owner/admin cannot inspect key")
			}
			// Snapshot round trips must preserve nil deadlines and wildcard policies.
			_ = store.Update(context.Background(), PartitionAll, func(st *State) error {
				st.Resources["future"] = Resource{ID: "future", Kind: "model", Organization: "org-a", Name: "future"}
				return nil
			})
			if request(s, "GET", "/api/v1/orgs/org-a/models/future", issued.Key, "").Code != 200 {
				t.Fatal("future resource not included in wildcard")
			}
			_ = store.Update(context.Background(), PartitionAll, func(st *State) error { delete(st.Assignments, "viewer"); return nil })
			if request(s, "GET", "/api/v1/orgs/org-a/models/model-a", issued.Key, "").Code != 404 {
				t.Fatal("revoked role remained usable through wildcard")
			}
			if request(s, "DELETE", "/api/v1/api-keys/"+issued.ID, "krun_cli_viewer", "").Code != 204 || request(s, "GET", "/api/auth/me", issued.Key, "").Code != 401 {
				t.Fatal("permanent key could not be revoked")
			}
		})
	}
}

func TestExactTemplatesUseLiveUserPermissions(t *testing.T) {
	st, _, viewer := fixture()
	policy := Policy{Version: 1, Statements: []Statement{{Effect: "allow", Actions: []string{"*"}, Resource: Selector{Kind: "model", Organization: "org-a", IDs: []string{"model-a"}}}}}
	if e := validatePolicy(st, Principal{User: viewer}, "org-a", "organization", policy); e != nil {
		t.Fatal("ordinary user cannot select all actions", e)
	}
	key := APIKey{ID: "key", Organization: "org-a", ScopeKind: "organization", Policy: policy}
	target, _ := resolve(st, "model", "model-a", "production")
	check := func(want bool) {
		t.Helper()
		d, e := Authorize(st, Principal{User: viewer, Key: &key}, "model.publish", target)
		if e != nil || d.Allowed != want {
			t.Fatal(d, e)
		}
	}
	check(false)
	st.Assignments["publisher"] = Assignment{ID: "publisher", SubjectKind: "user", SubjectID: viewer.ID, Role: "member", ScopeKind: "model", ScopeID: "model-a"}
	check(true)
	org := st.Organizations["org-a"]
	org.Sources = []string{"another-source"}
	st.Organizations[org.ID] = org
	check(false)
	org.Sources = nil
	st.Organizations[org.ID] = org
	delete(st.Members, memberKey("org-a", viewer.ID))
	check(false)
}

func TestWildcardConditionsKindsAndDeny(t *testing.T) {
	st, admin, viewer := fixture()
	st.Workspaces[workerTestWS] = domain.Workspace{ID: workerTestWS, Organization: "org-a"}
	st.Resources["svc-a"] = Resource{ID: "svc-a", Kind: "worker", Organization: "org-a", Workspace: workerTestWS}
	policy := Policy{Version: 1, Statements: []Statement{
		{Effect: "allow", Actions: []string{"*"}, Resource: Selector{Kind: "model", AllSystem: true}, Conditions: Conditions{Environments: []string{"version-candidate"}}},
		{Effect: "deny", Actions: []string{"*"}, Resource: Selector{Kind: "model", Organization: "org-a", IDs: []string{"model-a"}}, Conditions: Conditions{Environments: []string{"production"}}},
	}}
	if e := validatePolicy(st, Principal{User: viewer}, "", "system", policy); e != nil {
		t.Fatal(e)
	}
	key := APIKey{ID: "key", ScopeKind: "system", Policy: policy}
	for _, tc := range []struct {
		kind, id, env string
		allowed       bool
	}{{"model", "model-a", "version-candidate", true}, {"model", "model-a", "production", false}, {"worker", "svc-a", "version-candidate", false}} {
		target, _ := resolve(st, tc.kind, tc.id, tc.env)
		d, e := Authorize(st, Principal{User: viewer, Key: &key}, tc.kind+".read", target)
		if e != nil || d.Allowed != tc.allowed {
			t.Fatalf("%+v: %+v %v", tc, d, e)
		}
	}
	worker, _ := resolve(st, "worker", "svc-a", "version-candidate")
	shared, err := Authorize(st, Principal{User: admin, Key: &key}, "log.read", worker)
	if err != nil || !shared.UserAllowed || shared.KeyAllowed || shared.Allowed {
		t.Fatal("shared action escaped the key's selected resource kind", shared, err)
	}
	policy.Statements[0].Conditions = Conditions{}
	key.Policy = policy
	target, _ := resolve(st, "model", "model-a", "production")
	d, e := Authorize(st, Principal{User: viewer, Key: &key}, "model.read", target)
	if e != nil || d.Allowed || !d.UserAllowed || d.KeyAllowed {
		t.Fatal("wildcard deny ignored", d, e)
	}
	if validatePolicy(st, Principal{User: viewer}, "org-a", "organization", policy) == nil {
		t.Fatal("organization key accepted system selector")
	}
	policy.Statements = []Statement{{Effect: "allow", Actions: []string{"worker.read"}, Resource: Selector{Kind: "model", AllSystem: true}}}
	if validatePolicy(st, Principal{User: viewer}, "", "system", policy) == nil {
		t.Fatal("typed system wildcard accepted incompatible action")
	}
}

func TestKeyExpiryAndOwnerIsolation(t *testing.T) {
	s, store := testServer(t)
	for _, seconds := range []int{-1, 1, 59, 90*86400 + 1} {
		input, _ := json.Marshal(map[string]any{"name": "expiry", "expires_in": seconds, "policy": Policy{Version: 1, Statements: []Statement{{Effect: "allow", Actions: []string{"*"}, Resource: Selector{Kind: "*", AllSystem: true}}}}})
		if w := request(s, "POST", "/api/v1/system/api-keys", "krun_cli_viewer", string(input)); w.Code != 422 {
			t.Fatal("invalid expiry accepted", seconds, w.Code)
		}
	}
	w := request(s, "POST", "/api/v1/system/api-keys", "krun_cli_admin", `{"name":"finite","expires_in":60,"policy":{"schema_version":1,"statements":[{"effect":"allow","actions":["*"],"resource":{"kind":"*","all_in_system":true},"conditions":{}}]}}`)
	var issued struct {
		ID, Key  string
		Metadata APIKey
	}
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &issued) != nil || issued.Metadata.Expires == nil {
		t.Fatal(w.Code, "finite expiry missing")
	}
	if request(s, "GET", "/api/v1/api-keys/"+issued.ID, "krun_cli_viewer", "").Code != 404 {
		t.Fatal("ordinary user inspected another user's global key")
	}
	if w := request(s, "GET", "/api/v1/system/api-keys", "krun_cli_viewer", ""); w.Code != 200 || w.Body.String() == "" {
		t.Fatal("personal key list unavailable")
	} else {
		var list struct{ Items []APIKey }
		_ = json.Unmarshal(w.Body.Bytes(), &list)
		if len(list.Items) != 0 {
			t.Fatal("personal key list leaked another owner")
		}
	}
	_ = store.Update(context.Background(), PartitionAll, func(st *State) error {
		key := st.Keys[issued.ID]
		past := now().Add(-time.Second)
		key.Expires = &past
		st.Keys[key.ID] = key
		return nil
	})
	if request(s, "GET", "/api/auth/me", issued.Key, "").Code != 401 {
		t.Fatal("expired key authenticated")
	}
	input := `{"name":"expired","expected_revision":1,"policy":{"schema_version":1,"statements":[{"effect":"allow","actions":["*"],"resource":{"kind":"*","all_in_system":true},"conditions":{}}]}}`
	if request(s, "PATCH", "/api/v1/api-keys/"+issued.ID, "krun_cli_admin", input).Code != 409 {
		t.Fatal("expired key updated")
	}
}

func TestPostgresAPIKeyRotationExpiryAndRevocation(t *testing.T) {
	s, store := testServer(t)
	ctx := t.Context()
	const admin = "krun_cli_admin"
	const base = "/api/v1/me/api-keys"
	var issued struct{ ID, Key string }
	mustWorkspaceRequest(t, s, "POST", base, admin, `{"name":"rotation","expires_in":3600}`, 201, &issued)
	path := base + "/" + issued.ID
	rotate := func(body string) string {
		t.Helper()
		var replacement struct{ Key string }
		mustWorkspaceRequest(t, s, "POST", path+"/rotations", admin, body, 200, &replacement)
		return replacement.Key
	}
	verify := func(secret string, status int) {
		t.Helper()
		mustWorkspaceRequest(t, s, "GET", "/api/auth/me", secret, "", status, nil)
	}
	previous := rotate(`{"expected_revision":1,"overlap_seconds":900}`)
	verify(issued.Key, 200)
	verify(previous, 200)
	current := rotate(`{"expected_revision":2,"overlap_seconds":900}`)
	mustWorkspaceRequest(t, s, "POST", path+"/rotations", admin, `{"expected_revision":2}`, 409, nil)
	verify(issued.Key, 401)
	verify(previous, 200)
	verify(current, 200)

	db := postgresTestPool(store)
	if _, err := db.Exec(ctx, `UPDATE krun_api_key_credentials SET expires_at=now()
		WHERE key_id=$1 AND hash=$2`, issued.ID, digest(previous)); err != nil {
		t.Fatal(err)
	}
	verify(previous, 401)
	verify(current, 200)
	if err := store.RetainExpired(ctx); err != nil {
		t.Fatal(err)
	}
	assertCredentialCounts := func(wantCurrent, wantHistorical int) {
		t.Helper()
		var active, historical int
		err := db.QueryRow(ctx, `SELECT count(*) FILTER (WHERE expires_at IS NULL),
			count(*) FILTER (WHERE expires_at IS NOT NULL)
			FROM krun_api_key_credentials WHERE key_id=$1`, issued.ID).Scan(&active, &historical)
		if err != nil || active != wantCurrent || historical != wantHistorical {
			t.Fatalf("credential rows: current=%d history=%d err=%v", active, historical, err)
		}
	}
	assertCredentialCounts(1, 0)

	previous, current = current, rotate(`{"expected_revision":3,"overlap_seconds":900}`)
	if _, err := db.Exec(ctx, `UPDATE krun_api_keys SET expires_at=now() WHERE key_id=$1`, issued.ID); err != nil {
		t.Fatal(err)
	}
	verify(previous, 401)
	verify(current, 401)
	if _, err := db.Exec(ctx, `UPDATE krun_api_keys SET expires_at=now()+interval '1 hour' WHERE key_id=$1`, issued.ID); err != nil {
		t.Fatal(err)
	}
	verify(previous, 200)
	verify(current, 200)
	mustWorkspaceRequest(t, s, "DELETE", path, admin, "", 204, nil)
	verify(previous, 401)
	verify(current, 401)
	if err := store.RetainExpired(ctx); err != nil {
		t.Fatal(err)
	}
	assertCredentialCounts(1, 0)
}

func TestSystemSelectorIsLimitedToPlatformResources(t *testing.T) {
	st, admin, _ := fixture()
	policy := Policy{Version: 1, Statements: []Statement{{Effect: "allow", Actions: []string{"*"}, Resource: Selector{Kind: "system", AllSystem: true}}}}
	if err := validatePolicy(st, Principal{User: admin}, "", "system", policy); err != nil {
		t.Fatal(err)
	}
	key := APIKey{ID: "platform-only", Owner: admin.ID, ScopeKind: "system", Policy: policy}
	target, err := resolve(st, "worker", "svc-a", "production")
	if err != nil {
		t.Fatal(err)
	}
	decision, err := Authorize(st, Principal{User: admin, Key: &key}, "worker.read", target)
	if err != nil || decision.Allowed {
		t.Fatalf("platform selector granted service access: %+v %v", decision, err)
	}
	policy.Statements[0].Actions = []string{"worker.read"}
	if err := validatePolicy(st, Principal{User: admin}, "", "system", policy); err == nil {
		t.Fatal("cross-kind platform statement accepted")
	}
}
