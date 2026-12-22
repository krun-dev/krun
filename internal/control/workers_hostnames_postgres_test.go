package control

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/krun-dev/krun/internal/adapters/kubernetes"
	kruncli "github.com/krun-dev/krun/internal/cli"
	appconfig "github.com/krun-dev/krun/internal/config"
	"github.com/krun-dev/krun/internal/domain"
	workerapp "github.com/krun-dev/krun/internal/workers"
)

func addTypedHostnameSuffixes(cfg *appconfig.WorkersConfig) (application, custom appconfig.WorkerDomain) {
	defaultSuffix := cfg.Domains[0]
	application = appconfig.WorkerDomain{
		ID: "apps", Domain: "apps.test", Types: []appconfig.WorkerDomainType{appconfig.WorkerDomainApplication},
		Access: defaultSuffix.Access, Gateway: defaultSuffix.Gateway, Labels: defaultSuffix.Labels,
	}
	custom = appconfig.WorkerDomain{
		ID: "custom", Domain: "custom.test", Types: []appconfig.WorkerDomainType{appconfig.WorkerDomainCustom},
		Access: defaultSuffix.Access, Gateway: defaultSuffix.Gateway, Labels: defaultSuffix.Labels,
	}
	cfg.Domains = append(cfg.Domains, application, custom)
	return application, custom
}

