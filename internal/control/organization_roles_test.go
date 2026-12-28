package control

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"testing"
)

func grantOrganizationRole(t *testing.T, server *Server, role string) Assignment {
	t.Helper()
	input := fmt.Sprintf(`{
		"subject_kind":"user",
		"subject_id":"viewer",
		"role_id":%q,
		"scope_kind":"organization",
		"scope_id":"org-a",
		"conditions":{}
	}`, role)
	response := request(server, http.MethodPost, "/api/v1/orgs/org-a/role-assignments", "krun_cli_admin", input)
	if response.Code != http.StatusCreated {
		t.Fatalf("grant %s: %d %s", role, response.Code, response.Body.String())
	}
	var assignment Assignment
	if err := json.Unmarshal(response.Body.Bytes(), &assignment); err != nil {
		t.Fatal(err)
	}
	return assignment
}

func TestOrganizationRoleHTTPBoundaries(t *testing.T) {
	for _, role := range []string{"org_admin", "resource_editor", "viewer"} {
		t.Run(role, func(t *testing.T) {
			server, _ := testServer(t)
			grantOrganizationRole(t, server, role)
			managementStatus := http.StatusForbidden
			if role == "org_admin" {
				managementStatus = http.StatusOK
			}
			checks := []struct {
				method string
				path   string
				body   string
				status int
			}{
				{"GET", "/api/v1/orgs/org-a/workers/svc-a", "", http.StatusNotFound},
				{"POST", "/api/v1/orgs/org-a/workers", `{"name":"role-resource"}`, http.StatusForbidden},
				{"GET", "/api/v1/orgs/org-a/members", "", managementStatus},
				{"GET", "/api/v1/orgs/org-a/role-assignments", "", managementStatus},
				{"GET", "/api/v1/orgs/org-a/audit", "", managementStatus},
				{"GET", "/api/v1/system/users", "", http.StatusForbidden},
				{"GET", "/api/v1/system/audit", "", http.StatusForbidden},
				{"GET", "/api/v1/orgs/org-b/members", "", http.StatusForbidden},
				{"POST", "/api/v1/orgs/org-b/workers", `{"name":"cross-org"}`, http.StatusForbidden},
			}
			for _, check := range checks {
				response := request(server, check.method, check.path, "krun_cli_viewer", check.body)
				if response.Code != check.status {
					t.Errorf("%s %s: got %d, want %d: %s", check.method, check.path, response.Code, check.status, response.Body.String())
				}
			}
			if role != "org_admin" {
				response := request(server, "PATCH", "/api/v1/orgs/org-a", "krun_cli_viewer", `{"name":"cannot-edit","expected_revision":0,"allowed_sources":[]}`)
				if response.Code != http.StatusForbidden {
					t.Fatalf("ordinary role can edit organization: %d %s", response.Code, response.Body.String())
				}
				response = request(server, "POST", "/api/v1/orgs/org-a/role-assignments", "krun_cli_viewer", `{"subject_kind":"user","subject_id":"viewer","role_id":"org_admin","scope_kind":"organization","scope_id":"org-a","conditions":{}}`)
				if response.Code != http.StatusForbidden {
					t.Fatalf("ordinary role can escalate privileges: %d %s", response.Code, response.Body.String())
				}
			}
		})
	}
}

func TestRoleCatalogRejectsRemovedRoles(t *testing.T) {
	server, _ := testServer(t)
	response := request(server, "GET", "/api/v1/roles", "krun_cli_viewer", "")
	var catalog struct {
		Roles []string `json:"roles"`
	}
	if response.Code != http.StatusOK {
		t.Fatalf("role catalog: %d %s", response.Code, response.Body.String())
	}
	if err := json.Unmarshal(response.Body.Bytes(), &catalog); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(catalog.Roles, []string{"system_admin", "organization_super_admin", "organization_admin", "organization_read", "organization_audit", "all_workspaces_admin", "resource_editor", "viewer"}) {
		t.Fatalf("unexpected catalog: %d %s", response.Code, response.Body.String())
	}
	for _, role := range []string{"developer", "publisher"} {
		input := fmt.Sprintf(`{"subject_kind":"user","subject_id":"viewer","role_id":%q,"scope_kind":"organization","scope_id":"org-a","conditions":{}}`, role)
		response := request(server, "POST", "/api/v1/orgs/org-a/role-assignments", "krun_cli_admin", input)
		if response.Code != http.StatusUnprocessableEntity {
			t.Fatalf("removed role %s accepted: %d %s", role, response.Code, response.Body.String())
		}
	}
}

