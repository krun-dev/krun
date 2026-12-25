package control

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	authapp "github.com/krun-dev/krun/internal/auth"
	kruncli "github.com/krun-dev/krun/internal/cli"
	appconfig "github.com/krun-dev/krun/internal/config"
	"github.com/krun-dev/krun/internal/domain"
	workerapp "github.com/krun-dev/krun/internal/workers"
)

func mustWorkspaceRequest(t *testing.T, s *Server, method, path, token, data string, status int, out any) {
	t.Helper()
	r := request(s, method, path, token, data)
	if r.Code != status {
		t.Fatalf("%s %s returned %d, want %d: %s", method, path, r.Code, status, r.Body.String())
	}
	if out != nil {
		if err := json.Unmarshal(r.Body.Bytes(), out); err != nil {
			t.Fatal(err)
		}
	}
}

func TestWorkspaceKeyCLILogin(t *testing.T) {
	s, _, _ := cfTestServer(t)
	server := httptest.NewServer(s)
	defer server.Close()
	t.Setenv("KRUN_TOKEN", "")
	t.Setenv("KRUN_ENDPOINT", "")
	const admin = "krun_cli_admin"
	const base = "/api/v1/orgs/org-a/workspaces"
	var ws domain.Workspace
	mustWorkspaceRequest(t, s, "POST", base, admin, `{"name":"CLI"}`, 201, &ws)
	keys := base + "/" + ws.ID + "/api-keys"
	policy := fmt.Sprintf(`{"name":"ci","expires_in":3600,"policy":{"schema_version":1,"statements":[
		{"effect":"allow","actions":["worker.list"],"resource":{"kind":"workspace","ids":[%q]}}]}}`, ws.ID)
	var key struct{ ID, Key string }
	mustWorkspaceRequest(t, s, "POST", keys, admin, policy, 201, &key)
	profile := filepath.Join(t.TempDir(), "cli.yaml")
	var out bytes.Buffer
	login := []string{"login", "--token-stdin", "--endpoint", server.URL, "--profile", profile}
	if err := kruncli.Run(t.Context(), login, strings.NewReader(key.Key+"\n"), &out, &out); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := kruncli.Run(t.Context(), []string{"whoami", "--profile", profile}, strings.NewReader(""), &out, &out); err != nil {
		t.Fatal(err)
	}
	var identity map[string]string
	if err := json.Unmarshal(out.Bytes(), &identity); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"credential_kind": "api_key",
		"scope_kind":      "workspace",
		"workspace_id":    ws.ID,
		"key_id":          key.ID,
	}
	if !reflect.DeepEqual(identity, want) {
		t.Fatal("expected only the machine credential identity")
	}
	mustWorkspaceRequest(t, s, "GET", "/api/v1/orgs", key.Key, "", 404, nil)
	mustWorkspaceRequest(t, s, "POST", keys+"/"+key.ID+"/rotations", admin, `{"expected_revision":1}`, 200, nil)
	mustWorkspaceRequest(t, s, "GET", "/api/auth/me", key.Key, "", 401, nil)
}

