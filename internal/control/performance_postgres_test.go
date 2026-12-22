package control

import (
	"context"

	"net/http/httptest"
	"os"
	"testing"
	"time"

	appconfig "github.com/krun-dev/krun/internal/config"
)

func seedPerformanceSites(t *testing.T, s *Store, n int) {
	t.Helper()
	ctx := context.Background()
	statements := []string{
		`INSERT INTO krun_users(user_id,source,subject,name,status) VALUES('actor','local','actor','Actor','active')`,
		`INSERT INTO krun_organizations(org_id,name) VALUES('tenant','Tenant'),('other','Other')`,
		`INSERT INTO krun_members(org_id,user_id) VALUES('tenant','actor')`,
		`INSERT INTO krun_assignments(assignment_id,subject_kind,subject_id,role,scope_kind,scope_id) VALUES('grant','user','actor','org_admin','organization','tenant')`,
		`INSERT INTO krun_workspaces(workspace_id,org_id,name) VALUES('ws-tenant','tenant','Tenant'),('ws-other','other','Other')`,
		`INSERT INTO krun_resources(resource_id,kind,org_id,workspace_id,name,locator) SELECT 'site-'||repeat('0',greatest(0,6-length(i::text)))||i::text,'worker',CASE WHEN i%2=0 THEN 'tenant' ELSE 'other' END,CASE WHEN i%2=0 THEN 'ws-tenant' ELSE 'ws-other' END,'Site '||i,'site-'||repeat('0',greatest(0,6-length(i::text)))||i::text FROM generate_series(1,$1::int)i`,
		`INSERT INTO krun_workers(worker_id,org_id,network_profile) SELECT resource_id,workspace_id,'default' FROM krun_resources`,
		`INSERT INTO krun_worker_placements(worker_id,pool_id,org_id,network_profile,role,state,revision,created_at,updated_at) SELECT resource_id,'default',workspace_id,'default','primary','active',1,now(),now() FROM krun_resources`,
		`INSERT INTO krun_worker_environments(worker_id,env_name,enabled,config_revision,variables) SELECT resource_id,'production',true,1,'{}'::jsonb FROM krun_resources`,
	}
	for _, query := range statements {
		var args []any
		if query == statements[5] {
			args = []any{n}
		}
		if _, err := postgresTestPool(s).Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPostgresScopedSiteReadsAndPagination(t *testing.T) {
	s := postgresTestStore(t)
	seedPerformanceSites(t, s, 1000)
	ctx := context.Background()
	scope := stateReadScope{User: "actor", Organization: "tenant", Workspace: "ws-tenant", Worker: "site-000002", Kind: "worker", Limit: 100}
	st, err := s.Open(withStateScope(ctx, scope), PartitionAll)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Resources) != 1 || len(st.Workers.Workers) != 1 || len(st.Organizations) != 1 || len(st.Users) != 1 {
		t.Fatalf("unbounded scoped load: resources=%d services=%d orgs=%d users=%d", len(st.Resources), len(st.Workers.Workers), len(st.Organizations), len(st.Users))
	}
	p := Principal{User: st.Users["actor"]}
	d, err := Authorize(st, p, "worker.read", Target{Kind: "worker", ID: scope.Worker, Organization: "tenant", Workspace: "ws-tenant", Environment: "production"})
	if err != nil || !d.Allowed {
		t.Fatalf("actor grant lost: %+v %v", d, err)
	}
	scope.Worker = "site-000001"
	st, err = s.Open(withStateScope(ctx, scope), PartitionAll)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Resources) != 0 || len(st.Workers.Workers) != 0 {
		t.Fatal("cross-tenant entity loaded")
	}
	scope.Worker = ""
	scope.Summary = true
	scope.Limit = 37
	seen := map[string]bool{}
	for page := 0; page < 20; page++ {
		st, err = s.Open(withStateScope(ctx, scope), PartitionAll)
		if err != nil {
			t.Fatal(err)
		}
		if len(st.Resources) > 37 || len(st.Workers.Workers) > 37 || len(st.Workers.Builds) != 0 {
			t.Fatal("unbounded summary page")
		}
		for id := range st.Resources {
			if seen[id] {
				t.Fatalf("duplicate cursor result %s", id)
			}
			seen[id] = true
		}
		r := httptest.NewRequest("GET", "/api/v1/orgs/tenant/workers", nil).WithContext(withStateScope(ctx, scope))
		result, _, _ := resourcePageItems(st, r, nil)
		next, _ := result.(map[string]any)["next_after"].(string)
		if next == "" {
			break
		}
		scope.After = next
	}
	if len(seen) != 500 {
		t.Fatalf("pagination omitted sites: %d", len(seen))
	}
}

