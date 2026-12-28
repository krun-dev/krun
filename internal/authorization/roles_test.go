package authorization

import (
	"slices"
	"strings"
	"testing"

	"github.com/krun-dev/krun/internal/domain"
)

func TestOrganizationCatalogAndHistoricalGrants(t *testing.T) {
	roles, _, _ := Catalog()
	if !slices.Equal(roles, []string{"system_admin", "organization_super_admin", "organization_admin", "organization_read", "organization_audit", "all_workspaces_admin", "resource_editor", "viewer"}) {
		t.Fatalf("unexpected role catalog: %v", roles)
	}
	for _, role := range []string{"developer", "publisher", "system_admin", "unknown", ""} {
		if OrganizationRoleValid(role) {
			t.Errorf("invalid organization role accepted: %q", role)
		}
	}

	checks := []struct {
		action string
		kind   string
		id     string
		roles  string
	}{
		{"organization.read", "organization", "org-a", "org_admin member viewer"},
		{"organization.update", "organization", "org-a", "org_admin"},
		{"organization.delete", "organization", "org-a", "org_admin"},
		{"member.read", "organization", "org-a", "org_admin"},
		{"member.manage", "organization", "org-a", "org_admin"},
		{"iam.read", "organization", "org-a", "org_admin"},
		{"iam.grant", "organization", "org-a", "org_admin"},
		{"iam.revoke", "organization", "org-a", "org_admin"},
		{"audit.read", "organization", "org-a", "org_admin"},
		{"storage.bucket.create", "organization", "org-a", "org_admin member"},
		{"storage.bucket.update", "organization", "org-a", "org_admin member"},
		{"storage.object.read", "organization", "org-a", "org_admin member viewer"},
		{"storage.object.write", "organization", "org-a", "org_admin member"},
		{"storage.object.delete", "organization", "org-a", "org_admin member"},
		{"worker.list", "organization", "org-a", "org_admin member viewer"},
		{"worker.create", "organization", "org-a", ""},
		{"hyperdrive.manage", "organization", "org-a", "org_admin"},
		{"worker.read", "worker", "svc-a", ""},
		{"worker.update", "worker", "svc-a", ""},
		{"worker.delete", "worker", "svc-a", ""},
		{"worker.version.read", "worker", "svc-a", ""},
		{"worker.version.create", "worker", "svc-a", ""},
		{"worker.publish", "worker", "svc-a", ""},
		{"worker.rollback", "worker", "svc-a", ""},
		{"worker.invoke", "worker", "svc-a", ""},
		{"build.start", "worker", "svc-a", ""},
		{"log.read", "worker", "svc-a", ""},
		{"source.read", "worker", "svc-a", ""},
		{"binding.attach", "worker", "svc-a", ""},
		{"binding.detach", "worker", "svc-a", ""},
		{"model.list", "organization", "org-a", "org_admin member viewer"},
		{"model.create", "organization", "org-a", "org_admin member"},
		{"model.read", "model", "model-a", "org_admin member viewer"},
		{"model.update", "model", "model-a", "org_admin member"},
		{"model.delete", "model", "model-a", "org_admin member"},
		{"model.version.read", "model", "model-a", "org_admin member viewer"},
		{"model.version.create", "model", "model-a", "org_admin member"},
		{"model.publish", "model", "model-a", "org_admin member"},
		{"model.rollback", "model", "model-a", "org_admin member"},
		{"model.use", "model", "model-a", "org_admin member"},
		{"model.invoke", "model", "model-a", "org_admin member"},
		{"apiKey.create", "organization", "org-a", "org_admin member viewer"},
		{"apiKey.read", "api_key", "other-key", "org_admin"},
		{"apiKey.update", "api_key", "other-key", "org_admin"},
		{"apiKey.revoke", "api_key", "other-key", "org_admin"},
		{"organization.create", "system", "system", ""},
		{"system.configure", "system", "system", ""},
		{"system.user.read", "system", "system", ""},
		{"system.user.update", "system", "system", ""},
		{"system.role.read", "system", "system", ""},
		{"system.role.grant", "system", "system", ""},
		{"system.role.revoke", "system", "system", ""},
		{"audit.read", "system", "system", ""},
	}
	for _, role := range []string{"org_admin", "member", "viewer"} {
		t.Run(role, func(t *testing.T) {
			st, _, user := fixture()
			st.Assignments["viewer"] = Assignment{
				ID:          "viewer",
				SubjectKind: "user",
				SubjectID:   user.ID,
				Role:        role,
				ScopeKind:   "organization",
				ScopeID:     "org-a",
			}
			st.Resources["svc-a"] = Resource{ID: "svc-a", Kind: "worker", Organization: "org-a"}
			st.Keys["other-key"] = APIKey{ID: "other-key", Owner: "someone-else", Organization: "org-a"}
			principal := ForReadSnapshot(st, Principal{User: user})
			for _, check := range checks {
				t.Run(check.action+"/"+check.kind, func(t *testing.T) {
					target, err := Resolve(st, check.kind, check.id, "production")
					if err != nil {
						t.Fatal(err)
					}
					decision, err := Authorize(st, principal, check.action, target)
					want := slices.Contains(strings.Fields(check.roles), role)
					if err != nil || decision.Allowed != want {
						t.Fatalf("allowed=%v, want %v: %v", decision.Allowed, want, err)
					}
				})
			}
		})
	}
}

