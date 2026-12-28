package authorization

import (
	"fmt"
	"slices"
	"strings"

	"github.com/krun-dev/krun/internal/domain"
)

func authorizeWorkspaceKey(st *domain.State, p Principal, cache *requestCache, action string, t Target, d Decision) (Decision, error) {
	key := p.Key
	w, ok := st.Workspaces[t.Workspace]
	if !ok || !key.Active() || key.Owner != "" || key.Workspace != w.ID ||
		w.Organization != t.Organization || WorkspaceAdmission(st, t.Organization, t.Workspace).DisableMachineKeys || st.Organizations[w.Organization].ID == "" || !workspaceTokenAction(action) {
		return d, nil
	}
	ps, err := cachedCompileKey(cache, *key)
	if err != nil {
		return d, err
	}
	if d.KeyAllowed, err = evaluateCached(cache, ps, "ApiKey", key.ID, action, t); err != nil {
		return d, err
	}
	d.Allowed = d.KeyAllowed
	if d.Allowed {
		d.Reason = "ALLOWED"
	}
	return d, nil
}

func workspaceTokenAction(action string) bool {
	switch action {
	case "workspace.read", "hyperdrive.read", "hyperdrive.manage", "worker.list", "worker.read", "worker.create", "worker.update", "worker.delete",
		"worker.version.read", "worker.version.create", "worker.publish", "worker.rollback", "worker.access.read", "worker.access.manage",
		"worker.hostname.read", "worker.hostname.manage",
		"model.list", "model.read", "model.create", "model.update", "model.delete",
		"build.start", "log.read", "source.read", "storage.bucket.create", "storage.bucket.update", "storage.object.read", "storage.object.write", "storage.object.delete":
		return true
	}
	return false
}

// ValidateWorkspacePolicy checks the actual resource ownership and the
// caller's ability to delegate each action. Legacy organization selectors
// and implicit broad scopes are rejected at this boundary.
func ValidateWorkspacePolicy(st *domain.State, p Principal, workspace string, policy *domain.Policy) error {
	if policy.Version != 1 || len(policy.Statements) == 0 || len(policy.Statements) > 32 {
		return domain.Invalid("POLICY_INVALID", "Explicit version 1 Workspace policy required")
	}
	for i := range policy.Statements {
		statement := &policy.Statements[i]
		if statement.Conditions.ZoneID != "" {
			return domain.Invalid("POLICY_INVALID", "Zone conditions require a role assignment")
		}
		selector := &statement.Resource
		if workspace != "" {
			if selector.Workspace != "" && selector.Workspace != workspace {
				return domain.Invalid("POLICY_INVALID", "Selector belongs to a different Workspace")
			}
			selector.Workspace = workspace
		}
		w, err := Resolve(st, "workspace", selector.Workspace, "global")
		if err != nil || selector.AllWorkspace == (len(selector.IDs) > 0) || selector.Organization != "" ||
			selector.All || selector.AllSystem || statement.Effect != "allow" ||
			!slices.Contains([]string{"workspace", "worker", "model"}, selector.Kind) || len(statement.Actions) == 0 || len(statement.Actions) > 64 {
			return domain.Invalid("POLICY_INVALID", "Invalid Workspace selector or action list")
		}
		// Future resources may be delegated only by administrators with the
		// entire Workspace authority, not inferred from current resource grants.
		if selector.AllWorkspace && !workspaceDelegatesAll(st, p, w) {
			return domain.Forbidden()
		}
		if !SourceAllowed(st, p.User, w.Organization) {
			return domain.Forbidden()
		}
		for _, action := range statement.Actions {
			if selector.AllWorkspace && !IsAdmin(st, p.User, w.Organization) &&
				!slices.Contains(workspaceRoleActions("workspace_admin"), action) {
				return domain.Forbidden()
			}
			if !workspaceTokenAction(action) {
				return domain.Invalid("POLICY_INVALID", fmt.Sprintf("Action %q is unavailable for Workspace Keys", action))
			}
			if !slices.Contains(actions[action], selector.Kind) {
				supported := strings.Join(actions[action], ", ")
				if supported == "" {
					return domain.Invalid("POLICY_INVALID", fmt.Sprintf("Unknown action %q for resource kind %q", action, selector.Kind))
				}
				return domain.Invalid("POLICY_INVALID", fmt.Sprintf("Action %q is unavailable for resource kind %q (supported kinds: %s)", action, selector.Kind, supported))
			}
			envs := statement.Conditions.Environments
			// A Worker read may be narrowed to named environments. Unrestricted
			// reads also cover resource metadata, so retain their global check below.
			if len(envs) > 0 && !environmentAction(action) && action != "worker.read" {
				return domain.Invalid("POLICY_INVALID", "Action does not support an environment selector")
			}
			if len(envs) == 0 {
				// An unrestricted environment selector can cover future previews.
				// Only administrators can delegate this whole environment range.
				if environmentAction(action) && !workspaceDelegatesAll(st, p, w) {
					return domain.Forbidden()
				}
				envs = []string{"global"}
			}
			for _, env := range envs {
				if !EnvironmentValid(env) || env == "global" && len(statement.Conditions.Environments) != 0 {
					return domain.Invalid("POLICY_INVALID", "Invalid policy environment")
				}
				for _, id := range selector.IDs {
					t, err := Resolve(st, selector.Kind, id, env)
					if err != nil || t.Workspace != w.ID {
						return domain.Invalid("POLICY_INVALID", "Resource is outside the selected Workspace")
					}
					d, err := Authorize(st, p, action, t)
					if err != nil {
						return err
					}
					if !d.Allowed {
						return domain.Forbidden()
					}
				}
			}
		}
	}
	_, err := compileKey(domain.APIKey{ID: "validation", Policy: *policy})
	return err
}

func environmentAction(action string) bool {
	switch action {
	case "build.start", "log.read", "source.read", "worker.version.read", "worker.version.create", "worker.publish", "worker.rollback", "worker.access.read", "worker.access.manage":
		return true
	}
	return false
}

func workspaceDelegatesAll(st *domain.State, p Principal, w Target) bool {
	if p.Key != nil {
		return false
	}
	d, err := Authorize(st, p, "workspace.token.manage", w)
	return err == nil && d.Allowed
}
