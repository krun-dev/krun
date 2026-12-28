package authorization

import (
	"regexp"
	"slices"
)

var actions = map[string][]string{
	"hyperdrive.read": {"organization", "workspace"}, "hyperdrive.manage": {"organization", "workspace"},
	"workspace.create": {"organization"}, "workspace.read": {"workspace"}, "workspace.update": {"workspace"},
	"workspace.member.manage": {"workspace"}, "workspace.token.manage": {"workspace"},
	"storage.bucket.create": {"organization", "workspace"}, "storage.bucket.update": {"organization", "workspace"},
	"storage.object.read": {"organization", "workspace"}, "storage.object.write": {"organization", "workspace"}, "storage.object.delete": {"organization", "workspace"},
	"system.inventory.read": {"system"}, "system.config.read": {"system"}, "organization.create": {"system"}, "system.configure": {"system"}, "system.role.read": {"system"}, "system.role.grant": {"system"}, "system.role.revoke": {"system"}, "system.user.read": {"system"}, "system.user.update": {"system"}, "audit.read": {"system", "organization"},
	"organization.read": {"organization"}, "organization.update": {"organization"}, "organization.delete": {"organization"}, "member.read": {"organization"}, "member.manage": {"organization"}, "iam.read": {"organization"}, "iam.grant": {"organization"}, "iam.revoke": {"organization"},
	"apiKey.create": {"organization", "system"}, "apiKey.read": {"api_key"}, "apiKey.update": {"api_key"}, "apiKey.revoke": {"api_key"},
	"worker.access.read": {"worker"}, "worker.access.manage": {"worker"},
	"worker.hostname.read": {"organization", "workspace"}, "worker.hostname.manage": {"organization", "workspace"},
	"worker.list": {"organization", "workspace"}, "worker.create": {"organization", "workspace"}, "worker.read": {"worker"}, "worker.update": {"worker"}, "worker.delete": {"worker"}, "worker.publish": {"worker"}, "worker.rollback": {"worker"}, "worker.version.read": {"worker"}, "worker.version.create": {"worker"}, "worker.invoke": {"worker"},
	// Model CRUD covers resource catalog metadata. Lifecycle and invocation actions are reserved.
	"model.list": {"organization", "workspace"}, "model.create": {"organization", "workspace"}, "model.read": {"model"}, "model.update": {"model"}, "model.delete": {"model"}, "model.publish": {"model"}, "model.rollback": {"model"}, "model.version.read": {"model"}, "model.version.create": {"model"}, "model.use": {"model"}, "model.invoke": {"model"}, "build.start": {"worker", "model"}, "log.read": {"worker", "model"}, "source.read": {"worker", "model"}, "binding.attach": {"worker"}, "binding.detach": {"worker"},
}

// New organization grants never imply workspace access. Historical
// org_admin assignments keep their original combined scope until replaced.
const OrganizationSuperAdmin = "organization_super_admin"

func OrganizationAdministrator(role string) bool {
	return role == OrganizationSuperAdmin || role == "org_admin"
}

func AssignmentRole(role string) string {
	if role == "member" {
		return "resource_editor"
	}
	return role
}

var roleActions = map[string][]string{
	OrganizationSuperAdmin: {"organization.read", "organization.update", "organization.delete", "member.read", "member.manage", "iam.read", "iam.grant", "iam.revoke", "audit.read", "workspace.create"},
	"organization_admin":   {"organization.read", "organization.update", "member.read", "iam.read", "audit.read"},
	"organization_read":    {"organization.read", "member.read", "iam.read"},
	"organization_audit":   {"organization.read", "audit.read"},
	"viewer": {
		"organization.read",
		"worker.list", "worker.read", "worker.access.read", "worker.version.read",
		"model.list", "model.read", "model.version.read",
		"log.read", "source.read", "storage.object.read",
	},
	"resource_editor": {
		"organization.read",
		"worker.list", "worker.read", "worker.access.read", "worker.create", "worker.update", "worker.delete",
		"worker.version.create", "worker.version.read", "worker.publish", "worker.rollback", "worker.invoke",
		"model.list", "model.read", "model.create", "model.update", "model.delete",
		"model.version.create", "model.version.read", "model.publish", "model.rollback", "model.use", "model.invoke",
		"build.start", "log.read", "source.read", "binding.attach", "binding.detach",
		"storage.bucket.create", "storage.bucket.update",
		"storage.object.read", "storage.object.write", "storage.object.delete",
	},
}

// Environment values: the reserved scopes ("global", "development") plus the
// baseline and any preview slug a service may define.
var previewSlug = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$`)

var environments = []string{"global", "development", "production"}

func EnvironmentValid(v string) bool {
	return slices.Contains(environments, v) || previewSlug.MatchString(v)
}

// Catalog returns independent copies for API clients; callers cannot change the engine's registry.
func Catalog() (roles []string, registered map[string][]string, reservedEnvironments []string) {
	registered = make(map[string][]string, len(actions))
	for action, kinds := range actions {
		registered[action] = slices.Clone(kinds)
	}
	return []string{"system_admin", "organization_super_admin", "organization_admin", "organization_read", "organization_audit", "all_workspaces_admin", "resource_editor", "viewer"}, registered, slices.Clone(environments)
}

// OrganizationPolicies excludes historical aliases and workspace products.
func OrganizationPolicies() map[string][]string {
	policies := map[string][]string{"all_workspaces_admin": workspaceRoleActions("workspace_admin")}
	for role, list := range roleActions {
		policies[role] = slices.Clone(list)
	}
	return policies
}
func OrganizationRoleValid(role string) bool {
	return role == "all_workspaces_admin" || roleActions[role] != nil
}
func ReservedEnvironmentValid(env string) bool { return slices.Contains(environments, env) }
