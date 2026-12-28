package storage

import (
	"github.com/jackc/pgx/v5"
	"github.com/krun-dev/krun/internal/storage/models"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
)

// Compile the fixed projections and discovery queries once. Only pgx binds
// request values ($1 user, $2 key, $3 requested directory organization) and executes them in the state batch.
var catalogSQL = buildCatalogQueries()

type catalogQueries struct {
	organizations, workspaces                           string
	userOrganizations, userWorkspaces, workspaceParents string
}

func buildCatalogQueries() catalogQueries {
	db := bun.NewDB(nil, pgdialect.New())
	organizations := db.NewSelect().Model((*models.Organization)(nil)).Column(organizationColumns...)
	workspaceColumns := []string{
		"workspace_id", "org_id", "name", "revision", "ownership_revision",
		"require_org_membership", "disable_personal_keys", "disable_machine_keys",
	}
	workspaces := db.NewSelect().Model((*models.Workspace)(nil))
	queries := catalogQueries{
		organizations: organizations.String(),
		workspaces:    workspaces.Clone().Column(workspaceColumns...).String(),
	}

	direct := db.NewSelect().Model((*models.Member)(nil)).Column("org_id").Where("user_id = $1")
	directory := func(kind string) *bun.SelectQuery {
		return db.NewSelect().Model((*models.DirectoryGrant)(nil)).Column("target_id").
			Where("user_id = $1").Where("kind = ?", kind).Where("expires_at > now()")
	}
	groups := db.NewSelect().Model((*models.GroupMember)(nil)).Column("group_id").Where("user_id = $1")
	assignments := func() *bun.SelectQuery {
		return db.NewSelect().Model((*models.Assignment)(nil)).
			Where("(subject_kind = 'user' AND subject_id = $1) OR (subject_kind = 'group' AND subject_id IN (?))", groups)
	}
	systemAdmin := assignments().ColumnExpr("1").Where("scope_kind = 'system' AND role = 'system_admin'")
	managed := assignments().Column("scope_id").Where("scope_kind = 'organization' AND role IN ('org_admin','all_workspaces_admin')").
		Where("(scope_id IN (?) OR scope_id IN (?))", direct, directory("organization").Where("role IN ('department_member','department_workspace_creator')"))

	// Directory membership grants organization read access, not workspace
	// administration. A guest can also discover a workspace via its own grants.
	organizations.Where("org_id IN (?)", direct).WhereOr("EXISTS (?)", systemAdmin)
	queries.userOrganizations = organizations.Clone().WhereOr("org_id IN (?)", directory("organization")).String()

	key := db.NewSelect().Model((*models.APIKey)(nil)).Column("workspace_id").
		Where("key_id = $2").Where("scope_kind = 'workspace'")
	memberships := db.NewSelect().Model((*models.WorkspaceMember)(nil)).Column("workspace_id").Where("user_id = $1")
	workspaces.Where("workspace_id IN (?)", key).
		WhereOr("workspace_id IN (?)", directory("workspace")).
		WhereOr("workspace_id IN (?)", memberships).
		WhereOr("workspace_id IN (?)", assignments().Column("scope_id").Where("scope_kind = 'workspace'")).
		WhereOr("org_id IN (?)", managed).
		WhereOr("org_id = $3 AND org_id IN (?)", directory("organization")).
		WhereOr("EXISTS (?)", systemAdmin)
	queries.userWorkspaces = workspaces.Clone().Column(workspaceColumns...).String()
	queries.workspaceParents = organizations.WhereOr("org_id IN (?)", workspaces.Column("org_id")).String()
	return queries
}

func (q catalogQueries) queue(batch *pgx.Batch, scope ReadScope, table string) bool {
	switch {
	case scope.WorkspaceDiscovery && table == "krun_workspaces":
		batch.Queue(q.userWorkspaces, scope.User, scope.Key, scope.DirectoryOrg)
	case scope.WorkspaceDiscovery && table == "krun_organizations":
		batch.Queue(q.workspaceParents, scope.User, scope.Key, scope.DirectoryOrg)
	case scope.AllOrganizations && table == "krun_organizations":
		batch.Queue(q.userOrganizations, scope.User)
	default:
		return false
	}
	return true
}
