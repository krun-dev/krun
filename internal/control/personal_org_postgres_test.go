package control

import (
	"net/http/httptest"
	"strings"
	"testing"

	identityprovider "github.com/krun-dev/krun/internal/adapters/identity"
	authapp "github.com/krun-dev/krun/internal/auth"
	appconfig "github.com/krun-dev/krun/internal/config"
	"github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/storage"
)

func TestPersonalOrganizationOnLogin(t *testing.T) {
	s, _ := testServer(t)
	provider := appconfig.ProviderConfig{
		ID: "keycloak", Source: "keycloak", Type: "oidc", Registration: "jit",
	}

	baseOrgs := len(readIAMState(t, s).Organizations)

	// Default (off): no personal organization created.
	if err := s.authApplication().CommitLogin(t.Context(), authapp.LoginInput{
		Provider:     provider,
		Identity:     domain.ExternalIdentity{Subject: "sub-off", ExternalID: "ldap-off", Name: "Off User"},
		SessionToken: "sess-off",
	}); err != nil {
		t.Fatalf("login with toggle off: %v", err)
	}
	st := readIAMState(t, s)
	if len(st.Organizations) != baseOrgs {
		t.Fatalf("expected no personal organization when disabled (base=%d), got %d (%+v)", baseOrgs, len(st.Organizations), st.Organizations)
	}

	// Enabled via Server config through finishLoginCommit.
	s.Config.PersonalOrganization = true
	req := httptest.NewRequest("GET", "/api/auth/keycloak/callback", nil)
	if err := s.finishLoginCommit(t.Context(), req, &identityprovider.Provider{Config: provider}, "", 0, domain.ExternalIdentity{
		Subject:    "sub-zouruibj",
		ExternalID: "zouruibj",
		Name:       "Zou Rui",
		Email:      "zouruibj@example.com",
	}, "sess-on-1", ""); err != nil {
		t.Fatalf("first login with personal_organization enabled: %v", err)
	}

	st = readIAMState(t, s)
	if len(st.Organizations) != baseOrgs+1 {
		t.Fatalf("expected %d organizations, got %d", baseOrgs+1, len(st.Organizations))
	}
	var firstOrg domain.Organization
	for _, org := range st.Organizations {
		if org.Name == "zouruibj" {
			firstOrg = org
		}
	}
	if firstOrg.ID == "" || firstOrg.Name != "zouruibj" || firstOrg.ShortName != "zouruibj" {
		t.Fatalf("unexpected personal organization: %+v", firstOrg)
	}

	var firstUser domain.User
	for _, u := range st.Users {
		if u.Subject == "sub-zouruibj" {
			firstUser = u
		}
	}
	if _, ok := st.Members[domain.MemberKey(firstOrg.ID, firstUser.ID)]; !ok {
		t.Fatalf("user %s not added as member of personal org %s", firstUser.ID, firstOrg.ID)
	}
	hasAdmin := false
	for _, a := range st.Assignments {
		if a.SubjectKind == "user" && a.SubjectID == firstUser.ID && a.ScopeKind == "organization" && a.ScopeID == firstOrg.ID && a.Role == "organization_super_admin" {
			hasAdmin = true
		}
	}
	if !hasAdmin {
		t.Fatalf("user %s missing organization_super_admin assignment on personal org %s", firstUser.ID, firstOrg.ID)
	}

	// Second login for existing user does not create a duplicate org.
	if err := s.authApplication().CommitLogin(t.Context(), authapp.LoginInput{
		Provider:             provider,
		PersonalOrganization: true,
		Identity:             domain.ExternalIdentity{Subject: "sub-zouruibj", ExternalID: "zouruibj", Name: "Zou Rui"},
		SessionToken:         "sess-on-2",
	}); err != nil {
		t.Fatalf("repeat login: %v", err)
	}
	st = readIAMState(t, s)
	if len(st.Organizations) != baseOrgs+1 {
		t.Fatalf("repeat login created duplicate organization: got %d, want %d", len(st.Organizations), baseOrgs+1)
	}

	// New user whose external_id collides on short_name gets a suffixed short_name without failing login.
	otherProvider := appconfig.ProviderConfig{
		ID: "other", Source: "other", Type: "oidc", Registration: "jit",
	}
	if err := s.authApplication().CommitLogin(t.Context(), authapp.LoginInput{
		Provider:             otherProvider,
		PersonalOrganization: true,
		Identity:             domain.ExternalIdentity{Subject: "sub-other", ExternalID: "zouruibj", Name: "Other User"},
		SessionToken:         "sess-other",
	}); err != nil {
		t.Fatalf("login with colliding short_name: %v", err)
	}
	st = readIAMState(t, s)
	if len(st.Organizations) != baseOrgs+2 {
		t.Fatalf("expected %d organizations after colliding user login, got %d", baseOrgs+2, len(st.Organizations))
	}
	foundSuffixed := false
	for _, org := range st.Organizations {
		if org.ID != firstOrg.ID && org.Name == "zouruibj" && strings.HasPrefix(org.ShortName, "zouruibj-") {
			foundSuffixed = true
		}
	}
	if !foundSuffixed {
		t.Fatalf("expected suffixed short_name for colliding personal organization: %+v", st.Organizations)
	}

	// Existing user created when personal_organization was disabled still gets a personal org
	// once personal_organization is enabled if they belong to no organizations yet.
	if err := s.authApplication().CommitLogin(t.Context(), authapp.LoginInput{
		Provider:             provider,
		PersonalOrganization: true,
		Identity:             domain.ExternalIdentity{Subject: "sub-off", ExternalID: "ldap-off", Name: "Off User"},
		SessionToken:         "sess-off-backfill",
	}); err != nil {
		t.Fatalf("existing user login after enabling personal_organization: %v", err)
	}
	st = readIAMState(t, s)
	if len(st.Organizations) != baseOrgs+3 {
		t.Fatalf("expected %d organizations after existing user backfill, got %d", baseOrgs+3, len(st.Organizations))
	}
	foundBackfill := false
	for _, org := range st.Organizations {
		if org.Name == "ldap-off" && org.ShortName == "ldap-off" {
			foundBackfill = true
		}
	}
	if !foundBackfill {
		t.Fatalf("expected personal organization ldap-off for existing user without orgs: %+v", st.Organizations)
	}
}

func readIAMState(t *testing.T, s *Server) *domain.State {
	t.Helper()
	var out *domain.State
	if err := s.Store.View(t.Context(), storage.PartitionIAM, func(st *domain.State) error {
		cloned, err := domain.CloneState(st)
		if err != nil {
			return err
		}
		out = cloned
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return out
}