func TestLastOrganizationAdministratorCanRevokeAfterHandoff(t *testing.T) {
	server, store := testServer(t)
	grant := grantOrganizationRole(t, server, "org_admin")
	const base = "/api/v1/orgs/org-a"
	const self = "krun_cli_viewer"
	const systemAdmin = "krun_cli_admin"
	grantPath := base + "/role-assignments/" + grant.ID

	assertBlocked := func(method, path, token, body string) {
		t.Helper()
		response := request(server, method, path, token, body)
		var result struct {
			Error APIError `json:"error"`
		}
		if response.Code != http.StatusConflict || json.Unmarshal(response.Body.Bytes(), &result) != nil || result.Error.Code != "LAST_ORG_ADMIN" {
			t.Fatalf("%s %s: %d %s", method, path, response.Code, response.Body.String())
		}
	}
	assertRevokeBlocked := func(expectedID string) {
		t.Helper()
		response := request(server, http.MethodGet, base+"/role-assignments", self, "")
		var result struct {
			Items []struct {
				ID            string `json:"assignment_id"`
				RevokeBlocked bool   `json:"revoke_blocked"`
			} `json:"items"`
		}
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &result) != nil || len(result.Items) == 0 {
			t.Fatalf("list grants: %d %s", response.Code, response.Body.String())
		}
		for _, item := range result.Items {
			if item.RevokeBlocked != (item.ID == expectedID) {
				t.Errorf("grant %s: revoke_blocked = %v, only grant %q should be blocked", item.ID, item.RevokeBlocked, expectedID)
			}
		}
	}
	assertRevokeBlocked(grant.ID)
	assertBlocked(http.MethodDelete, grantPath, self, "")
	assertBlocked(http.MethodDelete, grantPath, systemAdmin, "")
	assertBlocked(http.MethodDelete, base+"/members/viewer", self, "")
	assertBlocked(http.MethodPut, grantPath, self, fmt.Sprintf(`{
		"subject_kind":"user", "subject_id":"viewer", "role_id":"resource_editor",
		"scope_kind":"organization", "scope_id":"org-a", "expected_revision":%d
	}`, grant.Revision))

	if err := store.Update(context.Background(), PartitionIAM, func(st *State) error {
		st.Groups["handoff"] = Group{
			ID: "handoff", Name: "Handoff", ScopeKind: "organization", ScopeID: "org-a", Revision: 1,
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	response := request(server, http.MethodPost, base+"/role-assignments", self, `{
		"subject_kind":"group", "subject_id":"handoff", "role_id":"org_admin",
		"scope_kind":"organization", "scope_id":"org-a"
	}`)
	if response.Code != http.StatusCreated {
		t.Fatalf("grant administrator to group: %d %s", response.Code, response.Body.String())
	}
	assertRevokeBlocked(grant.ID)
	assertBlocked(http.MethodDelete, grantPath, self, "")

	groupPath := base + "/groups/handoff"
	groupMemberPath := groupPath + "/members/admin"
	response = request(server, http.MethodPut, groupMemberPath, self, "")
	if response.Code != http.StatusOK {
		t.Fatalf("add successor: %d %s", response.Code, response.Body.String())
	}
	assertRevokeBlocked("")
	response = request(server, http.MethodDelete, grantPath, self, "")
	if response.Code != http.StatusNoContent {
		t.Fatalf("revoke after handoff: %d %s", response.Code, response.Body.String())
	}
	response = request(server, http.MethodGet, base+"/role-assignments", self, "")
	if response.Code != http.StatusForbidden {
		t.Fatalf("previous administrator retained management access: %d %s", response.Code, response.Body.String())
	}
	assertBlocked(http.MethodDelete, groupPath, systemAdmin, "")
	assertBlocked(http.MethodDelete, groupMemberPath, systemAdmin, "")
}

func TestRoleChangesRestrictExistingAPIKey(t *testing.T) {
	server, _ := testServer(t)
	grant := grantOrganizationRole(t, server, "resource_editor")
	response := request(server, "POST", "/api/v1/orgs/org-a/api-keys", "krun_cli_viewer", `{
		"name":"resource-access", "expires_in":3600,
		"policy":{"schema_version":1,"statements":[{
			"effect":"allow", "actions":["*"],
			"resource":{"kind":"*","organization_id":"org-a","all_in_organization":true},
			"conditions":{}
		}]}
	}`)
	var key struct{ Key string }
	if response.Code != http.StatusCreated || json.Unmarshal(response.Body.Bytes(), &key) != nil {
		t.Fatalf("create key: %d %s", response.Code, response.Body.String())
	}
	response = request(server, "PATCH", "/api/v1/orgs/org-a/models/model-a", key.Key, `{"name":"A","expected_revision":1}`)
	if response.Code != http.StatusOK {
		t.Fatalf("member key: %d %s", response.Code, response.Body.String())
	}
	response = request(server, "DELETE", "/api/v1/orgs/org-a/role-assignments/"+grant.ID, "krun_cli_admin", "")
	if response.Code != http.StatusNoContent {
		t.Fatalf("revoke member role: %d %s", response.Code, response.Body.String())
	}
	response = request(server, "PATCH", "/api/v1/orgs/org-a/models/model-a", key.Key, `{"name":"A","expected_revision":2}`)
	if response.Code != http.StatusForbidden {
		t.Fatalf("existing key retained revoked write permission: %d %s", response.Code, response.Body.String())
	}
	response = request(server, "GET", "/api/v1/orgs/org-a/models/model-a", key.Key, "")
	if response.Code != http.StatusOK {
		t.Fatalf("viewer key lost read access: %d %s", response.Code, response.Body.String())
	}
}

func TestWorkspaceAdminCanBuildCreateVersionPublishAndRollback(t *testing.T) {
	server, store, base := workerTestServerWithRole(t, "workspace_admin")
	payload, err := json.Marshal(map[string]any{
		"environment": "fix-demo",
		"entrypoint":  "index.ts",
		"files": map[string]string{
			"index.ts": `export default {
  fetch() {
    return new Response("member");
  }
};
`,
		},
		"idempotency_key": "member-build",
	})
	if err != nil {
		t.Fatal(err)
	}
	response := request(server, "POST", base+"/builds", "krun_cli_viewer", string(payload))
	if response.Code != http.StatusAccepted {
		t.Fatalf("member build: %d %s", response.Code, response.Body.String())
	}
	activeVersion := seedPublishedWorker(t, store)
	response = request(server, "POST", base+"/environments/production/versions", "krun_cli_viewer", `{"artifact_id":"art_secret","idempotency_key":"member-version"}`)
	var version WorkerVersion
	if response.Code != http.StatusCreated || json.Unmarshal(response.Body.Bytes(), &version) != nil {
		t.Fatalf("member version: %d %s", response.Code, response.Body.String())
	}
	var revision int
	if err := store.View(context.Background(), PartitionWorkers, func(st *State) error {
		revision = st.Workers.Workers["svc-a"].Environments["production"].Revision
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	publish := fmt.Sprintf(`{"version_id":%q,"expected_revision":%d,"idempotency_key":"member-publish"}`, version.ID, revision)
	response = request(server, "POST", base+"/environments/production/deployments", "krun_cli_viewer", publish)
	if response.Code != http.StatusAccepted {
		t.Fatalf("member publish: %d %s", response.Code, response.Body.String())
	}
	var operation WorkerOperation
	if err := json.Unmarshal(response.Body.Bytes(), &operation); err != nil {
		t.Fatal(err)
	}
	// Model the controller's completed publish before requesting a rollback.
	if err := store.Update(context.Background(), PartitionWorkers, func(st *State) error {
		service := st.Workers.Workers["svc-a"]
		environment := service.Environments["production"]
		environment.Version = version.ID
		environment.Confirmed = version.ID
		environment.Revision = revision + 1
		service.Environments["production"] = environment
		st.Workers.Workers["svc-a"] = service
		operation.State = "committed"
		st.Workers.Operations[operation.ID] = operation
		st.Workers.Histories["svc-a/production"] = []WorkerHistory{{Revision: revision, Version: activeVersion.ID}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	rollback := fmt.Sprintf(`{"version_id":%q,"expected_revision":%d,"idempotency_key":"member-rollback"}`, activeVersion.ID, revision+1)
	response = request(server, "POST", base+"/environments/production/rollbacks", "krun_cli_viewer", rollback)
	if response.Code != http.StatusAccepted {
		t.Fatalf("member rollback: %d %s", response.Code, response.Body.String())
	}
}

func TestWorkspaceProductPolicies(t *testing.T) {
	s, _, _ := cfTestServer(t)
	enableWorkerSecrets(s.Config.Workers)
	const admin = "krun_cli_admin"
	const user = "krun_cli_viewer"
	const org = "/api/v1/orgs/org-a"
	const roles = org + "/role-assignments"
	var w struct {
		ID string `json:"workspace_id"`
	}
	mustWorkspaceRequest(t, s, "POST", org+"/workspaces", admin, `{"name":"Scoped grants"}`, 201, &w)
	base := org + "/workspaces/" + w.ID
	hd := cfPrefix + "/accounts/" + w.ID + "/hyperdrive/configs"
	grant := func(kind, subject, role string, code int) string {
		t.Helper()
		body := fmt.Sprintf(`{"subject_kind":%q,"subject_id":%q,"scope_kind":"workspace","scope_id":%q,"role_id":%q}`, kind, subject, w.ID, role)
		var item Assignment
		mustWorkspaceRequest(t, s, "POST", roles, admin, body, code, &item)
		return item.ID
	}
	grantOrganizationRole(t, s, "organization_admin")
	mustWorkspaceRequest(t, s, "GET", base, user, "", 404, nil)
	grant("user", "viewer", "org_admin", 422)
	grant("user", "viewer", "system_admin", 422)
	dev := grant("user", "viewer", "developer", 201)
	mustWorkspaceRequest(t, s, "POST", base+"/workers", user, `{"name":"policy-worker"}`, 201, nil)
	mustWorkspaceRequest(t, s, "GET", hd, user, "", 403, nil)
	var group struct{ ID string }
	mustWorkspaceRequest(t, s, "POST", org+"/groups", admin, `{"name":"Database operators"}`, 201, &group)
	member := org + "/groups/" + group.ID + "/members/viewer"
	mustWorkspaceRequest(t, s, "PUT", member, admin, "", 200, nil)
	grant("group", group.ID, "hyperdrive_read", 201)
	mustWorkspaceRequest(t, s, "GET", hd, user, "", 200, nil)
	mustWorkspaceRequest(t, s, "POST", hd, user, `{}`, 403, nil)
	var perms struct{ Actions map[string]bool }
	mustWorkspaceRequest(t, s, "GET", base+"/permissions", user, "", 200, &perms)
	if !perms.Actions["worker.create"] || !perms.Actions["hyperdrive.read"] || perms.Actions["hyperdrive.manage"] || perms.Actions["storage.object.read"] {
		t.Fatalf("unexpected permissions: %+v", perms)
	}
	mustWorkspaceRequest(t, s, "DELETE", roles+"/"+dev, admin, "", 204, nil)
	mustWorkspaceRequest(t, s, "GET", base+"/workers", user, "", 403, nil)
	mustWorkspaceRequest(t, s, "GET", hd, user, "", 200, nil)
	var visible struct {
		Items []struct {
			ID string `json:"workspace_id"`
		}
	}
	mustWorkspaceRequest(t, s, "GET", "/api/v1/me/workspaces?view=mine", user, "", 200, &visible)
	found := false
	for _, item := range visible.Items {
		if item.ID == w.ID {
			found = true
		}
	}
	if !found {
		t.Fatal("group grant not visible in personal catalog")
	}
	mustWorkspaceRequest(t, s, "DELETE", member, admin, "", 200, nil)
	mustWorkspaceRequest(t, s, "GET", base, user, "", 404, nil)
}

func TestZoneRoutesDoNotGrantAccountOrOtherZoneAccess(t *testing.T) {
	s, _, _ := cfTestServer(t)
	suffix, _ := addTypedHostnameSuffixes(s.Config.Workers)
	other := suffix
	other.ID = "other"
	other.Domain = "other.test"
	s.Config.Workers.Domains = append(s.Config.Workers.Domains, other)
	const admin = "krun_cli_admin"
	const actor = "krun_cli_viewer"
	base := "/api/v1/orgs/org-a/workspaces/" + workerTestWS
	zones := cfPrefix + "/zones?account.id=" + workerTestWS
	var catalog struct{ Result []struct{ ID, Name string } }
	mustWorkspaceRequest(t, s, "GET", zones, admin, "", 200, &catalog)
	ids := map[string]string{}
	for _, zone := range catalog.Result {
		ids[zone.Name] = zone.ID
	}
	id := ids[suffix.Domain]
	if id == "" || ids[other.Domain] == "" {
		t.Fatalf("expected zones: %+v", catalog)
	}
	grant := func(role, z string, status int) string {
		t.Helper()
		var a Assignment
		body := fmt.Sprintf(`{"subject_kind":"user","subject_id":"viewer","role_id":%q,"conditions":{"zone_id":%q}}`, role, z)
		mustWorkspaceRequest(t, s, "POST", base+"/role-assignments", admin, body, status, &a)
		return a.ID
	}
	grant("zone_routes_read", "", 422)
	grant("zone_routes_edit", "unknown", 422)
	grant("domains_admin", id, 422)
	const orgPolicies = "/api/v1/orgs/org-a/role-assignments"
	orgGrant := func(workspace string, status int) string {
		t.Helper()
		var a Assignment
		body := fmt.Sprintf(`{"subject_kind":"user","subject_id":"viewer","scope_kind":"workspace","scope_id":%q,"role_id":"zone_routes_read","conditions":{"zone_id":%q}}`, workspace, id)
		mustWorkspaceRequest(t, s, "POST", orgPolicies, admin, body, status, &a)
		return a.ID
	}
	orgGrant("unknown", 422)
	read := orgGrant(workerTestWS, 201)
	mustWorkspaceRequest(t, s, "GET", zones, actor, "", 200, &catalog)
	if len(catalog.Result) != 1 || catalog.Result[0].ID != id {
		t.Fatalf("scoped catalog: %+v", catalog)
	}
	zone := cfPrefix + "/zones/" + id
	routes := zone + "/workers/routes"
	mustWorkspaceRequest(t, s, "GET", routes, actor, "", 200, nil)
	mustWorkspaceRequest(t, s, "GET", cfPrefix+"/zones/"+ids[other.Domain]+"/workers/routes", actor, "", 404, nil)
	mustWorkspaceRequest(t, s, "GET", base+"/domains", actor, "", 403, nil)
	mustWorkspaceRequest(t, s, "GET", zone+"/rulesets/phases/http_request_origin/entrypoint", actor, "", 403, nil)
	payload := `{"pattern":"shop.apps.test/api/*","script":"fixture"}`
	mustWorkspaceRequest(t, s, "POST", routes, actor, payload, 403, nil)
	write := grant("zone_routes_edit", id, 201)
	mustWorkspaceRequest(t, s, "POST", base+"/role-assignments", admin, `{"subject_kind":"user","subject_id":"viewer","role_id":"developer"}`, 201, nil)
	mustWorkspaceRequest(t, s, "POST", routes, actor, payload, 200, nil)
	mustWorkspaceRequest(t, s, "POST", cfPrefix+"/zones/"+ids[other.Domain]+"/workers/routes", actor, payload, 404, nil)
	mustWorkspaceRequest(t, s, "DELETE", base+"/role-assignments/"+write, admin, "", 204, nil)
	mustWorkspaceRequest(t, s, "POST", routes, actor, payload, 403, nil)
	mustWorkspaceRequest(t, s, "DELETE", base+"/role-assignments/"+read, admin, "", 204, nil)
	mustWorkspaceRequest(t, s, "GET", routes, actor, "", 404, nil)
}
