package authorization

import (
	"slices"
	"strings"
)

// Product roles are scoped to one account (Workspace). The membership
// administrator is reserved for organization-level delegation.
var workspacePolicyRoles = []string{
	"workspace_admin",
	"developer", "workers_read", "workers_deploy", "workers_admin",
	"workers_platform_read", "workers_platform_admin",
	"hyperdrive_read", "hyperdrive_admin", "r2_read", "r2_admin",
	"domains_read", "domains_admin", "zone_routes_read", "zone_routes_edit", "access_read", "access_admin", "models_read", "models_admin",
}

func ZoneRole(role string) bool            { return role == "zone_routes_read" || role == "zone_routes_edit" }
func WorkspacePolicyRole(role string) bool { return slices.Contains(workspacePolicyRoles, role) }
func WorkspacePolicies() map[string][]string {
	out := make(map[string][]string, len(workspacePolicyRoles))
	for _, role := range workspacePolicyRoles {
		out[role] = workspaceRoleActions(role)
	}
	return out
}

func workspaceRoleActions(role string) []string {
	worker := []string{"workspace.read", "worker.list", "worker.read", "worker.version.read", "log.read"}
	develop := []string{"worker.create", "worker.update", "worker.version.create", "build.start", "source.read"}
	deploy := []string{"worker.publish", "worker.rollback", "worker.invoke"}
	storage := []string{"storage.bucket.create", "storage.bucket.update", "storage.object.write", "storage.object.delete"}
	switch role {
	case "viewer":
		return append(worker, "worker.access.read", "model.list", "model.read")
	case "developer":
		return slices.Concat(worker, develop)
	case "workers_read":
		return append(worker, "source.read")
	case "workers_deploy":
		return slices.Concat(worker, deploy)
	case "workers_admin":
		return append(slices.Concat(worker, develop, deploy), "worker.delete")
	case "r2_read":
		return []string{"workspace.read", "storage.object.read"}
	case "r2_admin":
		return slices.Concat(workspaceRoleActions("r2_read"), storage)
	case "hyperdrive_read":
		return []string{"workspace.read", "hyperdrive.read"}
	case "hyperdrive_admin":
		return []string{"workspace.read", "hyperdrive.read", "hyperdrive.manage"}
	case "domains_read", "zone_routes_read":
		return []string{"workspace.read", "worker.hostname.read"}
	case "domains_admin", "zone_routes_edit":
		return []string{"workspace.read", "worker.hostname.read", "worker.hostname.manage"}
	case "access_read":
		return append(worker, "worker.access.read")
	case "access_admin":
		return append(worker, "worker.access.read", "worker.access.manage")
	case "models_read":
		return []string{"workspace.read", "model.list", "model.read"}
	case "models_admin":
		return append(workspaceRoleActions("models_read"), "model.create", "model.update", "model.delete")
	case "workers_platform_read":
		return append(workspaceRoleActions("workers_read"), "worker.hostname.read", "storage.object.read", "hyperdrive.read")
	case "workers_platform_admin":
		return append(slices.Concat(workspaceRoleActions("workers_admin"), storage), "worker.hostname.read", "worker.hostname.manage", "storage.object.read", "hyperdrive.read", "hyperdrive.manage")
	case "workspace_admin":
		return append(workspaceRoleActions("workers_platform_admin"), "workspace.member.manage", "workspace.token.manage", "workspace.update", "worker.access.read", "worker.access.manage", "model.list", "model.read", "model.create", "model.update", "model.delete")
	default:
		return nil
	}
}

func personalKeyActionAllowed(action string) bool {
	if strings.HasPrefix(action, "apiKey.") || strings.HasPrefix(action, "system.") ||
		strings.HasPrefix(action, "member.") || strings.HasPrefix(action, "iam.") {
		return false
	}
	switch action {
	case "organization.create", "organization.update", "organization.delete", "workspace.create", "workspace.member.manage", "workspace.token.manage", "workspace.update":
		return false
	default:
		return true
	}
}
