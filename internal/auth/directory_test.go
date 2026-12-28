package auth

import (
	"strings"
	"testing"
	"time"

	"github.com/krun-dev/krun/internal/config"
	"github.com/krun-dev/krun/internal/domain"
)

func TestDirectoryOrganizationNameBytes(t *testing.T) {
	st := domain.NewState()
	user := domain.User{ID: "user", Source: "oidc"}
	cfg := config.DirectorySyncConfig{
		Namespace:    "example",
		Organization: config.DirectoryEntityConfig{IDClaim: "org_id", AutoCreate: true},
	}
	syncName := func(name string) error {
		claims := domain.DirectoryClaims{OrganizationID: "team", OrganizationName: name}
		return syncDirectory(st, user, cfg, claims, time.Now())
	}

	name := strings.Repeat("组", 170) + "01" // 512 UTF-8 bytes
	if err := syncName(name + "x"); err == nil || len(st.Organizations) != 0 {
		t.Fatal("created an organization with an oversized name")
	}
	if err := syncName(name); err != nil {
		t.Fatal(err)
	}
	key := domain.DirectoryKey(cfg.Namespace, "organization", "team")
	id := st.DirectoryMappings[key].TargetID
	if st.Organizations[id].Name != name {
		t.Fatal("directory path was truncated on creation")
	}
	renamed := strings.Repeat("部", 170) + "02"
	if err := syncName(renamed); err != nil {
		t.Fatal(err)
	}
	if err := syncName(renamed + "x"); err != nil {
		t.Fatal(err)
	}
	if org := st.Organizations[id]; org.Name != renamed || org.Revision != 2 {
		t.Fatal("expected only the valid rename to update the mapped organization")
	}
}

func TestDirectoryWorkspaceNameBytes(t *testing.T) {
	name := strings.Repeat("a", 128)
	if !validDirectoryName("workspace", name) || validDirectoryName("workspace", name+"b") {
		t.Fatal("directory Workspace names must still be limited to 128 bytes")
	}
}

func TestDirectoryOrganizationFullNameFallback(t *testing.T) {
	st := domain.NewState()
	cfg := config.DirectorySyncConfig{
		Namespace: "example",
		Organization: config.DirectoryEntityConfig{
			IDClaim: "id", NameClaim: "name", FullNameClaim: "path", AutoCreate: true,
		},
	}
	claims := domain.DirectoryClaims{OrganizationID: "team", OrganizationName: "Team"}
	user := domain.User{ID: "user", Source: "oidc"}
	key := domain.DirectoryKey(cfg.Namespace, "organization", "team")
	for _, fullName := range []string{"Group / Team", "Team", "", strings.Repeat("组", 171)} {
		claims.OrganizationFullName = fullName
		if err := syncDirectory(st, user, cfg, claims, time.Now()); err != nil {
			t.Fatal(err)
		}
		org := st.Organizations[st.DirectoryMappings[key].TargetID]
		if fullName == "Group / Team" {
			if org.FullName != fullName {
				t.Fatal("missing organization path")
			}
		} else if org.FullName != "" || org.Name != "Team" || org.Revision != 2 {
			t.Fatalf("expected fallback to display name without redundant updates: %+v", org)
		}
	}
}

func TestExistingDepartmentNeverPromotesNextLogin(t *testing.T) {
	st := domain.NewState()
	cfg := config.DirectorySyncConfig{Namespace: "company", Organization: config.DirectoryEntityConfig{IDClaim: "org_id", AutoCreate: true, AutoMembership: true}}
	claims := domain.DirectoryClaims{OrganizationID: "one", OrganizationName: "Team"}
	for _, name := range []string{"first", "next"} {
		user := domain.User{ID: name, Source: "sso"}
		if err := syncDirectory(st, user, cfg, claims, time.Now()); err != nil {
			t.Fatal(err)
		}
		cfg.FirstMemberAdmin = true
	}
	if len(st.Assignments) > 0 || len(st.Workspaces) > 0 {
		t.Fatal("existing department received an admin or workspace")
	}
	for _, grant := range st.DirectoryGrants {
		if grant.Role != "department_member" {
			t.Fatalf("ambiguous department role: %s", grant.Role)
		}
	}
}
