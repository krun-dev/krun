package config

import "testing"

func TestOrganizationFullNameClaim(t *testing.T) {
	c := &DirectorySyncConfig{
		Namespace:    "example",
		Organization: DirectoryEntityConfig{IDClaim: "id", NameClaim: "name"},
	}
	for _, claim := range []string{"", "name", "path"} {
		c.Organization.FullNameClaim = claim
		if err := ValidateDirectorySync("oidc", c); err != nil {
			t.Fatalf("full_name_claim %q: %v", claim, err)
		}
	}
	c.Organization.FullNameClaim = "invalid path"
	if ValidateDirectorySync("oidc", c) == nil {
		t.Fatal("invalid full_name_claim accepted")
	}
	c.Organization.FullNameClaim = ""
	c.Workspace.FullNameClaim = "path"
	if ValidateDirectorySync("oidc", c) == nil {
		t.Fatal("unexpected Workspace full_name_claim")
	}
}

func TestDepartmentProvisioningRequiresMembership(t *testing.T) {
	c := DirectorySyncConfig{Namespace: "company", FirstMemberAdmin: true, MemberCreateWorkspace: true, Organization: DirectoryEntityConfig{IDClaim: "org_id", AutoMembership: true, AutoCreate: true}}
	if err := ValidateDirectorySync("oidc", &c); err != nil {
		t.Fatal(err)
	}
	c.Organization.AutoCreate = false
	if ValidateDirectorySync("oidc", &c) == nil {
		t.Fatal("founder on preexisting department")
	}
	c.FirstMemberAdmin = false
	c.Organization.AutoMembership = false
	if ValidateDirectorySync("oidc", &c) == nil {
		t.Fatal("creator without membership")
	}
}
