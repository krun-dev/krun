package storage

import (
	"context"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// A scope is a query boundary, never an authorization decision. Handlers still
// authorize every result against the actor's current grants.
type ReadScope struct {
	User, Key, Organization, Worker, Kind, After                 string
	Search, Workspace, DirectoryOrg                              string
	NewestFirst                                                  *CreationCursor
	WorkspaceDiscovery                                           bool
	WorkspaceDirectory, WorkspacePolicies                        bool
	Limit                                                        int
	WorkerOverview                                               bool
	WatchBuild                                                   string
	Summary                                                      bool
	ActorOnly, AllOrganizations                                  bool
	OrganizationWide                                             bool
	WorkerActivityOnly, WorkerSiteBarOnly, WorkerHostnameTargets bool
}

type ReadScopeKey struct{}

func WithReadScope(ctx context.Context, scope ReadScope) context.Context {
	return context.WithValue(ctx, ReadScopeKey{}, scope)
}

// queueStateRead preserves the shared row decoders while moving filtering into
// indexed SQL. It returns false and skips queuing when the scope statically
// guarantees an empty result set.
func queueStateRead(ctx context.Context, b *pgx.Batch, table, query string) bool {
	if handled, queued := queueInvitationRead(ctx, b, table, query); handled {
		return queued
	}
	if handled, queued := queueLoginRead(ctx, b, table, query); handled {
		return queued
	}
	scope, ok := ctx.Value(ReadScopeKey{}).(ReadScope)
	if !ok {
		b.Queue(query)
		return true
	}
	if scope.ActorOnly && !scope.OrganizationWide && catalogSQL.queue(b, scope, table) {
		return true
	}
	pred := scopePredicate(table, scope)
	if pred == "false" {
		return false
	}
	split := strings.SplitN(query, " ORDER BY ", 2)
	query = split[0] + " WHERE " + pred
	if len(split) > 1 {
		query += " ORDER BY " + split[1]
	}
	// pgx rejects unused bind arguments. A typed VALUES row makes the common
	// argument contract explicit, including for deliberately empty tables.
	var stamp *time.Time
	if scope.NewestFirst != nil {
		scope.After = scope.NewestFirst.ID
		stamp = scope.NewestFirst.Created
	}
	query = `WITH scope_args AS (SELECT $1::text,$2::text,$3::text,$4::text,$5::text,$6::text,$7::int,$8::text,$9::text,$10::timestamptz) ` + query
	b.Queue(query, scope.User, scope.Organization, scope.Worker, scope.Key, scope.Kind, scope.After, scope.Limit, scope.Search, scope.Workspace, stamp)
	return true
}

func scopePredicate(table string, scope ReadScope) string {
	if scope.WorkspacePolicies {
		// Restrict policy subjects to the requested workspace. Preserve
		// the actor's membership, group and parent grants for authorization.
		const workspace = `scope_kind='workspace' AND scope_id=$9`
		switch table {
		case "krun_users":
			return `user_id=$1 OR user_id IN (SELECT subject_id FROM krun_assignments WHERE subject_kind='user' AND ` + workspace + `)`
		case "krun_groups":
			return `(scope_kind='system' OR scope_id=$2) AND (group_id IN (SELECT group_id FROM krun_group_members WHERE user_id=$1)
				OR group_id IN (SELECT subject_id FROM krun_assignments WHERE subject_kind='group' AND ` + workspace + `))`
		case "krun_assignments":
			return `(` + workspace + `) OR ((scope_kind='system' OR scope_kind='organization' AND scope_id=$2)
				AND (subject_kind='user' AND subject_id=$1 OR subject_kind='group' AND subject_id IN (SELECT group_id FROM krun_group_members WHERE user_id=$1)))`
		case "krun_resources", "krun_worker_buckets":
			return "false"
		case "krun_api_keys":
			return `key_id=$4`
		}
	}
	if scope.OrganizationWide && (table == "krun_directory_grants" || table == "krun_access_blocks") {
		return `user_id=$1 OR (kind='organization' AND target_id=$2)`
	}
	if table == "krun_directory_grants" || table == "krun_access_blocks" {
		return `user_id=$1`
	}
	if scope.OrganizationWide {
		return organizationWidePredicate(table)
	}
	cursor := `($3<>'' OR resource_id COLLATE "C">$6 COLLATE "C")`
	order := `resource_id COLLATE "C"`
	if scope.NewestFirst != nil {
		// Only native Worker summaries use creation order. Keep the candidate
		// set identical for resources, grants and environment reads.
		// Swapping IDs in the tuple compares time DESC, then ID ASC.
		cursor = `($6='' OR (created_at, $6 COLLATE "C") <
			(coalesce($10, (SELECT created_at FROM krun_resources
				WHERE resource_id=$6 AND org_id=$2 AND kind=$5 AND coalesce(workspace_id,'')=$9)),
			 resource_id COLLATE "C"))`
		order = "created_at DESC, " + order
	}
	resources := `SELECT resource_id FROM krun_resources
		WHERE org_id=$2 AND kind=$5 AND (($9<>'' AND workspace_id=$9) OR ($9='' AND workspace_id IS NULL))
		  AND ($3='' OR resource_id=$3) AND ` + cursor + `
		  AND ($8='' OR strpos(lower(name),lower($8))>0 OR strpos(lower(resource_id),lower($8))>0 OR strpos(lower(locator),lower($8))>0)
		ORDER BY ` + order + ` LIMIT $7`
	if scope.WorkerHostnameTargets {
		resources = `SELECT resource_id FROM krun_resources WHERE org_id=$2 AND kind='worker' AND COALESCE(workspace_id,'')=$9`
	}
	workers := `worker_id IN (` + resources + `)`
	pred := "false"
	switch table {
	case "krun_worker_buckets":
		pred = `org_id=COALESCE(NULLIF($9,''),$2)`
	case "krun_workspaces":
		pred = `org_id=$2 AND workspace_id=$9`
	case "krun_workspace_members":
		pred = `user_id=$1 AND workspace_id=$9`
		if scope.WorkspaceDirectory {
			pred = `workspace_id=$9`
		}
	case "krun_workspace_invitations":
		if scope.WorkspaceDirectory {
			pred = `workspace_id=$9 AND expires_at > now()`
		}
	case "krun_users":
		pred = `user_id=$1`
		if scope.WorkspaceDirectory {
			pred += ` OR user_id IN (SELECT user_id FROM krun_workspace_members WHERE workspace_id=$9)
				OR user_id IN (SELECT user_id FROM krun_workspace_invitations WHERE workspace_id=$9 AND expires_at > now())`
		}
	case "krun_organizations":
		pred = `org_id=$2`
	case "krun_members":
		pred = `user_id=$1 AND org_id=$2`
	case "krun_groups":
		pred = `group_id IN (SELECT group_id FROM krun_group_members WHERE user_id=$1) AND (scope_kind='system' OR scope_id=$2)`
	case "krun_group_members":
		pred = `user_id=$1`
	case "krun_assignments":
		pred = `(subject_kind='user' AND subject_id=$1 OR subject_kind='group' AND subject_id IN (SELECT group_id FROM krun_group_members WHERE user_id=$1)) AND (scope_kind='system' OR scope_kind='organization' AND scope_id=$2 OR scope_kind='workspace' AND scope_id=$9 OR scope_id IN (` + resources + `))`
	case "krun_resources":
		pred = `resource_id IN (` + resources + `)`
	case "krun_api_keys":
		pred = `key_id=$4 OR ($9<>'' AND workspace_id=$9)`
	case "krun_identity_sources", "krun_identity_providers", "krun_meta":
		pred = `true`
	case "krun_workers", "krun_worker_placements", "krun_worker_environments":
		pred = workers
	case "krun_worker_configurations", "krun_worker_deployments", "krun_worker_builds", "krun_worker_versions", "krun_worker_operations", "krun_worker_history", "krun_worker_secret_versions":
		if !scope.Summary {
			pred = workers
		}
	case "krun_worker_artifacts":
		if !scope.Summary {
			pred = `artifact_id IN (SELECT artifact_id FROM krun_worker_builds WHERE ` + workers + ` UNION SELECT artifact_id FROM krun_worker_versions WHERE ` + workers + `)`
		}
	case "krun_worker_idempotency":
		if !scope.Summary {
			pred = `idem_key LIKE replace(replace(replace(COALESCE(NULLIF($9,''),$2),'\','\\'),'_','\_'),'%','\%') || '/' || replace(replace(replace($3,'\','\\'),'_','\_'),'%','\%') || '/%'`
		}
	}
	if !scope.ActorOnly {
		return pred
	}
	actor := `(subject_kind='user' AND subject_id=$1 OR subject_kind='group' AND subject_id IN(SELECT group_id FROM krun_group_members WHERE user_id=$1))`
	actorResources := `SELECT scope_id FROM krun_assignments WHERE ` + actor + ` AND scope_kind IN('worker','model')`
	if table == "krun_api_keys" && scope.Workspace == "" && !scope.WorkspaceDiscovery {
		return `key_id=$4 OR owner_user_id=$1 AND scope_kind='personal'`
	}
	crossOrg := scope.AllOrganizations || scope.WorkspaceDiscovery
	switch table {
	case "krun_resources":
		switch {
		case scope.Organization != "":
			pred = `resource_id IN(` + actorResources + `) AND org_id=$2`
		case crossOrg:
			pred = `resource_id IN(` + actorResources + `)`
		default:
			pred = `false`
		}
	case "krun_assignments":
		pred = actor
		if !crossOrg {
			if scope.Organization == "" {
				pred += ` AND scope_kind='system'`
			} else {
				pred += ` AND (scope_kind='system' OR scope_kind='organization' AND scope_id=$2 OR scope_kind='workspace' AND scope_id=$9 OR scope_id IN (SELECT resource_id FROM krun_resources WHERE org_id=$2))`
			}
		}
	case "krun_groups":
		pred = `group_id IN(SELECT group_id FROM krun_group_members WHERE user_id=$1)`
		if !crossOrg {
			if scope.Organization == "" {
				pred += ` AND scope_kind='system'`
			} else {
				pred += ` AND (scope_kind='system' OR scope_id=$2)`
			}
		}
	case "krun_workspace_members":
		if scope.WorkspaceDiscovery {
			pred = `user_id=$1`
		}
	case "krun_members":
		pred = `user_id=$1`
		if !crossOrg {
			pred += ` AND org_id=$2`
		}
	}
	return pred
}

func organizationWidePredicate(table string) string {
	actor := `(subject_kind='user' AND subject_id=$1 OR subject_kind='group' AND subject_id IN(SELECT group_id FROM krun_group_members WHERE user_id=$1))`
	actorOrgs := `SELECT org_id FROM krun_members WHERE user_id=$1`
	actorGroups := `SELECT group_id FROM krun_group_members WHERE user_id=$1`
	actorResources := `SELECT scope_id FROM krun_assignments WHERE ` + actor + ` AND scope_kind IN ('worker','model')`
	orgGroups := `SELECT group_id FROM krun_groups WHERE scope_kind='system' OR scope_id=$2`
	orgResources := `SELECT resource_id FROM krun_resources WHERE org_id=$2`
	orgSpaces := `SELECT workspace_id FROM krun_workspaces WHERE org_id=$2`
	switch table {
	case "krun_users":
		return `user_id=$1 OR user_id IN (SELECT user_id FROM krun_members WHERE org_id=$2) OR user_id IN (SELECT user_id FROM krun_directory_grants WHERE kind='organization' AND target_id=$2 AND expires_at>now())`
	case "krun_organizations":
		return `org_id=$2 OR org_id IN (` + actorOrgs + `)`
	case "krun_workspaces":
		return `org_id=$2`
	case "krun_members":
		return `org_id=$2 OR user_id=$1`
	case "krun_resources":
		return `org_id=$2 OR resource_id IN (` + actorResources + `)`
	case "krun_api_keys":
		return `org_id=$2 OR key_id=$4`
	case "krun_groups":
		return `group_id IN (` + actorGroups + `) OR scope_kind='system' OR scope_id=$2`
	case "krun_group_members":
		return `group_id IN (` + orgGroups + `) OR user_id=$1`
	case "krun_assignments":
		return `(` + actor + `) OR scope_kind='system' OR scope_kind='organization' AND scope_id=$2 OR scope_kind='workspace' AND scope_id IN (` + orgSpaces + `) OR scope_id IN (` + orgResources + `)`
	case "krun_identity_sources", "krun_identity_providers", "krun_meta":
		return `true`
	default:
		return "false"
	}
}

type LoginScope struct {
	Source, Subject, Directory, OrganizationID, WorkspaceID string
	PersonalOrganization                                    bool
}

type LoginScopeKey struct{}

func queueLoginRead(ctx context.Context, b *pgx.Batch, table, query string) (bool, bool) {
	scope, ok := ctx.Value(LoginScopeKey{}).(LoginScope)
	if !ok {
		return false, false
	}
	if scope.Directory != "" {
		if predicate := directoryLoginPredicate(table); predicate != "" {
			base := `WITH args AS (SELECT $1::text,$2::text,$3::text,$4::text,$5::text) ` + query
			parts := strings.SplitN(base, " ORDER BY ", 2)
			base = parts[0] + " WHERE " + predicate
			if len(parts) > 1 {
				base += " ORDER BY " + parts[1]
			}
			b.Queue(base, scope.Source, scope.Subject, scope.Directory, scope.OrganizationID, scope.WorkspaceID)
			return true, true
		}
	}
	parts := strings.SplitN(query, " ORDER BY ", 2)
	base := parts[0]
	switch table {
	case "krun_users", "krun_invitations":
		base += " WHERE source=$1 AND subject=$2"
		if len(parts) > 1 {
			base += " ORDER BY " + parts[1]
		}
		b.Queue(base, scope.Source, scope.Subject)
		return true, true
	case "krun_identity_sources", "krun_identity_providers", "krun_meta":
		b.Queue(query)
		return true, true
	case "krun_members":
		if scope.PersonalOrganization {
			base += " WHERE user_id IN (SELECT user_id FROM krun_users WHERE source=$1 AND subject=$2)"
			if len(parts) > 1 {
				base += " ORDER BY " + parts[1]
			}
			b.Queue(base, scope.Source, scope.Subject)
			return true, true
		}
		return true, false
	default:
		return true, false
	}
}

func directoryLoginPredicate(table string) string {
	switch table {
	case "krun_directory_mappings":
		return `namespace=$3`
	case "krun_directory_grants", "krun_access_blocks":
		return `user_id IN (SELECT user_id FROM krun_users WHERE source=$1 AND subject=$2)`
	case "krun_organizations":
		return `org_id=$4 OR org_id IN (SELECT target_id FROM krun_directory_mappings WHERE namespace=$3 AND kind='organization') OR org_id IN (SELECT org_id FROM krun_workspaces WHERE workspace_id=$5 OR workspace_id IN (SELECT target_id FROM krun_directory_mappings WHERE namespace=$3 AND kind='workspace'))`
	case "krun_workspaces":
		return `workspace_id=$5 OR workspace_id IN (SELECT target_id FROM krun_directory_mappings WHERE namespace=$3 AND kind='workspace')`
	}
	return ""
}