func TestWorkspaceCloudflareAccountAndMachineCredential(t *testing.T) {
	s, store, _ := cfTestServer(t)
	enableTestObjectStorage(t, s)
	enableWorkerSecrets(s.Config.Workers)
	suffix := &s.Config.Workers.Domains[0]
	suffix.Types = append(suffix.Types, appconfig.WorkerDomainApplication, appconfig.WorkerDomainCustom)
	ctx := t.Context()
	if err := store.Update(ctx, PartitionIAM, func(st *State) error {
		st.Users["provisioner"] = User{ID: "provisioner", Source: "local", Subject: "provisioner", Status: "active", AuthVersion: 1}
		st.Members[memberKey("org-a", "provisioner")] = Member{Organization: "org-a", User: "provisioner"}
		st.Assignments["provisioner"] = Assignment{ID: "provisioner", SubjectKind: "user", SubjectID: "provisioner", Role: "org_admin", ScopeKind: "organization", ScopeID: "org-a"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	insertTestSession(t, store, "krun_cli_provisioner", Session{User: "provisioner", CLI: true})
	const admin = "krun_cli_admin"
	const orgPath = "/api/v1/orgs/org-a/workspaces"
	var ws, other domain.Workspace
	mustWorkspaceRequest(t, s, "POST", orgPath, admin, `{"name":"Orders"}`, 201, &ws)
	mustWorkspaceRequest(t, s, "POST", orgPath, admin, `{"name":"Sibling"}`, 201, &other)
	path := orgPath + "/" + ws.ID
	var worker Resource
	mustWorkspaceRequest(t, s, "POST", path+"/workers", admin, `{"name":"workspace-orders"}`, 201, &worker)
	var key struct {
		ID  string `json:"id"`
		Key string `json:"key"`
	}
	policy := fmt.Sprintf(`{"name":"ci","expires_in":3600,"policy":{"schema_version":1,"statements":[
		{"effect":"allow","actions":["workspace.read","worker.list","worker.hostname.read","worker.hostname.manage"],"resource":{"kind":"workspace","ids":[%q]}},
		{"effect":"allow","actions":["worker.read","worker.update","worker.version.read"],"resource":{"kind":"worker","ids":[%q]}}]}}`, ws.ID, worker.ID)
	mustWorkspaceRequest(t, s, "POST", path+"/api-keys", "krun_cli_provisioner", policy, 201, &key)
	if err := store.Update(ctx, PartitionIAM, func(st *State) error {
		u := st.Users["provisioner"]
		u.Status = "disabled"
		u.AuthVersion++
		st.Users[u.ID] = u
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	account := cfPrefix + "/accounts/" + ws.ID
	otherAccount := cfPrefix + "/accounts/" + other.ID
	mustWorkspaceRequest(t, s, "PUT", account, admin, fmt.Sprintf(`{"id":%q,"name":"New orders","type":{}}`, ws.ID), 200, nil)
	mustWorkspaceRequest(t, s, "GET", path, admin, "", 200, &ws)
	if ws.Name != "New orders" {
		t.Fatalf("Cloudflare account update did not rename the Workspace: %q", ws.Name)
	}
	var cf struct {
		Success bool
		Result  []struct{ ID string }
	}
	mustWorkspaceRequest(t, s, "GET", cfPrefix+"/accounts", key.Key, "", 200, &cf)
	if !cf.Success || len(cf.Result) != 1 || cf.Result[0].ID != ws.ID {
		t.Fatalf("unexpected accounts: %+v", cf)
	}
	modern := "/workers/workers/" + worker.ID
	mustWorkspaceRequest(t, s, "GET", account+modern+"/versions", key.Key, "", 200, nil)
	mustWorkspaceRequest(t, s, "GET", otherAccount+modern+"/versions", admin, "", 404, nil)
	mustWorkspaceRequest(t, s, "DELETE", otherAccount+modern, admin, "", 404, nil)
	mustWorkspaceRequest(t, s, "POST", account+modern+"/previews", admin, `{"name":"pr-demo"}`, 200, nil)
	mustWorkspaceRequest(t, s, "DELETE", account+modern+"/previews/pr-demo", admin, "", 200, nil)
	mustWorkspaceRequest(t, s, "GET", account+"/workers/scripts", key.Key, "", 200, &cf)
	if len(cf.Result) != 1 || cf.Result[0].ID != "workspace-orders" {
		t.Fatalf("unexpected scripts: %+v", cf)
	}
	var zones struct{ Result []struct{ ID string } }
	mustWorkspaceRequest(t, s, "GET", cfPrefix+"/zones?name="+suffix.Domain+"&account.id="+ws.ID, key.Key, "", 200, &zones)
	if len(zones.Result) != 1 {
		t.Fatalf("unexpected Zones: %+v", zones)
	}
	workerRoute := "workspace-orders-app." + suffix.Domain + "/api/*"
	customDomain := "workspace-orders-custom." + suffix.Domain
	if wrangler := os.Getenv("KRUN_TEST_WRANGLER_JS"); wrangler != "" {
		server := httptest.NewServer(s)
		t.Cleanup(server.Close)
		dir := t.TempDir()
		config := fmt.Sprintf(`{"name":"workspace-orders","account_id":%q,"main":"index.js","compatibility_date":"2026-01-01","routes":[{"pattern":%q,"zone_name":%q},{"pattern":%q,"custom_domain":true}]}`, ws.ID, workerRoute, suffix.Domain, customDomain)
		if err := os.WriteFile(filepath.Join(dir, "wrangler.json"), []byte(config), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "index.js"), []byte("export default {fetch() {return new Response('OK')}};"), 0600); err != nil {
			t.Fatal(err)
		}
		for _, args := range [][]string{{"versions", "list", "--json"}, {"triggers", "deploy"}} {
			cmd := exec.CommandContext(ctx, "node", append([]string{wrangler}, args...)...)
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "CLOUDFLARE_API_BASE_URL="+server.URL+cfPrefix, "CLOUDFLARE_ACCOUNT_ID="+ws.ID,
				"CLOUDFLARE_API_TOKEN="+key.Key, "WRANGLER_SEND_METRICS=false", "XDG_CONFIG_HOME="+dir, "NO_PROXY=127.0.0.1", "CI=true")
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("Wrangler %v: %v\n%s", args, err, out)
			}
		}
	} else {
		mustWorkspaceRequest(t, s, "POST", account+"/workers/workers", admin, `{"name":"workspace-orders"}`, 200, nil)
		mustWorkspaceRequest(t, s, "PUT", account+"/workers/scripts/workspace-orders/routes", key.Key, fmt.Sprintf(`[{"pattern":%q,"zone_name":%q}]`, workerRoute, suffix.Domain), 200, nil)
		mustWorkspaceRequest(t, s, "PUT", account+"/workers/domains", key.Key, fmt.Sprintf(`{"hostname":%q,"service":"workspace-orders"}`, customDomain), 200, nil)
	}
	var routes struct{ Result []struct{ Pattern string } }
	mustWorkspaceRequest(t, s, "GET", cfPrefix+"/zones/"+zones.Result[0].ID+"/workers/routes", key.Key, "", 200, &routes)
	if len(routes.Result) != 1 || routes.Result[0].Pattern != workerRoute {
		t.Fatalf("route was not published to the Workspace Zone: %+v", routes)
	}
	var domains struct{ Result []struct{ Hostname string } }
	mustWorkspaceRequest(t, s, "GET", account+"/workers/domains", key.Key, "", 200, &domains)
	if len(domains.Result) != 1 || domains.Result[0].Hostname != customDomain {
		t.Fatalf("custom domain was not published to the Workspace: %+v", domains)
	}
	mustWorkspaceRequest(t, s, "GET", account+"/tokens/verify", key.Key, "", 200, nil)
	mustWorkspaceRequest(t, s, "GET", path+"/workers/"+worker.ID+"/versions", key.Key, "", 200, nil)
	mustWorkspaceRequest(t, s, "GET", otherAccount, key.Key, "", 404, nil)
	mustWorkspaceRequest(t, s, "POST", account+"/r2/buckets", admin, `{"name":"workspace-reports"}`, 200, nil)
	mustWorkspaceRequest(t, s, "GET", account+"/r2/buckets/workspace-reports", key.Key, "", 200, nil)
	mustWorkspaceRequest(t, s, "GET", otherAccount+"/r2/buckets/workspace-reports", admin, "", 404, nil)
	mustWorkspaceRequest(t, s, "GET", otherAccount+"/r2/buckets", key.Key, "", 404, nil)
	var origin struct{ Result struct{ ID string } }
	originBody := `{"name":"orders","origin":{"scheme":"postgresql","host":"orders.example.test","port":5432,"database":"orders","user":"app","password":"fixture-origin-password"}}`
	mustWorkspaceRequest(t, s, "POST", account+"/hyperdrive/configs", key.Key, originBody, 403, nil)
	var provisioner struct{ Key string }
	createPolicy := fmt.Sprintf(`{"name":"provision","expires_in":3600,"policy":{"schema_version":1,"statements":[
		{"effect":"allow","actions":["worker.create"],"resource":{"kind":"workspace","ids":[%q]}}]}}`, ws.ID)
	mustWorkspaceRequest(t, s, "POST", path+"/api-keys", admin, createPolicy, 201, &provisioner)
	mustWorkspaceRequest(t, s, "POST", account+"/hyperdrive/configs", provisioner.Key, originBody, 200, &origin)
	mustWorkspaceRequest(t, s, "GET", account+"/hyperdrive/configs/"+origin.Result.ID, key.Key, "", 200, nil)
	mustWorkspaceRequest(t, s, "GET", otherAccount+"/hyperdrive/configs/"+origin.Result.ID, admin, "", 404, nil)
	mustWorkspaceRequest(t, s, "POST", path+"/api-keys", key.Key, policy, 403, nil)
	var replacement struct {
		Key string `json:"key"`
	}
	mustWorkspaceRequest(t, s, "POST", path+"/api-keys/"+key.ID+"/rotations", admin, `{"expected_revision":1}`, 200, &replacement)
	mustWorkspaceRequest(t, s, "GET", account+"/tokens/verify", key.Key, "", 401, nil)
	mustWorkspaceRequest(t, s, "GET", account+"/tokens/verify", replacement.Key, "", 200, nil)
	mustWorkspaceRequest(t, s, "GET", account+"/tokens/permission_groups", admin, "", 200, nil)
	var cfToken struct{ Result struct{ ID, Value string } }
	payload := fmt.Sprintf(`{"name":"cf-ci","expires_on":%q,"policies":[{"effect":"allow","permission_groups":[{"id":"account-read"}],"resources":{"com.cloudflare.api.account.%s":"*"}}]}`, now().Add(2*time.Hour).UTC().Format(time.RFC3339), ws.ID)
	mustWorkspaceRequest(t, s, "POST", account+"/tokens", admin, payload, 200, &cfToken)
	mustWorkspaceRequest(t, s, "GET", account+"/tokens/verify", cfToken.Result.Value, "", 200, nil)
	mustWorkspaceRequest(t, s, "GET", account+"/tokens/"+cfToken.Result.ID, admin, "", 200, nil)
	mustWorkspaceRequest(t, s, "PUT", account+"/tokens/"+cfToken.Result.ID, admin, `{"name":"cf-ci-renamed"}`, 200, nil)
	mustWorkspaceRequest(t, s, "GET", account+"/tokens/verify", cfToken.Result.Value, "", 200, nil)
	var rolled struct{ Result struct{ ID, Value string } }
	mustWorkspaceRequest(t, s, "PUT", account+"/tokens/"+cfToken.Result.ID+"/value", admin, "", 200, &rolled)
	mustWorkspaceRequest(t, s, "GET", account+"/tokens/verify", cfToken.Result.Value, "", 401, nil)
	mustWorkspaceRequest(t, s, "GET", account+"/tokens/verify", rolled.Result.Value, "", 200, nil)
	mustWorkspaceRequest(t, s, "DELETE", account+"/tokens/"+cfToken.Result.ID, admin, "", 200, nil)
	mustWorkspaceRequest(t, s, "GET", account+"/tokens/verify", rolled.Result.Value, "", 401, nil)
}

func TestDirectoryGrantAndWorkspaceTransfer(t *testing.T) {
	s, store := testServer(t)
	const token = "krun_cli_directory"
	cfg := appconfig.ProviderConfig{Source: "local", Registration: "jit", Directory: &appconfig.DirectorySyncConfig{
		Namespace: "test-directory", Required: true,
		Organization: appconfig.DirectoryEntityConfig{IDClaim: "enterprise", NameClaim: "name", FullNameClaim: "path"},
		Workspace:    appconfig.DirectoryEntityConfig{IDClaim: "team", AutoCreate: true, AutoMembership: true},
	}}
	first := domain.ExternalIdentity{Subject: "directory-person", Directory: &domain.DirectoryClaims{
		OrganizationID: "company", OrganizationName: "Company",
		OrganizationFullName: strings.Repeat("组", 170) + "01",
		WorkspaceID:          "team", WorkspaceName: "Team",
	}}
	login := authapp.LoginInput{Provider: cfg, Identity: first, SessionToken: "directory-browser"}
	var problem *domain.APIError
	if err := s.authApplication().CommitLogin(t.Context(), login); !errors.As(err, &problem) || problem.Code != "DIRECTORY_MAPPING_REQUIRED" {
		t.Fatalf("unmapped organization with auto-create disabled returned %v", err)
	}
	cfg.Directory.Organization.AutoCreate = true
	if err := s.authApplication().CommitLogin(t.Context(), login); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(t.Context(), PartitionIAM)
	if err != nil {
		t.Fatal(err)
	}
	var user string
	for id, u := range st.Users {
		if u.Subject == first.Subject {
			user = id
		}
	}
	if user == "" {
		t.Fatal("directory user not provisioned")
	}
	insertTestSession(t, store, token, Session{User: user, CLI: true})
	var list struct{ Items []domain.Workspace }
	mustWorkspaceRequest(t, s, "GET", "/api/v1/me/workspaces", token, "", 200, &list)
	if len(list.Items) != 1 {
		t.Fatalf("unexpected directory Workspaces: %+v", list)
	}
	w := list.Items[0]
	if org := st.Organizations[w.Organization]; org.Name != "Company" || org.FullName != first.Directory.OrganizationFullName {
		t.Fatal("organization names did not survive login persistence")
	}
	workspaceGrant := st.DirectoryGrants[domain.DirectoryKey(cfg.Directory.Namespace, "workspace", w.ID, user)]
	if workspaceGrant.Role != "viewer" {
		t.Fatalf("automatic Workspace grant = %+v", workspaceGrant)
	}
	if _, granted := st.DirectoryGrants[domain.DirectoryKey(cfg.Directory.Namespace, "organization", w.Organization, user)]; granted {
		t.Fatal("creating an organization also joined the user despite auto-membership being disabled")
	}
	path := "/api/v1/orgs/" + w.Organization + "/workspaces/" + w.ID
	mustWorkspaceRequest(t, s, "GET", path, token, "", 200, nil)
	second := first
	second.Directory = &domain.DirectoryClaims{
		OrganizationID: "company", OrganizationName: "Company",
		OrganizationFullName: "New division / Company",
		WorkspaceID:          "team-2", WorkspaceName: "Team 2",
	}
	loginAgain := func(identity domain.ExternalIdentity, session string) {
		t.Helper()
		if err := s.authApplication().CommitLogin(t.Context(), authapp.LoginInput{Provider: cfg, Identity: identity, SessionToken: session}); err != nil {
			t.Fatal(err)
		}
	}
	loginAgain(second, "directory-browser-moved")
	var org domain.Organization
	mustWorkspaceRequest(t, s, "GET", "/api/v1/orgs/"+w.Organization, "krun_cli_admin", "", 200, &org)
	if org.Name != "Company" || org.FullName != second.Directory.OrganizationFullName || org.ID != w.Organization {
		t.Fatalf("path-only change did not update the mapped organization: %+v", org)
	}
	mustWorkspaceRequest(t, s, "GET", path, token, "", 404, nil)
	mustWorkspaceRequest(t, s, "GET", "/api/v1/me/workspaces", token, "", 200, &list)
	if len(list.Items) != 1 || list.Items[0].ID == w.ID {
		t.Fatalf("old directory grants survived a claim change: %+v", list)
	}
	directory := "/api/v1/system/directory-mappings"
	batch := fmt.Sprintf(`{"mappings":[{"namespace":"test-directory","kind":"workspace","external_id":"team","target_id":%q,"active":false,"revision":1},{"namespace":"test-directory","kind":"workspace","external_id":"renamed-team","target_id":%q,"active":true,"revision":0}]}`, w.ID, w.ID)
	mustWorkspaceRequest(t, s, "POST", directory+"/batch", token, batch, 403, nil)
	mustWorkspaceRequest(t, s, "POST", directory+"/batch", "krun_cli_admin", batch, 200, nil)
	mustWorkspaceRequest(t, s, "GET", directory+"?namespace=test-directory", "krun_cli_admin", "", 200, nil)
	first.Directory.WorkspaceID = "renamed-team"
	loginAgain(first, "directory-browser-renamed")
	mustWorkspaceRequest(t, s, "GET", path, token, "", 200, nil)
	mustWorkspaceRequest(t, s, "PUT", path+"/access-blocks/"+user, "krun_cli_admin", "", 204, nil)
	mustWorkspaceRequest(t, s, "GET", path, token, "", 404, nil)
	mustWorkspaceRequest(t, s, "PUT", directory, "krun_cli_admin", fmt.Sprintf(`{"namespace":"test-directory","kind":"workspace","external_id":"renamed-team","target_id":%q,"active":false,"revision":1}`, w.ID), 200, nil)
	var model Resource
	mustWorkspaceRequest(t, s, "POST", path+"/models", "krun_cli_admin", `{"name":"Movable"}`, 201, &model)
	var machine struct{ Key string }
	policy := fmt.Sprintf(`{"name":"moving","expires_in":3600,"policy":{"schema_version":1,"statements":[{"effect":"allow","actions":["workspace.read"],"resource":{"kind":"workspace","ids":[%q]}}]}}`, w.ID)
	mustWorkspaceRequest(t, s, "POST", path+"/api-keys", "krun_cli_admin", policy, 201, &machine)
	mustWorkspaceRequest(t, s, "GET", path, machine.Key, "", 200, nil)
	var plan domain.WorkspaceTransfer
	base := "/api/v1/workspace-transfers"
	mustWorkspaceRequest(t, s, "POST", base, "krun_cli_admin", fmt.Sprintf(`{"source_organization_id":%q,"target_organization_id":"org-b","workspace_id":%q}`, w.Organization, w.ID), 201, &plan)
	base += "/" + plan.ID
	move := cfPrefix + "/accounts/" + w.ID + "/move"
	const destination = `{"destination_organization_id":"org-b"}`
	mustWorkspaceRequest(t, s, "POST", move, "krun_cli_admin", destination, 409, nil)
	confirm := func(side, endpoint string, code int) {
		body := fmt.Sprintf(`{"side":%q,"plan_digest":%q,"expected_revision":%d}`, side, plan.Digest, plan.Revision)
		if code == 200 {
			mustWorkspaceRequest(t, s, "POST", base+endpoint, "krun_cli_admin", body, code, &plan)
		} else {
			mustWorkspaceRequest(t, s, "POST", base+endpoint, "krun_cli_admin", body, code, nil)
		}
	}
	confirm("", "/execute", 403)
	confirm("source", "/approvals", 200)
	confirm("target", "/approvals", 200)
	var moved struct {
		Result struct {
			Account string `json:"account_id"`
			Target  string `json:"destination_organization_id"`
		}
	}
	mustWorkspaceRequest(t, s, "POST", move, "krun_cli_admin", destination, 200, &moved)
	if moved.Result.Account != w.ID || moved.Result.Target != "org-b" {
		t.Fatalf("Cloudflare move did not preserve the Account ID and set the destination: %+v", moved)
	}
	mustWorkspaceRequest(t, s, "POST", move, "krun_cli_admin", destination, 200, nil)
	confirm("", "/execute", 200)
	mustWorkspaceRequest(t, s, "GET", path+"/models/"+model.ID, "krun_cli_admin", "", 404, nil)
	mustWorkspaceRequest(t, s, "GET", "/api/v1/orgs/org-b/workspaces/"+w.ID+"/models/"+model.ID, "krun_cli_admin", "", 200, nil)
	mustWorkspaceRequest(t, s, "GET", "/api/v1/orgs/org-b/workspaces/"+w.ID, machine.Key, "", 401, nil)
}

func TestWorkspaceMoveKeepsPublishedWorkerAndFencesOldWrites(t *testing.T) {
	s, store, _ := cfTestServer(t)
	ctx := t.Context()
	const admin = "krun_cli_admin"
	const sourceAdmin = "krun_cli_source_admin"
	const targetAdmin = "krun_cli_target_admin"
	if err := store.Update(ctx, PartitionIAM, func(st *State) error {
		for user, org := range map[string]string{"source-admin": "org-a", "target-admin": "org-b"} {
			st.Users[user] = User{ID: user, Source: "local", Subject: user, Status: "active", AuthVersion: 1}
			st.Members[memberKey(org, user)] = Member{Organization: org, User: user}
			st.Assignments[user] = Assignment{ID: user, SubjectKind: "user", SubjectID: user,
				Role: "org_admin", ScopeKind: "organization", ScopeID: org, Revision: 1}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	insertTestSession(t, store, sourceAdmin, Session{User: "source-admin", CLI: true})
	insertTestSession(t, store, targetAdmin, Session{User: "target-admin", CLI: true})
	const collection = "/api/v1/orgs/org-a/workspaces"
	var w domain.Workspace
	mustWorkspaceRequest(t, s, "POST", collection, admin, `{"name":"Running"}`, 201, &w)
	account := cfPrefix + "/accounts/" + w.ID
	mustWorkspaceRequest(t, s, "POST", account+"/workers/workers", admin, `{"name":"running-worker"}`, 200, nil)
	var worker Resource
	source := collection + "/" + w.ID + "/workers/running-worker"
	mustWorkspaceRequest(t, s, "GET", source, admin, "", 200, &worker)
	pool := s.Config.Workers.RuntimePools[0].ID
	artifact := WorkerArtifact{ID: "moving-artifact", Organization: w.ID, State: "finalized", Created: now()}
	version := WorkerVersion{ID: "moving-version", Organization: w.ID, Worker: worker.ID, Environment: "production", Artifact: artifact.ID, Created: now()}
	if err := store.Update(ctx, PartitionWorkers, func(st *State) error {
		st.Workers.Artifacts[artifact.ID] = artifact
		st.Workers.Versions[version.ID] = version
		runtime := st.Workers.Workers[worker.ID]
		env := runtime.Environments["production"]
		env.Version, env.Confirmed = version.ID, version.ID
		runtime.Environments["production"] = env
		st.Workers.Workers[worker.ID] = runtime
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	projection := func() any {
		t.Helper()
		snapshot, err := store.EdgeConfigState(ctx, []string{worker.ID})
		if err != nil {
			t.Fatal(err)
		}
		result := workerapp.RuntimeBindingsFromState(snapshot, s.Config.Workers)
		if len(result) == 0 {
			t.Fatalf("missing live Worker projection: %+v", result)
		}
		current, stored, err := store.RuntimeVersion(ctx, version.ID, pool)
		if err != nil || current.ID != version.ID || stored.ID != artifact.ID {
			t.Fatalf("version or artifact unavailable in its runtime pool: %v", err)
		}
		return result
	}
	original := projection()
	stale, err := store.WorkspaceWriteContext(ctx, w.ID, "org-a")
	if err != nil {
		t.Fatal(err)
	}
	assetCfg, assetS3 := newTestAssetS3(t)
	uploads := &workerapp.Controller{Service: s.workerApplication(nil), Config: assetCfg, S3: assetS3, PutObject: assetS3.PutObject}
	ref := workerapp.WorkerRef{Organization: "org-a", Workspace: w.ID, Worker: worker.ID}
	assetSession, err := uploads.StartAssetUpload(stale, ref, map[string]workerapp.AssetUploadFile{
		"/fixture.txt": {Hash: workerapp.AssetUploadHash("fixture.txt", []byte("fixture")), Size: 7},
	})
	if err != nil {
		t.Fatal(err)
	}
	var plan struct {
		domain.WorkspaceTransfer
		Blockers []string
	}
	const transferAPI = "/api/v1/workspace-transfers"
	if _, err := postgresTestPool(store).Exec(ctx, `INSERT INTO krun_worker_builds(build_id,org_id,worker_id,env_name,state) VALUES('in-flight',$1,$2,'production','building')`, w.ID, worker.ID); err != nil {
		t.Fatal(err)
	}
	planRequest := fmt.Sprintf(`{"workspace_id":%q,"source_organization_id":"org-a","target_organization_id":"org-b"}`, w.ID)
	mustWorkspaceRequest(t, s, "POST", transferAPI, sourceAdmin, planRequest, 201, &plan)
	if len(plan.Blockers) != 1 || plan.Blockers[0] != "WORKER_BUILD_IN_PROGRESS" {
		t.Fatalf("unexpected transfer blockers: %v", plan.Blockers)
	}
	approvalPath := transferAPI + "/" + plan.ID + "/approvals"
	sourceApproval := fmt.Sprintf(`{"side":"source","plan_digest":%q,"expected_revision":%d}`, plan.Digest, plan.Revision)
	mustWorkspaceRequest(t, s, "POST", approvalPath, targetAdmin, sourceApproval, 403, nil)
	mustWorkspaceRequest(t, s, "POST", approvalPath, sourceAdmin, sourceApproval, 200, &plan)
	targetApproval := fmt.Sprintf(`{"side":"target","plan_digest":%q,"expected_revision":%d}`, plan.Digest, plan.Revision)
	mustWorkspaceRequest(t, s, "POST", approvalPath, sourceAdmin, targetApproval, 403, nil)
	mustWorkspaceRequest(t, s, "POST", approvalPath, targetAdmin, targetApproval, 200, &plan)
	const destination = `{"destination_organization_id":"org-b"}`
	mustWorkspaceRequest(t, s, "POST", account+"/move", targetAdmin, destination, 409, nil)
	if _, err := postgresTestPool(store).Exec(ctx, `UPDATE krun_worker_builds SET state='succeeded' WHERE build_id='in-flight'`); err != nil {
		t.Fatal(err)
	}
	mustWorkspaceRequest(t, s, "POST", account+"/move", targetAdmin, destination, 200, nil)
	mustWorkspaceRequest(t, s, "GET", account, sourceAdmin, "", 404, nil)
	mustWorkspaceRequest(t, s, "GET", account, targetAdmin, "", 200, nil)
	mustWorkspaceRequest(t, s, "GET", source, admin, "", 404, nil)
	mustWorkspaceRequest(t, s, "GET", "/api/v1/orgs/org-b/workspaces/"+w.ID+"/workers/running-worker/versions/"+version.ID, admin, "", 200, nil)
	if current := projection(); !reflect.DeepEqual(original, current) {
		t.Fatal("the serving projection changed with ownership")
	}
	err = store.Update(stale, PartitionWorkers, func(*State) error { return nil })
	if !isProblem(err, "WORKSPACE_OWNERSHIP_CHANGED") {
		t.Fatalf("stale Worker transaction was not fenced: %v", err)
	}
	if _, err := uploads.CompleteAssetUpload(ctx, w.ID, assetSession.Token); !isProblem(err, "ASSET_UPLOAD_EXPIRED") {
		t.Fatalf("staging token from the previous owner survived transfer: %v", err)
	}
}
