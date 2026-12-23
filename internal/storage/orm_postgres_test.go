package storage

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/storage/models"
)

func TestORMModelsCoverTheCurrentSchema(t *testing.T) {
	store := postgresTestStore(t)
	ctx := context.Background()
	if models.SchemaSHA256 != bytesDigest([]byte(schemaSQL)) {
		t.Fatal("ORM mappings are stale relative to the DDL")
	}
	rows, err := store.pool.Query(ctx, `SELECT table_name,column_name FROM information_schema.columns WHERE table_schema=current_schema() AND (table_name LIKE 'krun_%' OR table_name LIKE 'worker_%')`)
	if err != nil {
		t.Fatal(err)
	}
	actual := map[string]map[string]bool{}
	for rows.Next() {
		var table, column string
		if err := rows.Scan(&table, &column); err != nil {
			t.Fatal(err)
		}
		if actual[table] == nil {
			actual[table] = map[string]bool{}
		}
		actual[table][column] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	// The migration ledger is managed by the migration runner, not Bun.
	delete(actual, "krun_schema_migrations")
	for _, model := range models.All() {
		table := store.orm.Dialect().Tables().Get(reflect.TypeOf(model).Elem())
		columns, ok := actual[table.Name]
		if !ok {
			t.Fatalf("model refers to nonexistent table %s", table.Name)
		}
		for _, field := range table.Fields {
			if !columns[field.Name] {
				t.Errorf("model %s has unknown column %s", table.Name, field.Name)
			}
			delete(columns, field.Name)
		}
		if len(columns) > 0 {
			t.Errorf("unmapped columns for %s: %v", table.Name, columns)
		}
		delete(actual, table.Name)
	}
	if len(actual) > 0 {
		t.Fatalf("tables without ORM models: %v", actual)
	}
	var foreignKeys int
	if err := store.pool.QueryRow(ctx, `SELECT count(*) FROM pg_constraint WHERE contype='f' AND connamespace=current_schema()::regnamespace`).Scan(&foreignKeys); err != nil {
		t.Fatal(err)
	}
	if foreignKeys != 0 {
		t.Fatal("unexpected foreign-key constraints")
	}
}

func TestORMPersistsEmptyFalseAndNullValues(t *testing.T) {
	store := postgresTestStore(t)
	ctx := context.Background()
	expiry := time.Now().UTC().Add(time.Hour)
	if err := store.Update(ctx, PartitionIAM, func(st *domain.State) error {
		st.Users["owner"] = domain.User{ID: "owner", Source: "test", Subject: "owner", Name: "old name", Status: "active", AuthVersion: 1}
		st.Organizations["org"] = domain.Organization{ID: "org", Name: "Organization", Sources: []string{"test"}, Revision: 1}
		st.Groups["group"] = domain.Group{ID: "group", ScopeKind: "organization", ScopeID: "org", Name: "Group", Members: []string{"owner"}, Revision: 1}
		st.Keys["key"] = domain.APIKey{ID: "key", Owner: "owner", Organization: "org", ScopeKind: "organization", Name: "old name", Prefix: "fixture", Policy: domain.Policy{Version: 1}, Expires: &expiry, Revoked: true, Revision: 1}
		st.KeyHashes["key"] = "fixture-hash"
		st.Revision++
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.Update(ctx, PartitionIAM, func(st *domain.State) error {
		user := st.Users["owner"]
		user.Name = ""
		st.Users[user.ID] = user
		key := st.Keys["key"]
		key.Name = ""
		key.Revoked = false
		key.Expires = nil
		key.Revision++
		st.Keys[key.ID] = key
		group := st.Groups["group"]
		group.Members = nil
		group.Revision++
		st.Groups[group.ID] = group
		st.Revision++
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var key models.APIKey
	if err := store.orm.NewSelect().Model(&key).Where("key_id = ?", "key").Scan(ctx); err != nil {
		t.Fatal(err)
	}
	if key.Name != "" || key.Revoked || key.ExpiresAt != nil || key.Revision != 2 {
		t.Fatalf("zero/null update was omitted: %+v", key)
	}
	var user models.User
	if err := store.orm.NewSelect().Model(&user).Where("user_id = ?", "owner").Scan(ctx); err != nil {
		t.Fatal(err)
	}
	if user.Name != "" {
		t.Fatal("empty user name was omitted")
	}
	count, err := store.orm.NewSelect().Model((*models.GroupMember)(nil)).Where("group_id = ?", "group").Count(ctx)
	if err != nil || count != 0 {
		t.Fatalf("empty group membership did not remove rows: %d %v", count, err)
	}
}

func TestORMRollsBackEarlierWritesAfterLaterCASConflict(t *testing.T) {
	store := postgresTestStore(t)
	ctx := context.Background()
	if err := store.Update(ctx, PartitionIAM, func(st *domain.State) error {
		st.Users["owner"] = domain.User{ID: "owner", Source: "test", Subject: "owner", Name: "before", Status: "active", AuthVersion: 1}
		st.Organizations["org"] = domain.Organization{ID: "org", Name: "before", Revision: 1}
		st.Revision++
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	err := store.Update(ctx, PartitionIAM, func(st *domain.State) error {
		user := st.Users["owner"]
		user.Name = "must roll back"
		st.Users[user.ID] = user
		org := st.Organizations["org"]
		org.Name = "stale update"
		org.Revision++
		st.Organizations[org.ID] = org
		st.Revision++
		// A separate writer changes the row after this callback's snapshot. User
		// writes run first; the later organization CAS must roll both changes back.
		_, err := store.pool.Exec(ctx, `UPDATE krun_organizations SET name='concurrent',revision=revision+1 WHERE org_id='org'`)
		return err
	})
	var conflict *domain.APIError
	if !errors.As(err, &conflict) || conflict.Code != "REVISION_CONFLICT" {
		t.Fatalf("expected conflict, got %v", err)
	}
	var name string
	if err := store.pool.QueryRow(ctx, `SELECT name FROM krun_users WHERE user_id='owner'`).Scan(&name); err != nil {
		t.Fatal(err)
	}
	if name != "before" {
		t.Fatalf("earlier ORM write escaped rollback: %q", name)
	}
	if err := store.pool.QueryRow(ctx, `SELECT name FROM krun_organizations WHERE org_id='org'`).Scan(&name); err != nil {
		t.Fatal(err)
	}
	if name != "concurrent" {
		t.Fatalf("concurrent writer was overwritten: %q", name)
	}
}

func TestORMAndNativeQueriesShareThePool(t *testing.T) {
	store := postgresTestStore(t)
	ctx := context.Background()
	at := time.Now().UTC()
	if err := store.InsertSession(ctx, "fixture", domain.Session{User: "actor", Created: at, Seen: at, Absolute: at.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := store.SessionByHash(ctx, digest("fixture")); err != nil || !ok {
		t.Fatalf("ORM session lookup: %t %v", ok, err)
	}
	var count int
	if err := store.pool.QueryRow(ctx, `SELECT count(*) FROM krun_sessions`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("native query: %d %v", count, err)
	}
	if stats := store.orm.DB.Stats(); stats.Idle != 0 || stats.InUse != 0 {
		t.Fatalf("ORM retained borrowed connections: %+v", stats)
	}
	if acquired := store.pool.Stat().AcquiredConns(); acquired != 0 {
		t.Fatalf("pool has %d borrowed connections", acquired)
	}
}

func TestOrganizationColumnRoundTrip(t *testing.T) {
	store := postgresTestStore(t)
	ctx := t.Context()
	first := domain.Organization{
		ID: "org1", ShortName: "team", Name: "Team", FullName: "Division / Team",
		Sources: []string{"sso"}, Revision: 1,
		Admission: domain.Admission{RequireOrgMembership: true, DisableMachineKeys: true},
	}
	second := domain.Organization{
		ID: "org2", ShortName: "other", Name: "Other", Sources: []string{"local"}, Revision: 1,
		Admission: domain.Admission{DisablePersonalKeys: true},
	}
	if err := store.Update(ctx, PartitionIAM, func(st *domain.State) error {
		st.Organizations[first.ID] = first
		st.Organizations[second.ID] = second
		st.Revision++
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.Update(ctx, PartitionIAM, func(st *domain.State) error {
		if !reflect.DeepEqual(st.Organizations[first.ID], first) || !reflect.DeepEqual(st.Organizations[second.ID], second) {
			t.Fatal("organization fields changed during insert or read")
		}
		org := st.Organizations[first.ID]
		org.ShortName = "ignored"
		org.FullName = ""
		org.Sources = nil
		org.Admission = domain.Admission{}
		org.Revision++
		st.Organizations[first.ID] = org
		st.Revision++
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(ctx, PartitionIAM)
	if err != nil {
		t.Fatal(err)
	}
	want := domain.Organization{ID: first.ID, Name: first.Name, ShortName: first.ShortName, Revision: 2, Sources: []string{}}
	if !reflect.DeepEqual(st.Organizations[first.ID], want) || !reflect.DeepEqual(st.Organizations[second.ID], second) {
		t.Fatalf("unexpected organization update: %+v", st.Organizations)
	}
}

func TestCatalogScopesKeepDirectoryAndAdminAccessSeparate(t *testing.T) {
	store := postgresTestStore(t)
	ctx := t.Context()
	_, err := store.pool.Exec(ctx, `
		INSERT INTO krun_organizations(org_id, name) VALUES ('direct','Direct'), ('sso','SSO'), ('guest','Guest');
		INSERT INTO krun_workspaces(workspace_id, org_id, name)
			SELECT 'ws-' || org_id, org_id, name FROM krun_organizations;
		INSERT INTO krun_members(org_id, user_id) VALUES ('direct','actor');
		INSERT INTO krun_group_members(group_id, user_id) VALUES ('admins','actor');
		INSERT INTO krun_assignments(assignment_id, subject_kind, subject_id, role, scope_kind, scope_id)
			VALUES ('a','group','admins','org_admin','organization','direct'),
			       ('b','group','admins','org_admin','organization','sso');
		INSERT INTO krun_directory_grants(namespace, kind, target_id, user_id, role, expires_at)
			VALUES ('test','organization','sso','actor','member',now() + interval '1 hour'),
			       ('test','workspace','ws-guest','actor','viewer',now() + interval '1 hour'),
			       ('test','workspace','ws-sso','actor','viewer',now() - interval '1 hour');
	`)
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name       string
		workspaces bool
		secondOrg  string
	}{
		{"organizations", false, "sso"},
		{"workspaces", true, "guest"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scope := ReadScope{
				User: "actor", ActorOnly: true, Summary: true,
				AllOrganizations: !tc.workspaces, WorkspaceDiscovery: tc.workspaces,
			}
			before := store.pool.Stat().AcquireCount()
			st, err := store.Open(WithReadScope(t.Context(), scope), PartitionIAM)
			if err != nil {
				t.Fatal(err)
			}
			if got := store.pool.Stat().AcquireCount() - before; got != 1 {
				t.Fatalf("catalog acquired %d connections, want one batch", got)
			}
			if len(st.Organizations) != 2 || st.Organizations["direct"].ID == "" || st.Organizations[tc.secondOrg].ID == "" {
				t.Fatalf("unexpected organizations: %+v", st.Organizations)
			}
			if tc.workspaces && (len(st.Workspaces) != 2 || st.Workspaces["ws-direct"].ID == "" || st.Workspaces["ws-guest"].ID == "") {
				t.Fatalf("unexpected workspaces: %+v", st.Workspaces)
			}
		})
	}
}