func TestPostgresWorkQueueRotatesPastFirstHundred(t *testing.T) {
	s := postgresTestStore(t)
	ctx := context.Background()
	if _, err := postgresTestPool(s).Exec(ctx, `INSERT INTO krun_worker_builds(build_id,org_id,worker_id,env_name,state,created_at) SELECT 'b-'||lpad(i::text,4,'0'),'org','site','production','queued',now()-'1 day'::interval FROM generate_series(1,250)i`); err != nil {
		t.Fatal(err)
	}
	first, err := s.PendingWork(ctx, 100)
	if err != nil || len(first.Builds) != 100 {
		t.Fatal(err)
	}
	for id := range first.Builds {
		if err = s.ScheduleBuildRetry(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	second, err := s.PendingWork(ctx, 100)
	if err != nil || len(second.Builds) != 100 {
		t.Fatal(err)
	}
	for id := range second.Builds {
		if _, ok := first.Builds[id]; ok {
			t.Fatal("old admission window starved new work")
		}
	}
	for id := range second.Builds {
		ok, err := s.ClaimBuild(ctx, id, "replica")
		if err != nil || !ok {
			t.Fatal(err)
		}
		started, err := s.BuildExecutionStarted(ctx, id, time.Time{})
		if err != nil || time.Since(started) > time.Second {
			t.Fatalf("queue age consumed execution timeout: %v %v", started, err)
		}
		break
	}
}

func TestPostgresLoginAndStartupDoNotLoadSiteCatalogue(t *testing.T) {
	store := postgresTestStore(t)
	seedPerformanceSites(t, store, 1000)
	ctx := context.Background()
	state, err := store.Open(context.WithValue(ctx, loginReadScopeKey{}, loginReadScope{Source: "local", Subject: "actor"}), PartitionIAM)
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Users) != 1 || len(state.Resources) != 0 || len(state.Organizations) != 0 || len(state.Assignments) != 0 {
		t.Fatal("login loaded unrelated IAM state")
	}
	config := appconfig.Config{DB: os.Getenv("KRUN_TEST_POSTGRES_URL"), Development: true, PublicURL: "http://127.0.0.1:4381", Providers: []appconfig.ProviderConfig{{ID: "local", Type: "dev", Source: "local", Name: "Development", Registration: "jit"}}}
	if _, err = NewServer(ctx, config, store); err != nil {
		t.Fatal(err)
	}
	var sites int
	if err = postgresTestPool(store).QueryRow(ctx, `SELECT count(*) FROM krun_resources`).Scan(&sites); err != nil || sites != 1000 {
		t.Fatalf("provider registration changed site metadata: %d %v", sites, err)
	}
}

func TestPostgresActorScopeIsolatesOtherOrganizations(t *testing.T) {
	store := postgresTestStore(t)
	seedPerformanceSites(t, store, 10)
	ctx := context.Background()
	for _, query := range []string{
		`INSERT INTO krun_members(org_id,user_id) VALUES('other','actor')`,
		`INSERT INTO krun_groups(group_id,scope_kind,scope_id,name) VALUES('g-sys','system','system','Sys'),('g-tenant','organization','tenant','T'),('g-other','organization','other','O')`,
		`INSERT INTO krun_group_members(group_id,user_id) VALUES('g-sys','actor'),('g-tenant','actor'),('g-other','actor')`,
		`INSERT INTO krun_assignments(assignment_id,subject_kind,subject_id,role,scope_kind,scope_id) VALUES
			('grant-sys','user','actor','system_admin','system','system'),
			('grant-other-org','user','actor','member','organization','other'),
			('grant-other-worker','user','actor','member','worker','site-000001'),
			('grant-tenant-worker','user','actor','member','worker','site-000002')`,
	} {
		if _, err := postgresTestPool(store).Exec(ctx, query); err != nil {
			t.Fatal(err)
		}
	}

	orgState, err := store.Open(withStateScope(ctx, stateReadScope{User: "actor", Organization: "tenant", ActorOnly: true, Summary: true}), PartitionIAM)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := orgState.Assignments["grant-other-org"]; ok {
		t.Fatal("actor org scope loaded assignment from another organization")
	}
	if _, ok := orgState.Assignments["grant-other-worker"]; ok {
		t.Fatal("actor org scope loaded worker assignment from another organization")
	}
	if _, ok := orgState.Assignments["grant-sys"]; !ok {
		t.Fatal("actor org scope dropped system assignment")
	}
	if _, ok := orgState.Assignments["grant"]; !ok {
		t.Fatal("actor org scope dropped target organization assignment")
	}
	if _, ok := orgState.Assignments["grant-tenant-worker"]; !ok {
		t.Fatal("actor org scope dropped target organization worker assignment")
	}
	if _, ok := orgState.Groups["g-other"]; ok {
		t.Fatal("actor org scope loaded group from another organization")
	}
	if _, ok := orgState.Groups["g-sys"]; !ok || orgState.Groups["g-tenant"].ID == "" {
		t.Fatal("actor org scope dropped system or target organization group")
	}
	if _, ok := orgState.Resources["site-000001"]; ok {
		t.Fatal("actor org scope loaded resource from another organization")
	}

	sysState, err := store.Open(withStateScope(ctx, stateReadScope{User: "actor", ActorOnly: true, Summary: true}), PartitionIAM)
	if err != nil {
		t.Fatal(err)
	}
	if len(sysState.Assignments) != 1 || sysState.Assignments["grant-sys"].ID == "" {
		t.Fatalf("actor system scope loaded non-system assignments: %+v", sysState.Assignments)
	}
	if len(sysState.Groups) != 1 || sysState.Groups["g-sys"].ID == "" {
		t.Fatalf("actor system scope loaded non-system groups: %+v", sysState.Groups)
	}
	if len(sysState.Resources) != 0 {
		t.Fatalf("actor system scope loaded resources: %+v", sysState.Resources)
	}
}
