package config

import (
	"errors"
	"regexp"
)

type DirectorySyncConfig struct {
	FirstMemberAdmin      bool                  `json:"first_member_admin,omitempty"`
	MemberCreateWorkspace bool                  `json:"member_create_workspace,omitempty"`
	Namespace             string                `json:"directory_namespace"`
	ClaimsSource          string                `json:"claims_source"`
	Required              bool                  `json:"required"`
	MembershipTTLSeconds  int                   `json:"membership_ttl_seconds"`
	Organization          DirectoryEntityConfig `json:"organization"`
	Workspace             DirectoryEntityConfig `json:"workspace"`
}

type DirectoryEntityConfig struct {
	IDClaim        string `json:"id_claim"`
	NameClaim      string `json:"name_claim"`
	FullNameClaim  string `json:"full_name_claim,omitempty"`
	FixedID        string `json:"fixed_id"`
	AutoCreate     bool   `json:"auto_create"`
	AutoMembership bool   `json:"auto_membership"`
	DefaultRole    string `json:"default_role"`
}

var claimName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]{0,127}$`)

func ValidateDirectorySync(provider string, c *DirectorySyncConfig) error {
	if c == nil {
		return nil
	}
	if provider != "oidc" || !Slug.MatchString(c.Namespace) || (c.ClaimsSource != "" && c.ClaimsSource != "id_token" && c.ClaimsSource != "userinfo") {
		return errors.New("organization_sync requires an OIDC provider, a directory namespace and id_token or userinfo claims")
	}
	if (c.FirstMemberAdmin || c.MemberCreateWorkspace) && (!c.Organization.AutoMembership || c.Organization.IDClaim == "") {
		return errors.New("department provisioning requires organization id_claim and auto_membership")
	}
	if c.FirstMemberAdmin && !c.Organization.AutoCreate {
		return errors.New("first_member_admin requires organization auto_create")
	}
	if c.MembershipTTLSeconds < 0 || c.MembershipTTLSeconds > 86400 {
		return errors.New("directory membership_ttl_seconds must be no greater than 86400")
	}
	for _, e := range []DirectoryEntityConfig{c.Organization, c.Workspace} {
		if e.IDClaim != "" && !claimName.MatchString(e.IDClaim) || e.NameClaim != "" && !claimName.MatchString(e.NameClaim) {
			return errors.New("invalid directory claim name")
		}
		if e.FixedID != "" && (e.IDClaim != "" || e.AutoCreate || e.AutoMembership) {
			return errors.New("fixed directory IDs cannot enable claim-driven creation or membership")
		}
		if e.IDClaim == "" && e.FixedID == "" && (e.AutoCreate || e.AutoMembership) {
			return errors.New("directory ID claim is required for automatic provisioning")
		}
	}
	if c.Workspace.FullNameClaim != "" {
		return errors.New("full_name_claim is only supported for organizations")
	}
	if claim := c.Organization.FullNameClaim; claim != "" {
		if !claimName.MatchString(claim) || c.Organization.NameClaim == "" || c.Organization.IDClaim == "" {
			return errors.New("organization full_name_claim must be a valid claim and requires id_claim and name_claim")
		}
	}
	if role := c.Organization.DefaultRole; role != "" && role != "member" && role != "department_member" {
		return errors.New("directory organization role must be member")
	}
	if c.Workspace.DefaultRole != "" && c.Workspace.DefaultRole != "viewer" {
		return errors.New("directory Workspace role must be viewer")
	}
	return nil
}

func ValidateOIDCUserIDClaim(provider, claim string) error {
	if claim != "" && (provider != "oidc" || !claimName.MatchString(claim)) {
		return errors.New("user_id_claim must name a field in the OIDC ID token")
	}
	return nil
}
