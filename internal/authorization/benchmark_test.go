package authorization

import (
	"fmt"
	"testing"

	"github.com/krun-dev/krun/internal/domain"
)

func benchmarkState(numOrgs int, systemAdmin bool) (*domain.State, Principal, Target) {
	st := domain.NewState()
	user := domain.User{ID: "u-bench", Source: "local", Subject: "bench", Name: "Bench", Status: "active"}
	st.Users[user.ID] = user
	if systemAdmin {
		st.Assignments["a-sys"] = domain.Assignment{
			ID: "a-sys", SubjectKind: "user", SubjectID: user.ID,
			Role: "system_admin", ScopeKind: "system", ScopeID: "system",
		}
	}
	for i := 0; i < numOrgs; i++ {
		orgID := fmt.Sprintf("org-%02d", i)
		st.Organizations[orgID] = domain.Organization{ID: orgID, ShortName: orgID, Name: orgID}
		st.Members[domain.MemberKey(orgID, user.ID)] = domain.Member{Organization: orgID, User: user.ID}
		if !systemAdmin {
			role := "member"
			if i == 0 {
				role = "org_admin"
			}
			st.Assignments[fmt.Sprintf("a-%02d", i)] = domain.Assignment{
				ID: fmt.Sprintf("a-%02d", i), SubjectKind: "user", SubjectID: user.ID,
				Role: role, ScopeKind: "organization", ScopeID: orgID,
			}
		}
		wsID := fmt.Sprintf("ws-%02d", i)
		st.Workspaces[wsID] = domain.Workspace{ID: wsID, Organization: orgID, Name: wsID}
		st.WorkspaceMembers[domain.MemberKey(wsID, user.ID)] = domain.WorkspaceMember{Workspace: wsID, User: user.ID, Role: "workspace_admin"}
	}
	p := Principal{User: user, Kind: "session"}
	target := Target{Kind: "organization", ID: "org-00", Organization: "org-00", Environment: "global"}
	return st, p, target
}

func BenchmarkOrganizationPermissions_SystemAdmin(b *testing.B) {
	st, p, target := benchmarkState(1, true)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rp := ForReadSnapshot(st, p)
		if _, err := OrganizationPermissions(st, rp, target); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkOrganizationPermissions_OrgAdmin(b *testing.B) {
	st, p, target := benchmarkState(1, false)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rp := ForReadSnapshot(st, p)
		if _, err := OrganizationPermissions(st, rp, target); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkOrganizationPermissions_MultiOrg5(b *testing.B) {
	st, p, target := benchmarkState(5, false)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rp := ForReadSnapshot(st, p)
		if _, err := OrganizationPermissions(st, rp, target); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkOrganizationPermissions_APIKey(b *testing.B) {
	st, p, target := benchmarkState(1, false)
	key := domain.APIKey{
		ID: "key-1", Owner: p.User.ID, Organization: "org-00", ScopeKind: "organization",
		Policy: domain.Policy{
			Version: 1,
			Statements: []domain.Statement{{
				Effect:   "allow",
				Actions:  []string{"*"},
				Resource: domain.Selector{Kind: "*", Organization: "org-00", All: true},
			}},
		},
	}
	p.Kind = "api_key"
	p.Key = &key
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rp := ForReadSnapshot(st, p)
		if _, err := OrganizationPermissions(st, rp, target); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkAuthorize_SingleUncached(b *testing.B) {
	st, p, target := benchmarkState(1, true)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := Authorize(st, p, "organization.read", target); err != nil {
			b.Fatal(err)
		}
	}
}
