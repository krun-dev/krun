package cli

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestManagementRoutes(t *testing.T) {
	inputFile := filepath.Join(t.TempDir(), "group.yaml")
	if err := os.WriteFile(inputFile, []byte("name: Renamed\nexpected_revision: 2\n"), 0600); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name   string
		args   []string
		method string
		path   string
		body   string
	}{
		{
			name: "organization user lookup", args: []string{"users", "search", "--org", "org-a", "--query", "Li Ming"}, method: http.MethodGet, path: "/api/v1/orgs/org-a/users/search?q=Li+Ming",
		}, {
			name: "workspace invitation lookup", args: []string{"users", "search", "--org", "org-a", "--workspace", "ws-a", "--query", "li+test@example.com", "--invite"}, method: http.MethodGet, path: "/api/v1/orgs/org-a/workspaces/ws-a/users/search?q=li%2Btest%40example.com&invite=true",
		}, {
			name: "system lookup", args: []string{"users", "search", "--system", "--query", "liming"}, method: http.MethodGet, path: "/api/v1/system/users/search?q=liming",
		}, {
			name:   "organization and workspace role catalog",
			args:   []string{"roles", "catalog"},
			method: http.MethodGet, path: "/api/v1/roles",
		}, {
			name:   "single zone routes grant",
			args:   []string{"workspace", "grant", "--org", "org-a", "--workspace", "ws-a", "--subject", "usr-a", "--role", "zone_routes_read", "--zone-id", "z1"},
			method: http.MethodPost, path: "/api/v1/orgs/org-a/workspaces/ws-a/role-assignments",
			body: `{"subject_kind":"user","subject_id":"usr-a","role_id":"zone_routes_read","conditions":{"zone_id":"z1"}}`,
		}, {
			name:   "personal organization permissions",
			args:   []string{"org", "permissions", "--org", "org-a", "--mine"},
			method: http.MethodGet, path: "/api/v1/orgs/org-a/permissions?view=mine",
		}, {
			name:   "personal workspace permissions",
			args:   []string{"workspace", "permissions", "--org", "org-a", "--workspace", "ws-a", "--mine"},
			method: http.MethodGet, path: "/api/v1/orgs/org-a/workspaces/ws-a/permissions?view=mine",
		}, {
			name:   "workspace permissions",
			args:   []string{"workspace", "permissions", "--org", "org-a", "--workspace", "ws-a"},
			method: http.MethodGet, path: "/api/v1/orgs/org-a/workspaces/ws-a/permissions",
		}, {
			name:   "workspace role list",
			args:   []string{"workspace", "roles", "--org", "org-a", "--workspace", "ws-a"},
			method: http.MethodGet, path: "/api/v1/orgs/org-a/workspaces/ws-a/role-assignments",
		}, {
			name:   "workspace role revoke",
			args:   []string{"workspace", "revoke", "--org", "org-a", "--workspace", "ws-a", "--id", "role-a"},
			method: http.MethodDelete, path: "/api/v1/orgs/org-a/workspaces/ws-a/role-assignments/role-a",
		}, {
			name:   "workspace product role",
			args:   []string{"workspace", "grant", "--org", "org-a", "--workspace", "ws-a", "--subject", "usr-a", "--role", "hyperdrive_read"},
			method: http.MethodPost, path: "/api/v1/orgs/org-a/workspaces/ws-a/role-assignments",
			body: `{"subject_kind":"user","subject_id":"usr-a","role_id":"hyperdrive_read"}`,
		}, {
			name:   "personal organization list",
			args:   []string{"org", "list", "--mine"},
			method: http.MethodGet,
			path:   "/api/v1/orgs?view=mine",
		},
		{
			name:   "personal workspace list",
			args:   []string{"workspace", "list", "--mine"},
			method: http.MethodGet,
			path:   "/api/v1/me/workspaces?view=mine",
		},
		{
			name:   "directory workspace names",
			args:   []string{"workspace", "list", "--mine", "--directory-org", "org-a"},
			method: http.MethodGet,
			path:   "/api/v1/me/workspaces?view=mine&directory_org=org-a",
		},
		{
			name:   "organization create",
			args:   []string{"org", "create", "--name", "Team", "--short-name", "team"},
			method: http.MethodPost,
			path:   "/api/v1/orgs",
			body:   `{"name":"Team","short_name":"team"}`,
		},
		{
			name:   "organization block user",
			args:   []string{"org", "block", "--org", "team", "--user", "user-a"},
			method: http.MethodPut,
			path:   "/api/v1/orgs/team/access-blocks/user-a",
		},
		{
			name:   "organization unblock user",
			args:   []string{"org", "unblock", "--org", "team", "--user", "user-a"},
			method: http.MethodDelete,
			path:   "/api/v1/orgs/team/access-blocks/user-a",
		},
		{
			name:   "invite Workspace collaborator",
			args:   []string{"workspace", "invite", "--org", "team", "--workspace", "ws-orders", "--user", "user-a", "--role", "viewer"},
			method: http.MethodPost,
			path:   "/api/v1/orgs/team/workspaces/ws-orders/invitations",
			body:   `{"user_id":"user-a","role":"viewer"}`,
		},
		{
			name:   "list models within Workspace",
			args:   []string{"models", "list", "--org", "team", "--workspace", "ws-orders"},
			method: http.MethodGet,
			path:   "/api/v1/orgs/team/workspaces/ws-orders/models",
		},
		{
			name:   "issue personal key without a Workspace",
			args:   []string{"personal-keys", "create", "--name", "CLI", "--expires", "1h"},
			method: http.MethodPost,
			path:   "/api/v1/me/api-keys",
			body:   `{"name":"CLI","expires_in":3600}`,
		},
		{
			name:   "remove member with escaped ID",
			args:   []string{"members", "remove", "--org", "team", "--user", "user/a"},
			method: http.MethodDelete,
			path:   "/api/v1/orgs/team/members/user%2Fa",
		},
		{
			name:   "group update from file",
			args:   []string{"groups", "update", "--org", "team", "--id", "group-a", "--file", inputFile},
			method: http.MethodPatch,
			path:   "/api/v1/orgs/team/groups/group-a",
			body:   `{"name":"Renamed","expected_revision":2}`,
		},
		{
			name:   "add group member",
			args:   []string{"groups", "add-member", "--org", "team", "--group", "group-a", "--user", "user-a"},
			method: http.MethodPut,
			path:   "/api/v1/orgs/team/groups/group-a/members/user-a",
		},
		{
			name:   "system role update",
			args:   []string{"roles", "update", "--system", "--id", "assignment-a", "--subject", "user-a", "--role", "system_admin", "--revision", "3"},
			method: http.MethodPut,
			path:   "/api/v1/system/role-assignments/assignment-a",
			body:   `{"subject_kind":"user","subject_id":"user-a","role_id":"system_admin","scope_kind":"system","scope_id":"system","conditions":{"environments":[]},"expected_revision":3}`,
		},
		{
			name:   "key show without organization",
			args:   []string{"keys", "show", "--id", "key-a"},
			method: http.MethodGet,
			path:   "/api/v1/api-keys/key-a",
		},
		{
			name:   "model locator supplies organization",
			args:   []string{"models", "get", "--id", "team/models/image"},
			method: http.MethodGet,
			path:   "/api/v1/orgs/team/models/image",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != tc.method || r.URL.RequestURI() != tc.path {
					t.Errorf("request %s %s, want %s %s", r.Method, r.URL.RequestURI(), tc.method, tc.path)
				}
				raw, err := io.ReadAll(r.Body)
				if err != nil {
					t.Error(err)
				}
				if tc.body == "" {
					if len(raw) != 0 {
						t.Errorf("unexpected body %s", raw)
					}
				} else {
					var want, got any
					if json.Unmarshal([]byte(tc.body), &want) != nil ||
						json.Unmarshal(raw, &got) != nil || !reflect.DeepEqual(want, got) {
						t.Errorf("body %s, want %s", raw, tc.body)
					}
				}
				w.WriteHeader(http.StatusNoContent)
			}))
			defer server.Close()

			client := Client{Profile: Profile{Endpoint: server.URL}, Out: io.Discard, Err: io.Discard}
			var err error
			if tc.args[0] == "org" {
				err = client.organization(t.Context(), tc.args[1:])
			} else {
				err = client.manage(t.Context(), tc.args[0], tc.args[1:])
			}
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}
