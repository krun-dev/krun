package control

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/krun-dev/krun/internal/domain"
)

func TestWorkspaceGuestSessionAndPersonalKeyIsolation(t *testing.T) {
	s, store, _ := cfTestServer(t)
	if err := store.Update(context.Background(), PartitionIAM, func(st *State) error {
		st.Users["guest"] = User{ID: "guest", Source: "local", Subject: "guest", Status: "active", AuthVersion: 1}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	insertTestSession(t, store, "workspace-browser-session", Session{User: "guest", CSRF: "workspace-csrf"})

	run := func(method, path, credential, body string, status int, out any) {
		t.Helper()
		var response *httptest.ResponseRecorder
		if credential == "browser" {
			req := httptest.NewRequest(method, path, strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Origin", "http://127.0.0.1:8080")
			req.Header.Set("X-CSRF-Token", "workspace-csrf")
			req.AddCookie(&http.Cookie{Name: s.cookieName("session"), Value: "workspace-browser-session"})
			response = httptest.NewRecorder()
			s.ServeHTTP(response, req)
		} else {
			response = request(s, method, path, credential, body)
		}
		if response.Code != status {
			t.Fatalf("%s %s returned %d, want %d: %s", method, path, response.Code, status, response.Body.String())
		}
		if out != nil {
			if err := json.Unmarshal(response.Body.Bytes(), out); err != nil {
				t.Fatal(err)
			}
		}
	}

	const admin = "krun_cli_admin"
	const collection = "/api/v1/orgs/org-a/workspaces"
	var first, second domain.Workspace
	run("POST", collection, admin, `{"name":"Orders"}`, 201, &first)
	run("POST", collection, admin, `{"name":"Platform"}`, 201, &second)
	firstPath, secondPath := collection+"/"+first.ID, collection+"/"+second.ID

	var resourceA, resourceB Resource
	run("POST", firstPath+"/models", admin, `{"name":"Catalog"}`, 201, &resourceA)
	run("POST", secondPath+"/models", admin, `{"name":"Catalog"}`, 201, &resourceB)
	if resourceA.Workspace != first.ID || resourceB.Workspace != second.ID || resourceA.ID == resourceB.ID {
		t.Fatalf("incorrect resource ownership: %+v, %+v", resourceA, resourceB)
	}
	var worker Resource
	run("POST", firstPath+"/workers", admin, `{"name":"orders-guest-test"}`, 201, &worker)
	run("POST", secondPath+"/workers", admin, `{"name":"platform-guest-test"}`, 201, nil)

	var personal struct {
		Key string `json:"key"`
	}
	run("POST", "/api/v1/me/api-keys", "browser", `{"name":"CLI","expires_in":3600}`, 201, &personal)
	if personal.Key == "" {
		t.Fatal("missing personal Key secret")
	}
	var invite domain.WorkspaceInvitation
	run("POST", firstPath+"/invitations", admin, `{"user_id":"guest","role":"viewer"}`, 201, &invite)
	run("GET", firstPath+"/invitations", admin, "", 200, nil)
	run("GET", cfPrefix+"/accounts/"+first.ID+"/members/"+invite.ID, admin, "", 200, nil)
	run("POST", firstPath+"/invitations", admin, `{"user_id":"guest","role":"developer"}`, 409, nil)
	accept := firstPath + "/invitations/" + invite.ID + "/accept"
	run("GET", firstPath, personal.Key, "", 404, nil)
	run("POST", accept, personal.Key, "", 403, nil)
	run("POST", accept, "krun_cli_viewer", "", 404, nil)
	run("POST", accept, "browser", "", 201, nil)
	run("POST", accept, "browser", "", 404, nil)
	run("GET", firstPath+"/members", admin, "", 200, nil)
	run("GET", cfPrefix+"/accounts/"+first.ID+"/members/guest", admin, "", 200, nil)
	run("GET", cfPrefix+"/accounts/"+first.ID+"/members", "browser", "", 403, nil)

	for _, credential := range []string{"browser", personal.Key} {
		var list struct {
			Items []domain.Workspace `json:"items"`
		}
		run("GET", "/api/v1/me/workspaces", credential, "", 200, &list)
		if len(list.Items) != 1 || list.Items[0].ID != first.ID {
			t.Fatalf("wrong discovery result: %+v", list.Items)
		}
		var models struct {
			Items []Resource `json:"items"`
		}
		run("GET", firstPath+"/models", credential, "", 200, &models)
		if len(models.Items) != 1 || models.Items[0].ID != resourceA.ID {
			t.Fatalf("wrong resource list: %+v", models.Items)
		}
		run("GET", firstPath+"/models/"+resourceA.ID, credential, "", 200, nil)
		run("GET", firstPath+"/workers/"+worker.ID, credential, "", 200, nil)
		run("GET", firstPath+"/workers/"+worker.Locator, credential, "", 200, nil)
		var workerList struct{ Items []Resource }
		run("GET", firstPath+"/workers?worker="+worker.Locator, credential, "", 200, &workerList)
		if len(workerList.Items) != 1 || workerList.Items[0].ID != worker.ID {
			t.Fatalf("workspace Worker selector returned: %+v", workerList)
		}
		run("GET", firstPath+"/workers?worker=platform-guest-test", credential, "", 200, &workerList)
		if len(workerList.Items) != 0 {
			t.Fatalf("sibling Worker leaked into Workspace list: %+v", workerList)
		}
		run("GET", firstPath+"/permissions", credential, "", 200, nil)
		run("GET", secondPath+"/permissions", credential, "", 404, nil)
		var accounts struct{ Result []struct{ ID string } }
		run("GET", cfPrefix+"/accounts", credential, "", 200, &accounts)
		if len(accounts.Result) != 1 || accounts.Result[0].ID != first.ID {
			t.Fatalf("wrong Cloudflare account discovery: %+v", accounts)
		}
		run("GET", cfPrefix+"/accounts/"+first.ID+"/workers/scripts/"+worker.Locator+"/versions", credential, "", 200, nil)
		var parents struct{ Result []struct{ ID string } }
		run("GET", cfPrefix+"/accounts/"+first.ID+"/organizations", credential, "", 200, &parents)
		if len(parents.Result) != 1 || parents.Result[0].ID != first.Organization {
			t.Fatalf("wrong Workspace parent organization: %+v", parents)
		}
		run("GET", cfPrefix+"/organizations/"+first.Organization, credential, "", 404, nil)
		run("GET", cfPrefix+"/accounts/"+second.ID, credential, "", 404, nil)
		run("GET", secondPath+"/models", credential, "", 404, nil)
		run("GET", secondPath+"/models/"+resourceB.ID, credential, "", 404, nil)
		run("GET", firstPath+"/models/"+resourceB.ID, credential, "", 404, nil)
		run("GET", "/api/v1/orgs/org-b/workspaces/"+first.ID, credential, "", 404, nil)
		run("GET", "/api/v1/orgs/org-a/models/"+resourceA.ID, credential, "", 404, nil)
		run("GET", "/api/v1/orgs/org-a/workers/"+worker.ID, credential, "", 404, nil)
		run("GET", "/api/v1/orgs/org-a/members", credential, "", 403, nil)
		run("PATCH", firstPath+"/models/"+resourceA.ID, credential, `{"name":"Denied","expected_revision":1}`, 403, nil)
	}
	run("GET", firstPath+"/models/"+resourceA.ID, "krun_cli_viewer", "", 404, nil)
	run("DELETE", firstPath+"/members/guest", admin, "", 204, nil)
	run("POST", accept, "browser", "", 404, nil)
	run("GET", firstPath+"/models/"+resourceA.ID, "browser", "", 404, nil)
	run("GET", firstPath+"/models/"+resourceA.ID, personal.Key, "", 404, nil)
	run("GET", cfPrefix+"/accounts/"+first.ID, personal.Key, "", 404, nil)
}

func TestPersonalCatalogSeparatesSystemAndMemberAccess(t *testing.T) {
	s, _ := serverWithFixture(t, func(st *State) {
		delete(st.Members, memberKey("org-b", "admin"))
		st.Assignments["owned"] = Assignment{
			ID: "owned", SubjectKind: "user", SubjectID: "admin",
			Role: "org_admin", ScopeKind: "organization", ScopeID: "org-a",
		}
		for id, org := range map[string]string{"ws-owned": "org-a", "ws-guest": "org-b", "ws-other": "org-b"} {
			st.Workspaces[id] = domain.Workspace{ID: id, Organization: org, Name: id, Revision: 1, OwnershipRevision: 1}
		}
		st.WorkspaceMembers[memberKey("ws-guest", "admin")] = domain.WorkspaceMember{
			Workspace: "ws-guest", User: "admin", Role: "viewer",
		}
	})

	const orgs = "/api/v1/orgs"
	const spaces = "/api/v1/me/workspaces"
	const guest = "/api/v1/orgs/org-b/workspaces/ws-guest/permissions"
	for _, tc := range []struct {
		query  string
		manage bool
	}{
		{"?view=mine", false}, {"", true},
	} {
		var list struct {
			Items []struct {
				ID     string `json:"workspace_id"`
				Manage bool   `json:"manage_members"`
			} `json:"items"`
		}
		mustWorkspaceRequest(t, s, "GET", spaces+tc.query, "krun_cli_admin", "", 200, &list)
		found := false
		for _, w := range list.Items {
			if w.ID == "ws-guest" {
				found = true
				if w.Manage != tc.manage {
					t.Fatalf("%s: guest manage = %v", tc.query, w.Manage)
				}
			}
		}
		if !found {
			t.Fatal("missing guest workspace")
		}
		var result struct {
			Actions map[string]bool `json:"actions"`
		}
		mustWorkspaceRequest(t, s, "GET", guest+tc.query, "krun_cli_admin", "", 200, &result)
		if !result.Actions["worker.list"] || result.Actions["worker.create"] != tc.manage {
			t.Fatalf("unexpected guest permissions %s: %v", tc.query, result.Actions)
		}
	}
	mustWorkspaceRequest(t, s, "GET", orgs+"/org-b/permissions?view=mine", "krun_cli_admin", "", 404, nil)
	mustWorkspaceRequest(t, s, "GET", orgs+"/org-b/permissions", "krun_cli_admin", "", 200, nil)
	for _, tc := range []struct {
		path string
		user string
		want string
	}{
		{orgs + "?view=mine", "admin", "org-a"},
		{spaces + "?view=mine", "admin", "ws-guest,ws-owned"},
		{orgs, "admin", "org-a,org-b"},
		{spaces, "admin", "ws-guest,ws-other,ws-owned"},
		{spaces + "?organization_id=org-b", "admin", "ws-guest,ws-other"},
		{orgs + "?view=mine", "viewer", "org-a"},
		{spaces + "?organization_id=org-b", "viewer", ""},
	} {
		t.Run(tc.user+tc.path, func(t *testing.T) {
			var response struct {
				Items []struct {
					Name string `json:"name"`
				} `json:"items"`
			}
			mustWorkspaceRequest(t, s, http.MethodGet, tc.path, "krun_cli_"+tc.user, "", http.StatusOK, &response)
			var names []string
			for _, item := range response.Items {
				names = append(names, item.Name)
			}
			if got := strings.Join(names, ","); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestOrganizationListDirectoryMembership(t *testing.T) {
	s, _ := serverWithFixture(t, func(st *State) {
		// The viewer belongs to org-a directly and to org-b only through SSO.
		addGrant := func(org, user string, expires time.Time) {
			st.Organizations[org] = Organization{ID: org, Name: org}
			st.DirectoryMappings[domain.DirectoryKey("sso", "organization", org)] = domain.DirectoryMapping{
				Namespace: "sso", Kind: "organization", ExternalID: org, TargetID: org, Active: true, Revision: 1,
			}
			st.DirectoryGrants[domain.DirectoryKey("sso", "organization", org, user)] = domain.DirectoryGrant{
				Namespace: "sso", Kind: "organization", MappingExternalID: org, TargetID: org,
				UserID: user, Role: "member", Expires: expires,
			}
		}
		now := time.Now()
		addGrant("org-b", "viewer", now.Add(time.Hour))
		addGrant("expired", "viewer", now.Add(-time.Hour))
		addGrant("other", "admin", now.Add(time.Hour))
	})

	for _, path := range []string{"/api/v1/orgs?view=mine", "/api/v1/orgs"} {
		t.Run(path, func(t *testing.T) {
			var response struct{ Items []domain.Organization }
			mustWorkspaceRequest(t, s, http.MethodGet, path, "krun_cli_viewer", "", http.StatusOK, &response)
			orgs := response.Items
			if len(orgs) != 2 || orgs[0].ID != "org-a" || orgs[1].ID != "org-b" {
				t.Fatalf("got %+v, want only org-a and org-b", orgs)
			}
		})
	}
}

func TestDepartmentDirectoryOnlyDisclosesAdditionalNames(t *testing.T) {
	s, _ := serverWithFixture(t, func(st *State) {
		for _, org := range []string{"org-b", "expired", "outside"} {
			st.Organizations[org] = Organization{ID: org, Name: org}
			st.DirectoryMappings[domain.DirectoryKey("sso", "organization", org)] = domain.DirectoryMapping{
				Namespace: "sso", Kind: "organization", ExternalID: org, TargetID: org, Active: true, Revision: 1,
			}
			if org == "outside" {
				continue
			}
			expires := time.Now().Add(time.Hour)
			if org == "expired" {
				expires = time.Now().Add(-time.Hour)
			}
			for _, user := range []string{"viewer", "admin"} {
				st.DirectoryGrants[domain.DirectoryKey("sso", "organization", org, user)] = domain.DirectoryGrant{
					Namespace: "sso", Kind: "organization", MappingExternalID: org, TargetID: org, UserID: user, Role: "member", Expires: expires,
				}
			}
		}
		for name, org := range map[string]string{"portal": "org-b", "shared": "org-b", "hidden": "org-b", "old": "expired", "foreign": "outside"} {
			id := "ws-" + name
			if name == "portal" {
				id = workerTestWS
			}
			st.Workspaces[id] = domain.Workspace{ID: id, Name: name, Organization: org, Revision: 1, OwnershipRevision: 1}
		}
		for _, user := range []string{"viewer", "admin"} {
			st.WorkspaceMembers[memberKey("ws-shared", user)] = domain.WorkspaceMember{Workspace: "ws-shared", User: user, Role: "viewer"}
			st.AccessBlocks[domain.DirectoryKey("workspace", "ws-hidden", user)] = domain.AccessBlock{Kind: "workspace", TargetID: "ws-hidden", UserID: user}
		}
	})
	s.Config.Workers = testWorkersConfig()
	s.routes()
	enableTestObjectStorage(t, s)
	enableWorkerSecrets(s.Config.Workers)
	const mine = "/api/v1/me/workspaces?view=mine"
	for _, tc := range []struct{ user, query, want string }{
		{"viewer", "", "null"},
		{"viewer", "&directory_org=org-b", `[{"name":"portal"}]`},
		{"admin", "&directory_org=org-b", `[{"name":"portal"}]`},
		{"viewer", "&directory_org=outside", "[]"},
		{"admin", "&directory_org=outside", "[]"},
		{"viewer", "&directory_org=expired", "[]"},
	} {
		t.Run(tc.user+tc.query, func(t *testing.T) {
			var result struct {
				Items     []domain.Workspace
				Directory []map[string]any
			}
			mustWorkspaceRequest(t, s, http.MethodGet, mine+tc.query, "krun_cli_"+tc.user, "", 200, &result)
			if len(result.Items) != 1 || result.Items[0].ID != "ws-shared" {
				t.Fatalf("changed readable accounts: %+v", result.Items)
			}
			raw, err := json.Marshal(result.Directory)
			if err != nil || string(raw) != tc.want {
				t.Fatalf("directory = %s, want %s, err = %v", raw, tc.want, err)
			}
		})
	}
	const path = "/api/v1/orgs/org-b/workspaces/" + workerTestWS
	mustWorkspaceRequest(t, s, http.MethodGet, path, "krun_cli_viewer", "", 404, nil)
	mustWorkspaceRequest(t, s, http.MethodGet, path+"/permissions", "krun_cli_viewer", "", 404, nil)
	const cf = cfPrefix + "/accounts/" + workerTestWS
	for _, endpoint := range []string{path + "/workers", path + "/buckets", path + "/domains", cf + "/r2/buckets", cf + "/hyperdrive/configs"} {
		t.Run(endpoint, func(t *testing.T) {
			mustWorkspaceRequest(t, s, http.MethodGet, endpoint, "krun_cli_admin", "", 200, nil)
			mustWorkspaceRequest(t, s, http.MethodGet, endpoint, "krun_cli_viewer", "", 403, nil)
		})
	}
	mustWorkspaceRequest(t, s, http.MethodGet, path, "krun_cli_admin", "", 200, nil)
}

func TestCreatorPersonalAccessIgnoresPlatformPrivileges(t *testing.T) {
	s, _ := serverWithFixture(t, func(st *State) {
		delete(st.Members, memberKey("org-b", "admin"))
	})
	const token = "krun_cli_admin"
	for _, org := range []string{"org-a", "org-b"} {
		var w domain.Workspace
		base := "/api/v1/orgs/" + org + "/workspaces"
		mustWorkspaceRequest(t, s, "POST", base, token, `{"name":"Created"}`, 201, &w)
		page := getAuditPage(t, s, "/api/v1/orgs/"+org+"/audit?action=workspace.create", token)
		if len(page.Items) != 1 || page.Items[0].Actor != "admin" || page.Items[0].Resource != w.ID || !page.Items[0].Allowed {
			t.Fatalf("missing workspace creator audit for %s: %+v", w.ID, page.Items)
		}
		var list struct{ Items []domain.Workspace }
		mustWorkspaceRequest(t, s, "GET", "/api/v1/me/workspaces?view=mine&organization_id="+org, token, "", 200, &list)
		if org == "org-a" && (len(list.Items) != 1 || list.Items[0].ID != w.ID) || org == "org-b" && len(list.Items) != 0 {
			t.Fatalf("%s: personal workspace list: %v", org, list)
		}
	}
}

func TestScopedWorkspaceAssignmentsIncludeSubjectNamesAndOrdering(t *testing.T) {
	s, _ := serverWithFixture(t, func(st *State) {
		workerFixture(st)
		st.WorkspaceMembers[memberKey(workerTestWS, "viewer")] = domain.WorkspaceMember{Workspace: workerTestWS, User: "viewer", Role: "workspace_admin"}
		user := st.Users["admin"]
		user.Name = "Operator"
		st.Users[user.ID] = user
		st.Groups["team"] = domain.Group{ID: "team", Name: "Engineering", ScopeKind: "organization", ScopeID: "org-a", Revision: 1}
		for _, a := range []domain.Assignment{
			{ID: "z", SubjectKind: "user", SubjectID: "admin", Role: "workers_read"},
			{ID: "a", SubjectKind: "user", SubjectID: "admin", Role: "r2_read"},
			{ID: "g", SubjectKind: "group", SubjectID: "team", Role: "r2_read"},
		} {
			a.ScopeKind = "workspace"
			a.ScopeID = workerTestWS
			a.Revision = 1
			st.Assignments[a.ID] = a
		}
	})
	var grants struct {
		Items []struct {
			ID   string `json:"assignment_id"`
			Name string `json:"subject_name"`
		}
	}
	mustWorkspaceRequest(t, s, "GET", "/api/v1/orgs/org-a/workspaces/"+workerTestWS+"/role-assignments", "krun_cli_viewer", "", 200, &grants)
	rows := grants.Items
	if len(rows) != 3 || rows[0].ID != "g" || rows[0].Name != "Engineering" || rows[1].ID != "a" || rows[1].Name != "Operator" || rows[2].ID != "z" {
		t.Fatalf("unexpected workspace policies: %+v", rows)
	}
}
