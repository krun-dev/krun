package authorization

import "strings"

func workspaceRoleActions(role string) []string {
	view := []string{"workspace.read", "model.list", "model.read", "worker.list", "worker.read", "worker.version.read", "worker.access.read", "log.read"}
	switch role {
	case "viewer":
		return view
	case "workspace_admin":
		return append(view, "workspace.member.manage", "workspace.token.manage", "workspace.update", "worker.hostname.read", "worker.hostname.manage", "worker.access.manage", "model.create", "model.update", "model.delete", "worker.create", "worker.update", "worker.delete", "worker.publish", "worker.rollback", "worker.invoke", "storage.bucket.create", "storage.bucket.update", "storage.object.read", "storage.object.write", "storage.object.delete", "worker.version.create", "build.start", "source.read")
	case "developer":
		return append(view, "model.create", "model.update", "worker.create", "worker.update", "worker.version.create", "build.start", "source.read")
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