func TestMemberScopeAndKeyRestrictions(t *testing.T) {
	st, _, user := fixture()
	st.Assignments["viewer"] = Assignment{
		ID:          "viewer",
		SubjectKind: "user",
		SubjectID:   user.ID,
		Role:        "member",
		ScopeKind:   "model",
		ScopeID:     "model-a",
		Conditions:  domain.Conditions{Environments: []string{"production"}},
	}
	key := APIKey{ID: "restricted", ScopeKind: "organization", Organization: "org-a", Policy: Policy{
		Version: 1,
		Statements: []Statement{{
			Effect:   "allow",
			Actions:  []string{"model.read"},
			Resource: Selector{Kind: "model", Organization: "org-a", IDs: []string{"model-a"}},
		}},
	}}
	checks := []struct {
		name     string
		resource string
		env      string
		action   string
		key      *APIKey
		allowed  bool
	}{
		{"publish granted service", "model-a", "production", "model.publish", nil, true},
		{"no other environment", "model-a", "development", "model.publish", nil, false},
		{"no other organization", "model-b", "production", "model.publish", nil, false},
		{"read-only key can read", "model-a", "production", "model.read", &key, true},
		{"read-only key cannot publish", "model-a", "production", "model.publish", &key, false},
	}
	for _, check := range checks {
		t.Run(check.name, func(t *testing.T) {
			target, err := Resolve(st, "model", check.resource, check.env)
			if err != nil {
				t.Fatal(err)
			}
			decision, err := Authorize(st, Principal{User: user, Key: check.key}, check.action, target)
			if err != nil || decision.Allowed != check.allowed {
				t.Fatalf("decision=%+v, want %v: %v", decision, check.allowed, err)
			}
		})
	}
	delete(st.Members, domain.MemberKey("org-a", user.ID))
	target, _ := Resolve(st, "model", "model-a", "production")
	decision, err := Authorize(st, Principal{User: user}, "model.publish", target)
	if err != nil || decision.Allowed {
		t.Fatalf("removed member retained access: %+v %v", decision, err)
	}
}

func TestWorkspaceProductBoundaries(t *testing.T) {
	st, _, u := fixture()
	for _, id := range []string{"a", "b"} {
		st.Workspaces[id] = domain.Workspace{ID: id, Organization: "org-a"}
		st.Resources["svc-"+id] = Resource{ID: "svc-" + id, Kind: "worker", Organization: "org-a", Workspace: id}
	}
	checks := []struct {
		role, kind, action string
		allowed            bool
	}{
		{"developer", "worker", "build.start", true}, {"developer", "worker", "worker.publish", false}, {"developer", "worker", "worker.delete", false},
		{"developer", "workspace", "hyperdrive.manage", false}, {"developer", "workspace", "storage.object.read", false},
		{"workers_deploy", "worker", "worker.publish", true}, {"workers_deploy", "worker", "worker.update", false},
		{"workers_admin", "workspace", "storage.object.read", false}, {"workers_platform_admin", "workspace", "storage.object.write", true},
		{"workers_platform_admin", "workspace", "workspace.member.manage", false}, {"workers_platform_admin", "workspace", "workspace.token.manage", false},
		{"r2_admin", "workspace", "storage.object.write", true}, {"r2_admin", "workspace", "worker.create", false},
		{"hyperdrive_admin", "workspace", "hyperdrive.manage", true}, {"hyperdrive_admin", "workspace", "worker.list", false},
		{"access_admin", "worker", "worker.access.manage", true}, {"domains_admin", "workspace", "worker.hostname.manage", true},
	}
	for _, tc := range checks {
		st.Assignments["test"] = Assignment{ID: "test", SubjectKind: "user", SubjectID: u.ID, ScopeKind: "workspace", ScopeID: "a", Role: tc.role}
		for _, id := range []string{"a", "b"} {
			ref := id
			if tc.kind == "worker" {
				ref = "svc-" + id
			}
			target, err := Resolve(st, tc.kind, ref, "production")
			if err != nil {
				t.Fatal(err)
			}
			d, err := Authorize(st, Principal{User: u}, tc.action, target)
			if err != nil || d.Allowed != (id == "a" && tc.allowed) {
				t.Errorf("%s %s %s: %+v %v", tc.role, id, tc.action, d, err)
			}
		}
	}
}

func TestOrganizationAccountScopeSeparation(t *testing.T) {
	for _, tc := range []struct {
		role                   string
		iam, resource, account bool
	}{
		{"", false, false, false},
		{OrganizationSuperAdmin, true, false, false},
		{"all_workspaces_admin", false, false, true},
		{"org_admin", true, true, true},
		{"resource_editor", false, true, false},
		{"member", false, true, false},
	} {
		t.Run("role="+tc.role, func(t *testing.T) {
			st, _, user := fixture()
			a := st.Assignments["viewer"]
			delete(st.Assignments, "viewer")
			if tc.role != "" {
				a.Role = tc.role
				st.Assignments[a.ID] = a
			}
			for _, id := range []string{"a", "b"} {
				st.Workspaces["ws-"+id] = domain.Workspace{ID: "ws-" + id, Organization: "org-" + id}
			}
			p := ForReadSnapshot(st, Principal{User: user})
			for _, c := range []struct {
				action, kind, id string
				want             bool
			}{
				{"workspace.create", "organization", "org-a", true},
				{"iam.grant", "organization", "org-a", tc.iam},
				{"storage.object.write", "organization", "org-a", tc.resource},
				{"workspace.member.manage", "workspace", "ws-a", tc.account},
				{"workspace.member.manage", "workspace", "ws-b", false},
			} {
				target, err := Resolve(st, c.kind, c.id, "production")
				if err != nil {
					t.Fatal(err)
				}
				d, err := Authorize(st, p, c.action, target)
				if err != nil || d.Allowed != c.want {
					t.Errorf("%s on %s = %v, want %v: %v", c.action, c.id, d.Allowed, c.want, err)
				}
			}
		})
	}
}