func TestManagedHostnameOwnershipAndRuntimeProjection(t *testing.T) {
	s, store, worker := workerTestServer(t)
	ctx := t.Context()
	cfg := s.Config.Workers
	suffix, _ := addTypedHostnameSuffixes(cfg)
	cfg.Domains[1].ReservedHosts = []string{"reserved." + suffix.Domain}
	host := "shop." + suffix.Domain
	secondWorker := "svc-api"
	err := store.Update(ctx, PartitionAll, func(st *State) error {
		st.Resources[secondWorker] = Resource{ID: secondWorker, Organization: "org-a", Workspace: workerTestWS, Kind: "worker", Locator: "orders", Name: "Orders", Revision: 1}
		s.worker(st, Target{ID: secondWorker, Organization: "org-a", Workspace: workerTestWS})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	base := "/api/v1/orgs/org-a/workspaces/" + workerTestWS + "/domains"
	admin := "krun_cli_admin"
	payload := fmt.Sprintf(`{"suffix_id":%q,"label":"Shop","routes":[
		{"match":"prefix","path":"/","worker_id":"svc-a","enabled":true},
		{"match":"prefix","path":"/api/","worker_id":"orders","enabled":true},
		{"match":"exact","path":"/api","worker_id":"svc-a","enabled":true}
	]}`, suffix.ID)
	do := func(method, path, token, body string, status int, code string) string {
		t.Helper()
		res := request(s, method, path, token, body)
		if res.Code != status || (code != "" && !strings.Contains(res.Body.String(), code)) {
			t.Fatalf("%s %s: expected %d %s, got %d %s", method, path, status, code, res.Code, res.Body.String())
		}
		return res.Body.String()
	}

	do(http.MethodPost, base, "krun_cli_viewer", payload, 403, "PERMISSION_DENIED")
	do(http.MethodPost, base, admin, strings.Replace(payload, "Shop", "reserved", 1), 409, "HOSTNAME_UNAVAILABLE")
	do(http.MethodPost, base, admin, strings.Replace(payload, "Shop", "a.b", 1), 422, "HOSTNAME_INVALID")
	do(http.MethodPost, base, admin, strings.Replace(payload, "Shop", "K", 1), 422, "HOSTNAME_INVALID")
	do(http.MethodPost, base, admin, strings.Replace(payload, "orders", "svc-b", 1), 422, "HOSTNAME_TARGET_INVALID")
	do(http.MethodPost, base, admin, strings.Replace(payload, `"match":"exact"`, `"match":"prefix"`, 1), 409, "HOSTNAME_ROUTE_CONFLICT")
	do(http.MethodPost, base, admin, payload, 201, host)
	do(http.MethodPost, "/api/v1/orgs/org-b/worker-hostnames", admin, fmt.Sprintf(`{"suffix_id":%q,"label":"SHOP"}`, suffix.ID), 409, "HOSTNAME_UNAVAILABLE")
	bindings := do(http.MethodGet, worker+"/hostnames", "krun_cli_viewer", "", 200, host)
	if strings.Contains(bindings, secondWorker) {
		t.Fatalf("Worker-level bindings disclosed another target: %s", bindings)
	}
	var recorded int
	if err := postgresTestPool(store).QueryRow(ctx, `SELECT count(*) FROM krun_audits
		WHERE action='workers.hostnames.claim' AND resource=$1 AND organization_id='org-a'`, host).Scan(&recorded); err != nil || recorded != 1 {
		t.Fatalf("claim audit is missing from the organization: count=%d err=%v", recorded, err)
	}
	do(http.MethodPut, base+"/"+host, admin, `{"expected_revision":2,"routes":[]}`, 409, "REVISION_CONFLICT")

	controller := &workerapp.Controller{Config: cfg, Service: s.workerApplication(nil)}
	publish := func() {
		t.Helper()
		if _, err := controller.PublishRuntimeResources(ctx); err != nil {
			t.Fatal(err)
		}
	}
	publish()
	pool, err := cfg.DomainRuntimePool(suffix.ID)
	if err != nil {
		t.Fatal(err)
	}
	routeSet := func() []domain.EdgeConfigRoute {
		t.Helper()
		_, projection, err := s.runtimeApplication().OverrideRoute(ctx, host, pool.ID)
		if err != nil {
			t.Fatal(err)
		}
		return projection.Routes
	}
	initial := routeSet()
	if len(initial) != 3 || initial[0].Match != "exact" || initial[2].Path != "/api" || initial[2].Worker != secondWorker {
		t.Fatalf("incorrect shared route set: %+v", initial)
	}

	// Modify one target's environment without touching the other Worker. The
	// config delta must still retain the unrelated routes on the shared host.
	if _, err := postgresTestPool(store).Exec(ctx, `UPDATE krun_worker_environments
		SET enabled=false WHERE worker_id=$1 AND env_name='production'`, secondWorker); err != nil {
		t.Fatal(err)
	}
	publish()
	after := routeSet()
	if len(after) != 3 || after[2].Enabled || !after[0].Enabled || !after[1].Enabled {
		t.Fatalf("incorrect rules after target update: %+v", after)
	}
	do(http.MethodDelete, base+"/"+host+"?revision=1", admin, "", 204, "")
	publish()
	_, _, err = s.runtimeApplication().OverrideRoute(ctx, host, pool.ID)
	var apiErr *domain.APIError
	if !errors.As(err, &apiErr) || apiErr.Kind != domain.ErrorNotFound {
		t.Fatalf("retired Host still in projection: %v", err)
	}
	do(http.MethodPost, base, admin, payload, 409, "HOSTNAME_UNAVAILABLE")
}

func TestWorkerApplicationRoutesShareTableAndAuthorization(t *testing.T) {
	s, store, worker := workerTestServer(t)
	cfg := s.Config.Workers
	suffix, customSuffix := addTypedHostnameSuffixes(cfg)
	cfg.ManagedOrigins = []appconfig.ManagedOrigin{
		{Host: "site.origin.example.com", Kind: "static", Service: "site", Port: 80, Organizations: []string{workerTestWS}, Suffixes: []string{suffix.ID}},
	}
	if err := store.Update(t.Context(), PartitionAll, func(st *State) error {
		st.Resources["svc-other"] = Resource{ID: "svc-other", Organization: "org-a", Workspace: workerTestWS, Kind: "worker", Locator: "other", Name: "Other Worker", Revision: 1}
		s.worker(st, Target{ID: "svc-other", Organization: "org-a", Workspace: workerTestWS})
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	const admin = "krun_cli_admin"
	const catalog = "/api/v1/orgs/org-a/workspaces/" + workerTestWS + "/domains"
	host := "shared." + suffix.Domain
	scoped := worker + "/hostnames/" + host + "/routes"
	do := func(method, path, token, body string, status int, code string) []byte {
		t.Helper()
		res := request(s, method, path, token, body)
		if res.Code != status || (code != "" && !strings.Contains(res.Body.String(), code)) {
			t.Fatalf("%s %s: expected %d %s, got %d %s", method, path, status, code, res.Code, res.Body.String())
		}
		return res.Body.Bytes()
	}
	do("POST", catalog, admin, fmt.Sprintf(`{"suffix_id":%q,"label":"shared","routes":[
		{"match":"prefix","path":"/","origin":"site.origin.example.com","enabled":true},
		{"match":"prefix","path":"/admin","worker_id":"svc-other","enabled":true}
	]}`, suffix.ID), 201, host)
	do("POST", "/api/v1/orgs/org-b/domains", admin, fmt.Sprintf(`{"suffix_id":%q,"label":"other-org"}`, suffix.ID), 201, "")
	do("POST", worker+"/hostnames", admin, fmt.Sprintf(`{"suffix_id":%q,"label":"standalone"}`, customSuffix.ID), 201, "")

	keyFor := func(orgActions, workerActions string) string {
		t.Helper()
		raw := do("POST", "/api/v1/orgs/org-a/workspaces/"+workerTestWS+"/api-keys", admin, fmt.Sprintf(`{
			"name":"route-scope", "expires_in":3600, "policy":{"schema_version":1,"statements":[
				{"effect":"allow","actions":%s,"resource":{"kind":"workspace","ids":["`+workerTestWS+`"]},"conditions":{}},
				{"effect":"allow","actions":%s,"resource":{"kind":"worker","ids":["svc-a"]}}
			]}}`, orgActions, workerActions), 201, "")
		var out struct{ Key string }
		if err := json.Unmarshal(raw, &out); err != nil || out.Key == "" {
			t.Fatal("invalid API key creation result", err)
		}
		return out.Key
	}
	editor := keyFor(`["worker.hostname.read","worker.hostname.manage"]`, `["worker.read","worker.update"]`)
	withoutWorkerWrite := keyFor(`["worker.hostname.read","worker.hostname.manage"]`, `["worker.read"]`)
	withoutOrgWrite := keyFor(`["worker.hostname.read"]`, `["worker.read","worker.update"]`)
	selection := do("GET", worker+"/hostnames", editor, "", 200, "")
	var choices struct {
		Hosts []domain.ManagedHostnameOption `json:"application_hosts"`
	}
	if err := json.Unmarshal(selection, &choices); err != nil || len(choices.Hosts) != 1 ||
		choices.Hosts[0] != (domain.ManagedHostnameOption{Host: host, Revision: 1}) ||
		strings.Contains(string(selection), "svc-other") || strings.Contains(string(selection), "site.origin.example.com") {
		t.Fatalf("unexpected Worker catalog: %s (%v)", selection, err)
	}

	add := `{"expected_revision":1,"routes":[{"match":"prefix","path":"/api/","enabled":true}]}`
	do("PUT", scoped, withoutWorkerWrite, add, 403, "PERMISSION_DENIED")
	do("PUT", scoped, withoutOrgWrite, add, 403, "PERMISSION_DENIED")
	do("PUT", scoped, editor, strings.Replace(add, "/api/", "/admin/", 1), 409, "HOSTNAME_ROUTE_CONFLICT")
	do("PUT", scoped, editor, strings.Replace(add, "/api/", "/", 1), 409, "HOSTNAME_ROUTE_CONFLICT")
	do("PUT", scoped, editor, strings.Replace(add, `"enabled":true`, `"worker_id":"svc-other","enabled":true`, 1), 422, "HOSTNAME_TARGET_INVALID")
	do("PUT", worker+"/hostnames/other-org."+suffix.Domain+"/routes", editor, add, 404, "")
	do("PUT", worker+"/hostnames/standalone."+customSuffix.Domain+"/routes", editor, add, 404, "")
	added := do("PUT", scoped, editor, add, 200, "")
	var item domain.ManagedHostname
	if err := json.Unmarshal(added, &item); err != nil || item.Revision != 2 || len(item.Routes) != 1 ||
		item.Routes[0].Worker != "svc-a" || item.Routes[0].Path != "/api" {
		t.Fatalf("unexpected scoped route write: %s (%v)", added, err)
	}
	do("PUT", scoped, editor, add, 409, "REVISION_CONFLICT")
	do("PUT", catalog+"/"+host, editor, `{"expected_revision":2,"routes":[]}`, 403, "PERMISSION_DENIED")
	do("PUT", scoped, editor, `{"expected_revision":2,"routes":[{"match":"exact","path":"/orders","enabled":false}]}`, 200, "")
	full, err := store.ManagedHostname(t.Context(), workerTestWS, host)
	if err != nil || full.Revision != 3 || len(full.Routes) != 3 ||
		full.Routes[0].Path != "/orders" || full.Routes[0].Enabled ||
		full.Routes[1].Origin != "site.origin.example.com" || full.Routes[2].Worker != "svc-other" {
		t.Fatalf("route table after scoped edit: %+v (%v)", full, err)
	}
	do("PUT", scoped, editor, `{"expected_revision":3,"routes":[]}`, 200, "")
	full, err = store.ManagedHostname(t.Context(), workerTestWS, host)
	if err != nil || full.Revision != 4 || len(full.Routes) != 2 || !full.GatewayManaged {
		t.Fatalf("route table after scoped removal: %+v (%v)", full, err)
	}
}

func TestCLIManagedHostnameWorkflow(t *testing.T) {
	s, _, _ := workerTestServer(t)
	suffix, customSuffix := addTypedHostnameSuffixes(s.Config.Workers)
	server := httptest.NewServer(s)
	defer server.Close()
	t.Setenv("KRUN_ENDPOINT", server.URL)
	t.Setenv("KRUN_TOKEN", "krun_cli_admin")
	dir := t.TempDir()
	routes := filepath.Join(dir, "routes.json")
	if err := os.WriteFile(routes, []byte(`[{"match":"prefix","path":"/api","worker_id":"svc-a","enabled":true}]`), 0600); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) string {
		t.Helper()
		var out, diagnostics bytes.Buffer
		flags := append([]string{"--no-update-check", "--profile", filepath.Join(dir, "profile.yaml")}, args...)
		flags = append(flags, "--org", "org-a", "--workspace", workerTestWS)
		if err := kruncli.Run(t.Context(), flags, strings.NewReader(""), &out, &diagnostics); err != nil {
			t.Fatalf("krun %v: %v (%s)", args, err, diagnostics.String())
		}
		return out.String()
	}

	var claimed domain.ManagedHostname
	raw := run("domains", "claim", "--suffix", suffix.ID, "--label", "cli", "--routes", routes)
	if err := json.Unmarshal([]byte(raw), &claimed); err != nil || claimed.Host != "cli."+suffix.Domain || claimed.Revision != 1 {
		t.Fatalf("CLI claim result %q: %v", raw, err)
	}
	if out := run("domains", "list", "--worker", "svc-a"); !strings.Contains(out, claimed.Host) || !strings.Contains(out, "/api") {
		t.Fatalf("CLI Worker bindings did not include the new route: %s", out)
	}
	raw = run("domains", "set", "--host", claimed.Host, "--revision", "1", "--routes", routes)
	var updated domain.ManagedHostname
	if err := json.Unmarshal([]byte(raw), &updated); err != nil || updated.Revision != 2 {
		t.Fatalf("CLI update result %q: %v", raw, err)
	}
	if err := os.WriteFile(routes, []byte(`[{"match":"exact","path":"/orders","enabled":true}]`), 0600); err != nil {
		t.Fatal(err)
	}
	raw = run("domains", "set", "--worker", "svc-a", "--host", claimed.Host, "--revision", "2", "--routes", routes)
	if err := json.Unmarshal([]byte(raw), &updated); err != nil || updated.Revision != 3 ||
		len(updated.Routes) != 1 || updated.Routes[0].Path != "/orders" {
		t.Fatalf("CLI Worker route update result %q: %v", raw, err)
	}
	run("domains", "retire", "--host", claimed.Host, "--revision", "3")
	if out := run("domains", "list"); strings.Contains(out, claimed.Host) {
		t.Fatalf("CLI still lists a retired hostname: %s", out)
	}
	attached := run("workers", "custom-domains", "attach", "--worker", "svc-a", "--suffix", customSuffix.ID, "--label", "cli")
	var custom domain.ManagedHostname
	if err := json.Unmarshal([]byte(attached), &custom); err != nil || custom.Type != string(appconfig.WorkerDomainCustom) ||
		custom.Host != "cli."+customSuffix.Domain || len(custom.Routes) != 1 || !custom.Routes[0].CustomDomain || !custom.Routes[0].PreviewsEnabled {
		t.Fatalf("CLI custom domain result %q: %v", attached, err)
	}
	if out := run("domains", "list"); strings.Contains(out, custom.Host) {
		t.Fatalf("custom domain leaked into application catalog: %s", out)
	}
	run("workers", "custom-domains", "detach", "--worker", "svc-a", "--host", custom.Host, "--revision", "1")
	if out := run("workers", "custom-domains", "list", "--worker", "svc-a"); strings.Contains(out, custom.Host) {
		t.Fatalf("detached custom domain still appears on Worker: %s", out)
	}

	server.Close()
	s.Config.Workers.CustomDomainPreviewMode = appconfig.PreviewDisabled
	server = httptest.NewServer(s)
	defer server.Close()
	t.Setenv("KRUN_ENDPOINT", server.URL)
	raw = run("workers", "custom-domains", "attach", "--worker", "svc-a", "--suffix", customSuffix.ID, "--label", "plain")
	var plain domain.ManagedHostname
	if err := json.Unmarshal([]byte(raw), &plain); err != nil || len(plain.Routes) != 1 || !plain.Routes[0].Enabled || plain.Routes[0].PreviewsEnabled {
		t.Fatalf("expected a production-only custom domain: %s", raw)
	}
}

func TestCloudflareHostnameAPIsShareOrganizationRoutes(t *testing.T) {
	s, store, _ := workerTestServer(t)
	cfg := s.Config.Workers
	suffix, customSuffix := addTypedHostnameSuffixes(cfg)
	host := "shop." + suffix.Domain
	cfg.ManagedOrigins = []appconfig.ManagedOrigin{
		{Host: "shop-static.origin.example.com", Kind: "static", Service: "storefront", Port: 80, Organizations: []string{workerTestWS}, Suffixes: []string{suffix.ID}},
		{Host: "legacy.origin.example.com", Kind: "http", Service: "legacy", Port: 8080, Organizations: []string{workerTestWS}, Suffixes: []string{suffix.ID}},
	}
	if _, err := postgresTestPool(store).Exec(t.Context(), `UPDATE krun_resources SET locator='storefront' WHERE resource_id='svc-a'`); err != nil {
		t.Fatal(err)
	}

	cloud := cfPrefix
	native := "/api/v1/orgs/org-a/workspaces/" + workerTestWS + "/domains"
	account := cloud + "/accounts/" + workerTestWS
	script := account + "/workers/scripts/storefront"
	admin := "krun_cli_admin"
	do := func(method, path, token, body string, status int) []byte {
		t.Helper()
		res := request(s, method, path, token, body)
		if res.Code != status {
			t.Fatalf("%s %s: want %d, got %d: %s", method, path, status, res.Code, res.Body.String())
		}
		return res.Body.Bytes()
	}
	var zones struct {
		Result []struct{ ID, Name string }
	}
	raw := do(http.MethodGet, cloud+"/zones?name="+suffix.Domain+"&account.id="+workerTestWS, admin, "", 200)
	if err := json.Unmarshal(raw, &zones); err != nil || len(zones.Result) != 1 || zones.Result[0].Name != suffix.Domain {
		t.Fatalf("zone discovery: %s (%v)", raw, err)
	}
	zone := cloud + "/zones/" + zones.Result[0].ID
	pattern := host + "/api/*"
	route := fmt.Sprintf(`{"pattern":%q,"script":"storefront"}`, pattern)
	raw = do(http.MethodPost, zone+"/workers/routes", admin, route, 200)
	var created struct{ Result struct{ ID, Pattern string } }
	if err := json.Unmarshal(raw, &created); err != nil || created.Result.ID == "" || created.Result.Pattern != pattern {
		t.Fatalf("route result: %s (%v)", raw, err)
	}
	do(http.MethodGet, zone+"/workers/routes/"+created.Result.ID, admin, "", 200)
	do(http.MethodPut, script+"/routes", admin, fmt.Sprintf(`[{"pattern":%q,"zone_name":%q}]`, pattern, suffix.Domain), 200)

	origins := zone + "/rulesets/phases/http_request_origin/entrypoint"
	expression := "http.host eq " + fmt.Sprintf("%q", host)
	payload := fmt.Sprintf(`{"rules":[
		{"action":"route","expression":%q,"action_parameters":{"origin":{"host":"shop-static.origin.example.com"}}},
		{"action":"route","expression":%q,"enabled":false,"action_parameters":{"origin":{"host":"legacy.origin.example.com","port":8080}}}
	]}`, expression, expression+` and (http.request.uri.path eq "/legacy" or starts_with(http.request.uri.path, "/legacy/"))`)
	do(http.MethodPut, origins, admin, payload, 200)
	item, err := store.ManagedHostname(t.Context(), workerTestWS, host)
	if err != nil || !item.GatewayManaged || len(item.Routes) != 3 {
		t.Fatalf("mixed routes: %+v (%v)", item, err)
	}
	raw = do(http.MethodGet, native, admin, "", 200)
	for _, expected := range []string{host, "shop-static.origin.example.com", "/api", "/legacy"} {
		if !strings.Contains(string(raw), expected) {
			t.Fatalf("organization domain list omitted %q: %s", expected, raw)
		}
	}

	custom := "worker." + customSuffix.Domain
	do(http.MethodPut, account+"/workers/domains", admin, fmt.Sprintf(`{"hostname":%q,"service":"storefront"}`, host), 422)
	do(http.MethodPut, script+"/routes", admin, fmt.Sprintf(`[{"pattern":%q}]`, custom+"/api/*"), 422)
	do(http.MethodPut, script+"/routes", admin, fmt.Sprintf(`[{"pattern":%q}]`, "test."+cfg.Domains[0].Domain+"/*"), 422)
	do(http.MethodPost, script+"/domains/changeset?replace_state=true", admin, fmt.Sprintf(`[{"hostname":%q}]`, custom), 200)
	do(http.MethodPut, script+"/domains/records", admin, fmt.Sprintf(`{"override_scope":true,"origins":[{"hostname":%q}]}`, custom), 200)
	raw = do(http.MethodGet, account+"/workers/domains?hostname="+custom, admin, "", 200)
	var records struct {
		Result []struct{ ID, Hostname string }
	}
	if err = json.Unmarshal(raw, &records); err != nil || len(records.Result) != 1 || records.Result[0].Hostname != custom {
		t.Fatalf("custom domain result: %s (%v)", raw, err)
	}
	do(http.MethodDelete, account+"/workers/domains/"+records.Result[0].ID, admin, "", 200)
	do(http.MethodDelete, zone+"/workers/routes/"+created.Result.ID, admin, "", 200)
	do(http.MethodPut, origins, admin, strings.Replace(payload, "legacy.origin.example.com", "private.other.example.com", 1), 422)
	item, err = store.ManagedHostname(t.Context(), workerTestWS, host)
	if err != nil || len(item.Routes) != 2 {
		t.Fatalf("a rejected ruleset update changed the remaining routes: %+v (%v)", item, err)
	}
}

// Opt in with the Wrangler version installed by workers/builder. This talks to
// a real HTTP server using the same unmodified CLI that users run in CI.
func TestOfficialWranglerHostnameTriggers(t *testing.T) {
	binary := os.Getenv("KRUN_TEST_WRANGLER")
	if binary == "" {
		t.Skip("set KRUN_TEST_WRANGLER to the absolute path of the Wrangler CLI")
	}
	s, store, worker := workerTestServer(t)
	network := s.Config.Workers
	network.Domains[0].Types = append(network.Domains[0].Types, appconfig.WorkerDomainCustom, appconfig.WorkerDomainApplication)
	network.Domains[0].ReservedHosts = append(network.Domains[0].ReservedHosts, "w-generated."+network.Domains[0].Domain)
	suffix := network.Domains[0]
	host := "wrangler-app." + suffix.Domain
	custom := "wrangler-custom." + suffix.Domain
	previewOnly := "wrangler-preview." + suffix.Domain
	if _, err := postgresTestPool(store).Exec(t.Context(), `
		UPDATE krun_resources SET locator='storefront' WHERE resource_id='svc-a';
	`); err != nil {
		t.Fatal(err)
	}

	server := httptest.NewServer(s)
	defer server.Close()
	dir := t.TempDir()
	cfg := fmt.Sprintf(`{
		"name":"storefront", "account_id":%q, "main":"index.js", "compatibility_date":"2026-09-28", "preview_urls":false,
		"routes":[{"pattern":%q,"zone_name":%q},{"pattern":%q,"custom_domain":true},
			{"pattern":%q,"custom_domain":true,"previews_enabled":true,"enabled":false}]
	}`, workerTestWS, host+"/api/*", suffix.Domain, custom, previewOnly)
	if err := os.WriteFile(filepath.Join(dir, "wrangler.jsonc"), []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	source := "export default {\n  fetch() {\n    return new Response('ok');\n  },\n};\n"
	if err := os.WriteFile(filepath.Join(dir, "index.js"), []byte(source), 0600); err != nil {
		t.Fatal(err)
	}

	deployTriggers := func() {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), binary, "triggers", "deploy", "--config", "wrangler.jsonc")
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"CLOUDFLARE_API_BASE_URL="+server.URL+cfPrefix,
			"CLOUDFLARE_API_TOKEN=krun_cli_admin",
			"WRANGLER_SEND_METRICS=false",
			"WRANGLER_LOG_PATH="+filepath.Join(dir, "wrangler.log"),
			"CI=true",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("Wrangler triggers deploy: %v\n%s", err, out)
		}
	}
	deployTriggers()
	deployTriggers()
	item, err := store.ManagedHostname(t.Context(), workerTestWS, host)
	if err != nil || item.Type != string(appconfig.WorkerDomainApplication) || item.SuffixID != suffix.ID || len(item.Routes) != 1 || item.Routes[0].Path != "/api" {
		t.Fatalf("Wrangler did not publish the application route: %+v (%v)", item, err)
	}
	item, err = store.ManagedHostname(t.Context(), workerTestWS, custom)
	if err != nil || item.Type != string(appconfig.WorkerDomainCustom) || item.SuffixID != suffix.ID || len(item.Routes) != 1 || !item.Routes[0].CustomDomain || !item.Routes[0].PreviewsEnabled {
		t.Fatalf("Wrangler did not publish the standalone Custom Domain: %+v (%v)", item, err)
	}
	for _, tc := range []struct{ method, path, body string }{
		{"PUT", cfPrefix + "/accounts/" + workerTestWS + "/workers/scripts/storefront/routes", fmt.Sprintf(`[{"pattern":%q,"zone_name":%q}]`, custom+"/api/*", suffix.Domain)},
		{"PUT", cfPrefix + "/accounts/" + workerTestWS + "/workers/domains", fmt.Sprintf(`{"hostname":%q,"service":"storefront"}`, host)},
		{"POST", "/api/v1/orgs/org-a/workspaces/" + workerTestWS + "/domains", fmt.Sprintf(`{"suffix_id":%q,"label":"wrangler-custom"}`, suffix.ID)},
		{"POST", "/api/v1/orgs/org-a/workspaces/" + workerTestWS + "/domains", fmt.Sprintf(`{"suffix_id":%q,"label":"w-generated"}`, suffix.ID)},
	} {
		resp := request(s, tc.method, tc.path, "krun_cli_admin", tc.body)
		if resp.Code != 409 {
			t.Fatalf("%s %s: expected hostname conflict, got %d %s", tc.method, tc.path, resp.Code, resp.Body.String())
		}
	}
	resp := request(s, "GET", cfPrefix+"/accounts/"+workerTestWS+"/workers/scripts/storefront/subdomain", "krun_cli_admin", "")
	if resp.Code != 200 || !strings.Contains(resp.Body.String(), `"enabled":false,"previews_enabled":false`) {
		t.Fatalf("Wrangler's defaults did not persist: %d %s", resp.Code, resp.Body.String())
	}
	previewAPI := cfPrefix + "/accounts/" + workerTestWS + "/workers/workers/storefront/previews"
	resp = request(s, "POST", previewAPI, "krun_cli_admin", `{"name":"pr-123"}`)
	var result struct {
		Result struct{ URLs []string }
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &result); resp.Code != 200 || err != nil ||
		len(result.Result.URLs) != 2 || !strings.HasSuffix(result.Result.URLs[0], "pr-123."+custom) ||
		!strings.HasSuffix(result.Result.URLs[1], "pr-123."+previewOnly) {
		t.Fatalf("preview-only API response: %d %s (%v)", resp.Code, resp.Body.String(), err)
	}
	state, err := store.EdgeConfigState(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	projection := workerapp.RuntimeBindingsFromState(state, s.Config.Workers)
	want := map[string]string{
		host: "production", custom: "production",
		"pr-123." + custom: "pr-123", "pr-123." + previewOnly: "pr-123",
		"fix-demo." + custom: "fix-demo", "fix-demo." + previewOnly: "fix-demo",
	}
	for _, route := range projection {
		if route.Worker != "svc-a" {
			continue
		}
		if want[route.Host] != route.Environment || !route.Enabled {
			t.Fatalf("unexpected route: %+v", route)
		}
		delete(want, route.Host)
	}
	if len(want) != 0 {
		t.Fatalf("missing routes: %v", want)
	}

	item, err = store.ManagedHostname(t.Context(), workerTestWS, host)
	if err != nil {
		t.Fatal(err)
	}
	scoped := worker + "/hostnames/" + host + "/routes"
	edit := fmt.Sprintf(`{"expected_revision":%d,"routes":[
		{"match":"prefix","path":"/api","enabled":true},
		{"match":"exact","path":"/console-route","enabled":true}
	]}`, item.Revision)
	resp = request(s, "PUT", scoped, "krun_cli_admin", edit)
	if resp.Code != 200 {
		t.Fatalf("edit a Wrangler-managed hostname from the Worker page API: %d %s", resp.Code, resp.Body.String())
	}
	var scopedView domain.ManagedHostname
	if err := json.Unmarshal(resp.Body.Bytes(), &scopedView); err != nil || len(scopedView.Routes) != 2 ||
		scopedView.Routes[0].WorkerLocator != "storefront" || scopedView.Routes[1].WorkerLocator != "storefront" {
		t.Fatalf("Worker route response lost its locator: %s (%v)", resp.Body.String(), err)
	}
	cfg = strings.Replace(cfg, host+"/api/*", host+"/api-v2/*", 1)
	if err := os.WriteFile(filepath.Join(dir, "wrangler.jsonc"), []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	deployTriggers()
	item, err = store.ManagedHostname(t.Context(), workerTestWS, host)
	if err != nil || len(item.Routes) != 2 || item.Routes[0].Path != "/console-route" ||
		item.Routes[1].Path != "/api-v2" || item.Routes[1].CFPattern != host+"/api-v2/*" {
		t.Fatalf("Wrangler did not update the shared table without removing the console route: %+v (%v)", item, err)
	}
	resp = request(s, "GET", worker+"/hostnames", "krun_cli_admin", "")
	if resp.Code != 200 || !strings.Contains(resp.Body.String(), "/api-v2") || !strings.Contains(resp.Body.String(), "/console-route") {
		t.Fatalf("Worker page API did not show routes from both sources: %d %s", resp.Code, resp.Body.String())
	}

	// Even explicit Wrangler flags cannot override the platform policy.
	server.Close()
	network.CustomDomainPreviewMode = appconfig.PreviewFlat
	server = httptest.NewServer(s)
	defer server.Close()
	deployTriggers()
	resp = request(s, "POST", previewAPI, "krun_cli_admin", `{"name":"pr-flat"}`)
	result.Result.URLs = nil
	if err := json.Unmarshal(resp.Body.Bytes(), &result); resp.Code != 200 || err != nil || len(result.Result.URLs) != 2 || !strings.HasSuffix(result.Result.URLs[0], "pr-flat--"+custom) || !strings.HasSuffix(result.Result.URLs[1], "pr-flat--"+previewOnly) {
		t.Fatalf("flat Wrangler preview response: %d %s", resp.Code, resp.Body.String())
	}
	server.Close()
	network.CustomDomainPreviewMode = appconfig.PreviewDisabled
	server = httptest.NewServer(s)
	defer server.Close()
	deployTriggers()
	resp = request(s, "GET", cfPrefix+"/accounts/"+workerTestWS+"/workers/domains", "krun_cli_admin", "")
	if resp.Code != 200 || !strings.Contains(resp.Body.String(), previewOnly) || strings.Contains(resp.Body.String(), `"previews_enabled":true`) {
		t.Fatalf("custom previews still advertised: %d %s", resp.Code, resp.Body.String())
	}
	for _, route := range workerapp.RuntimeBindingsFromState(state, network) {
		if strings.HasSuffix(route.Host, "."+custom) || strings.HasSuffix(route.Host, "."+previewOnly) || route.Host == previewOnly {
			t.Fatalf("custom preview route survived policy: %+v", route)
		}
	}
}

func TestCustomDomainPreviewPolicy(t *testing.T) {
	s, store, base := workerTestServer(t)
	cfg := s.Config.Workers
	_, suffix := addTypedHostnameSuffixes(cfg)
	admin := "krun_cli_admin"
	host := "demo." + suffix.Domain
	ctx := t.Context()
	resp := request(s, "POST", base+"/hostnames", admin, `{"suffix_id":"custom","label":"demo"}`)
	if resp.Code != 201 {
		t.Fatalf("attach: %d %s", resp.Code, resp.Body.String())
	}
	controller := &workerapp.Controller{Config: cfg, Service: &workerapp.Service{Store: store}, Replica: "policy-test"}
	// Toggle the policy without updating the hostname or publishing a new version.
	for _, mode := range []string{appconfig.PreviewSubdomain, appconfig.PreviewFlat, appconfig.PreviewDisabled, appconfig.PreviewSubdomain} {
		cfg.CustomDomainPreviewMode = mode
		enabled := mode != appconfig.PreviewDisabled
		if err := workerapp.EnsureWorkerConfigCatalogue(ctx, store, cfg); err != nil {
			t.Fatal(err)
		}
		if n, err := controller.PublishRuntimeResources(ctx); err != nil || n == 0 {
			t.Fatalf("expected catalogue refresh: %d %v", n, err)
		}
		for _, prefix := range []string{"fix-demo.", "fix-demo--", ""} {
			var present bool
			want := prefix == "" || prefix == "fix-demo." && mode == appconfig.PreviewSubdomain || prefix == "fix-demo--" && mode == appconfig.PreviewFlat
			if err := postgresTestPool(store).QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM worker_runtime_bindings WHERE host=$1)`, prefix+host).Scan(&present); err != nil || present != want {
				t.Fatalf("%s %s present=%v want=%v err=%v", mode, prefix+host, present, want, err)
			}
		}
		resp = request(s, "GET", base+"/hostnames", admin, "")
		var view struct {
			Mode  string                   `json:"custom_domain_preview_mode"`
			Items []domain.ManagedHostname `json:"items"`
		}
		if err := json.Unmarshal(resp.Body.Bytes(), &view); err != nil || view.Mode != mode || len(view.Items) != 1 || len(view.Items[0].Routes) != 1 || view.Items[0].Routes[0].PreviewsEnabled != enabled || !view.Items[0].Routes[0].Enabled {
			t.Fatalf("unexpected hostname view: %s", resp.Body.String())
		}
		resp = request(s, "GET", base+"/environments", admin, "")
		if resp.Code != 200 || strings.Contains(resp.Body.String(), "fix-demo."+host) != (mode == appconfig.PreviewSubdomain) || strings.Contains(resp.Body.String(), "fix-demo--"+host) != (mode == appconfig.PreviewFlat) || !strings.Contains(resp.Body.String(), "fix-demo-svc-a.") {
			t.Fatalf("unexpected preview hosts: %s", resp.Body.String())
		}
	}
	// Removing the wildcard HTTPRoute must not remove the shared suffix route.
	cfg.CustomDomainPreviewMode = appconfig.PreviewFlat
	deleted := make(chan string, 4)
	kube := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/httproutes"):
			_, _ = w.Write([]byte(`{"items":[{"metadata":{"name":"workers-preview-old"}}]}`))
		case r.Method == "POST":
			var manifest struct{ Spec struct{ Hostnames []string } }
			if err := json.NewDecoder(r.Body).Decode(&manifest); err != nil {
				t.Error(err)
			}
			for _, name := range manifest.Spec.Hostnames {
				if name == "*."+host {
					t.Error("created nested wildcard")
				}
			}
			w.WriteHeader(201)
		case r.Method == "DELETE":
			deleted <- filepath.Base(r.URL.Path)
			w.WriteHeader(200)
		default:
			w.WriteHeader(404)
		}
	}))
	defer kube.Close()
	controller.Kube = &kubernetes.Client{Base: kube.URL, Client: kube.Client(), Namespace: "test"}
	if _, err := controller.ReconcileRoutes(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case name := <-deleted:
		if name != "workers-preview-old" {
			t.Fatal(name)
		}
	default:
		t.Fatal("stale preview route not removed")
	}
}

func TestFlatPreviewKeepsExistingAddresses(t *testing.T) {
	s, store, base := workerTestServer(t)
	cfg := s.Config.Workers
	suffix := &cfg.Domains[0]
	if !suffix.Allows(appconfig.WorkerDomainCustom) {
		suffix.Types = append(suffix.Types, appconfig.WorkerDomainCustom)
	}
	admin := "krun_cli_admin"
	attach := func(label string, ok bool) {
		t.Helper()
		res := request(s, "POST", base+"/hostnames", admin, fmt.Sprintf(`{"suffix_id":%q,"label":%q}`, suffix.ID, label))
		if ok && res.Code != 201 || !ok && res.Code != 422 {
			t.Fatalf("attach %s: %d %s", label, res.Code, res.Body.String())
		}
	}
	workers := "/api/v1/orgs/org-a/workspaces/" + workerTestWS + "/workers"
	if r := request(s, "POST", workers, admin, `{"name":"fix-demo--taken"}`); r.Code != 201 {
		t.Fatalf("legacy worker: %d %s", r.Code, r.Body.String())
	}
	attach("fix-demo--legacy", true)
	cfg.CustomDomainPreviewMode = appconfig.PreviewFlat
	if r := request(s, "POST", workers, admin, `{"name":"bad--worker"}`); r.Code != 409 {
		t.Fatalf("reserved worker name: %d %s", r.Code, r.Body.String())
	}
	attach("taken", true)
	attach("legacy", true)
	attach("safe", true)
	attach("bad--name", false)
	resp := request(s, "POST", cfPrefix+"/accounts/"+workerTestWS+"/workers/workers/svc-a/previews", admin, `{"name":"pr--x"}`)
	if resp.Code != 422 {
		t.Fatalf("reserved preview name: %d %s", resp.Code, resp.Body.String())
	}
	ctx := t.Context()
	c := &workerapp.Controller{Config: cfg, Service: &workerapp.Service{Store: store}, Replica: "collision-test"}
	if _, err := c.PublishRuntimeResources(ctx); err != nil {
		t.Fatal(err)
	}
	resp = request(s, "GET", base+"/environments", admin, "")
	if resp.Code != 200 || strings.Contains(resp.Body.String(), "fix-demo--legacy.") || strings.Contains(resp.Body.String(), "fix-demo--taken.") || !strings.Contains(resp.Body.String(), "fix-demo--safe.") {
		t.Fatalf("unexpected preview list: %s", resp.Body.String())
	}
	var stolen bool
	if err := postgresTestPool(store).QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM worker_runtime_bindings WHERE host=$1 AND worker_id='svc-a')`, "fix-demo--taken."+suffix.Domain).Scan(&stolen); err != nil || stolen {
		t.Fatalf("existing Worker address taken: %v", err)
	}
	for label, want := range map[string]string{"fix-demo--legacy": "production", "fix-demo--safe": "fix-demo"} {
		var env string
		err := postgresTestPool(store).QueryRow(ctx, `SELECT env_name FROM worker_runtime_bindings WHERE host=$1`, label+"."+suffix.Domain).Scan(&env)
		if err != nil || env != want {
			t.Fatalf("%s: environment=%s err=%v", label, env, err)
		}
	}
}
