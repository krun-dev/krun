package control

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/krun-dev/krun/internal/domain"
	workerapp "github.com/krun-dev/krun/internal/workers"
)

func TestVersionUploadFreezesConfigurationWithoutDeploying(t *testing.T) {
	server, store, base := workerTestServer(t)
	active := seedPublishedWorker(t, store)
	if err := store.Update(context.Background(), PartitionIAM, func(st *State) error {
		user := st.Users["admin"]
		user.Name = "Release Author"
		st.Users[user.ID] = user
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	response := request(server, "POST", base+"/environments/production/versions", "krun_cli_admin", `{"artifact_id":"art_secret","idempotency_key":"upload-version"}`)
	if response.Code != http.StatusCreated {
		t.Fatalf("upload: %d %s", response.Code, response.Body.String())
	}
	var version WorkerVersion
	if err := json.Unmarshal(response.Body.Bytes(), &version); err != nil {
		t.Fatal(err)
	}
	if version.CreatedBy != "admin" || version.CreatedByName != "Release Author" {
		t.Fatalf("missing version author: %+v", version)
	}
	if version.ID == active.ID || version.Variables["PLAIN"] != "visible" {
		t.Fatal("version snapshot not created")
	}
	if err := store.Update(context.Background(), PartitionWorkers, func(st *State) error {
		env := st.Workers.Workers["svc-a"].Environments["production"]
		if env.Version != active.ID || len(st.Workers.Operations) != 0 || len(st.Workers.Deployments) != 0 {
			t.Fatal("upload changed traffic")
		}
		env.Variables = map[string]any{"PLAIN": "changed after upload"}
		env.ConfigRevision++
		service := st.Workers.Workers["svc-a"]
		service.Environments["production"] = env
		st.Workers.Workers["svc-a"] = service
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	response = request(server, "POST", base+"/environments/production/deployments", "krun_cli_admin", `{"version_id":"`+version.ID+`","expected_revision":3,"idempotency_key":"deploy-saved"}`)
	if response.Code != http.StatusAccepted {
		t.Fatalf("deploy: %d %s", response.Code, response.Body.String())
	}
	var op WorkerOperation
	_ = json.Unmarshal(response.Body.Bytes(), &op)
	if op.Version != version.ID {
		t.Fatal("deployment rebuilt version")
	}
	if err := store.View(context.Background(), PartitionWorkers, func(st *State) error {
		if st.Workers.Versions[op.Version].Variables["PLAIN"] != "visible" {
			t.Fatal("frozen config changed")
		}
		d := st.Workers.Deployments[workerapp.DeploymentID(op.ID)]
		if d.Version != version.ID || d.Committed != nil {
			t.Fatal("candidate became routable before validation")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestVersionResponsesOmitServiceBindingGrantActor(t *testing.T) {
	server, store, base := workerTestServer(t)
	active := seedPublishedWorker(t, store)
	if err := store.Update(t.Context(), PartitionWorkers, func(st *State) error {
		worker := st.Workers.Workers[active.Worker]
		env := worker.Environments[active.Environment]
		env.ServiceBindings = map[string]domain.WorkerServiceBinding{
			"UPSTREAM": {
				Worker: "svc-a", Environment: "fix-demo",
				GrantedBy: &domain.WorkerActor{User: "grant-user", Key: "grant-key"},
			},
		}
		worker.Environments[active.Environment] = env
		st.Workers.Workers[active.Worker] = worker
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	checkBinding := func(raw []byte) WorkerVersion {
		t.Helper()
		var version WorkerVersion
		if err := json.Unmarshal(raw, &version); err != nil {
			t.Fatal(err)
		}
		binding := version.ServiceBindings["UPSTREAM"]
		if binding.Worker != "svc-a" || binding.Environment != "fix-demo" || strings.Contains(string(raw), `"granted_by"`) {
			t.Fatalf("invalid public binding: %s", raw)
		}
		return version
	}
	input := `{"artifact_id":"art_secret","idempotency_key":"grant-version"}`
	path := base + "/environments/production/versions"
	response := request(server, "POST", path, "krun_cli_admin", input)
	if response.Code != http.StatusCreated {
		t.Fatalf("upload: %d %s", response.Code, response.Body)
	}
	version := checkBinding(response.Body.Bytes())
	response = request(server, "POST", path, "krun_cli_admin", input)
	if response.Code != http.StatusOK {
		t.Fatalf("retry: %d %s", response.Code, response.Body)
	}
	checkBinding(response.Body.Bytes())
	response = request(server, "GET", base+"/versions/"+version.ID, "krun_cli_admin", "")
	if response.Code != http.StatusOK {
		t.Fatalf("detail: %d %s", response.Code, response.Body)
	}
	checkBinding(response.Body.Bytes())
	response = request(server, "GET", base+"/versions?q="+url.QueryEscape(version.ID), "krun_cli_admin", "")
	var page struct {
		Items []json.RawMessage `json:"items"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &page); err != nil || response.Code != http.StatusOK || len(page.Items) != 1 {
		t.Fatalf("list: %d %s (%v)", response.Code, response.Body, err)
	}
	checkBinding(page.Items[0])
	if err := store.View(t.Context(), PartitionWorkers, func(st *State) error {
		grant := st.Workers.Versions[version.ID].ServiceBindings["UPSTREAM"].GrantedBy
		if grant == nil || grant.User != "grant-user" || grant.Key != "grant-key" {
			t.Fatalf("missing persisted grant: %+v", grant)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestVersionUploadChecksReviewedConfigurationAndRetriesIdempotently(t *testing.T) {
	server, store, base := workerTestServer(t)
	active := seedPublishedWorker(t, store)
	path := base + "/environments/production/versions"
	staleInput := `{"artifact_id":"art_secret","expected_configuration_revision":0,"idempotency_key":"stale-review"}`
	response := request(server, "POST", path, "krun_cli_admin", staleInput)
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "REVISION_CONFLICT") {
		t.Fatalf("stale review: %d %s", response.Code, response.Body.String())
	}
	if err := store.View(context.Background(), PartitionWorkers, func(st *State) error {
		if len(st.Workers.Versions) != 1 || len(st.Workers.Operations) != 0 {
			t.Fatal("stale review created a version or deployment")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	input := `{"artifact_id":"art_secret","expected_configuration_revision":1,"tag":"reviewed-release","message":"Ready for a later deployment","idempotency_key":"reviewed-version"}`
	response = request(server, "POST", path, "krun_cli_admin", input)
	if response.Code != http.StatusCreated {
		t.Fatalf("reviewed upload: %d %s", response.Code, response.Body.String())
	}
	var version WorkerVersion
	if err := json.Unmarshal(response.Body.Bytes(), &version); err != nil {
		t.Fatal(err)
	}
	if version.ConfigRevision != 1 || version.Tag != "reviewed-release" || version.Message != "Ready for a later deployment" {
		t.Fatalf("reviewed snapshot: %+v", version)
	}
	response = request(server, "GET", base+"/overview", "krun_cli_admin", "")
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), version.ID) {
		t.Fatalf("saved version missing from overview: %d %s", response.Code, response.Body.String())
	}

	if err := store.Update(context.Background(), PartitionWorkers, func(st *State) error {
		worker := st.Workers.Workers[active.Worker]
		env := worker.Environments["production"]
		env.Variables = map[string]any{"PLAIN": "changed after review"}
		env.ConfigRevision++
		worker.Environments["production"] = env
		st.Workers.Workers[active.Worker] = worker
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	response = request(server, "POST", path, "krun_cli_admin", input)
	if response.Code != http.StatusOK {
		t.Fatalf("retry after configuration change: %d %s", response.Code, response.Body.String())
	}
	var retry WorkerVersion
	if err := json.Unmarshal(response.Body.Bytes(), &retry); err != nil {
		t.Fatal(err)
	}
	if retry.ID != version.ID || retry.Variables["PLAIN"] != "visible" {
		t.Fatal("retry created or changed the frozen version")
	}
	if err := store.View(context.Background(), PartitionWorkers, func(st *State) error {
		if len(st.Workers.Versions) != 2 || len(st.Workers.Operations) != 0 || st.Workers.Workers[active.Worker].Environments["production"].Version != active.ID {
			t.Fatal("version creation or retry changed live traffic")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestBuildDeploymentFreezesJSONAndVersionMetadata(t *testing.T) {
	server, store, base := workerTestServer(t)
	seedPublishedWorker(t, store)
	if err := store.Update(context.Background(), PartitionWorkers, func(st *State) error {
		service := st.Workers.Workers["svc-a"]
		env := service.Environments["production"]
		env.VersionMetadata = "META"
		env.Variables = map[string]any{"CONFIG": map[string]any{"nullable": nil, "items": []any{true, "two"}}}
		service.Environments["production"] = env
		st.Workers.Workers["svc-a"] = service
		st.Workers.Builds["build-meta"] = WorkerBuild{ID: "build-meta", Organization: workerTestWS, Worker: "svc-a", Environment: "production", State: "succeeded", Artifact: "art_secret", Created: now()}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	response := request(server, "POST", base+"/environments/production/deployments", "krun_cli_admin", `{"build_id":"build-meta","expected_revision":3,"idempotency_key":"native-metadata"}`)
	if response.Code != 202 {
		t.Fatalf("native build deployment: %d %s", response.Code, response.Body.String())
	}
	var op WorkerOperation
	if err := json.Unmarshal(response.Body.Bytes(), &op); err != nil {
		t.Fatal(err)
	}
	if err := store.View(context.Background(), PartitionWorkers, func(st *State) error {
		version := st.Workers.Versions[op.Version]
		if version.CreatedBy != "admin" {
			t.Fatalf("build deployment lost author: %+v", version)
		}
		if version.VersionMetadata != "META" || version.Variables["CONFIG"].(map[string]any)["nullable"] != nil {
			t.Fatal("native deployment lost frozen bindings", version)
		}
		version.ID, version.CreatedBy, version.CreatedByName = "", "", ""
		version.Created = time.Time{}
		raw, err := json.Marshal(version)
		if err != nil {
			return err
		}
		if op.Version != "rel-"+digest(string(raw)) {
			t.Fatal("build deployment version ID no longer matches its snapshot digest")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
func TestPreviewsBaseSecretsAreCopiedOnlyAtCreation(t *testing.T) {
	server, store, base := workerTestServer(t)
	enableWorkerSecrets(server.Config.Workers)
	for _, payload := range []string{`{"secrets":{"apiToken":"base-first"},"expected_revision":0,"idempotency_key":"base-first"}`, `{"secrets":{"apiToken":"base-second"},"expected_revision":0,"idempotency_key":"base-second"}`} {
		response := request(server, "PATCH", base+"/previews-base/secrets", "krun_cli_admin", payload)
		if response.Code != http.StatusCreated {
			t.Fatalf("base: %d %s", response.Code, response.Body.String())
		}
		name := "first"
		if strings.Contains(payload, "base-second") {
			name = "second"
		}
		response = request(server, "POST", cfPrefix+"/accounts/"+workerTestWS+"/workers/workers/svc-a/previews", "krun_cli_admin", `{"name":"`+name+`"}`)
		if response.Code != http.StatusOK {
			t.Fatalf("preview: %d %s", response.Code, response.Body.String())
		}
	}
	if err := store.View(context.Background(), PartitionWorkers, func(st *State) error {
		service := st.Workers.Workers["svc-a"]
		a, b := service.Environments["first"], service.Environments["second"]
		if a.SecretVersions["apiToken"] == "" || a.SecretVersions["apiToken"] == b.SecretVersions["apiToken"] {
			t.Fatal("active preview followed base changes")
		}
		if len(service.Environments["production"].SecretVersions) != 0 {
			t.Fatal("base secret leaked into production")
		}
		if len(st.Workers.Operations) != 0 {
			t.Fatal("base configuration deployed production")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
func TestPinnedDeploymentRoutesKeepTheirVersion(t *testing.T) {
	server, store, _ := workerTestServer(t)
	active := seedPublishedWorker(t, store)
	var oldHost string
	if err := store.Update(context.Background(), PartitionAll, func(st *State) error {
		at := time.Now().UTC()
		old := domain.WorkerDeployment{ID: "dep-first", Organization: workerTestWS, Worker: "svc-a", Environment: "production", Version: active.ID, Operation: "op-first", Created: at, Expires: at.Add(time.Hour), Committed: &at}
		st.Workers.Deployments[old.ID] = old
		service := st.Workers.Workers["svc-a"]
		env := service.Environments["production"]
		newVersion := active
		newVersion.ID = "new-version"
		st.Workers.Versions[newVersion.ID] = newVersion
		env.Version = newVersion.ID
		service.Environments["production"] = env
		st.Workers.Workers["svc-a"] = service
		projection := workerapp.RuntimeBindingsFromState(st, server.Config.Workers)
		for _, route := range projection {
			if strings.Contains(route.Host, workerapp.DeploymentEnvironment(old.ID)) {
				oldHost = route.Host
				if route.Version != active.ID {
					t.Fatal("pinned URL followed current deployment")
				}
			}
		}
		if oldHost == "" {
			t.Fatal("pinned route missing")
		}
		delete(service.Environments, "production")
		st.Workers.Workers["svc-a"] = service
		projection = workerapp.RuntimeBindingsFromState(st, server.Config.Workers)
		for _, route := range projection {
			if route.Host == oldHost {
				t.Fatal("deleted target still routable")
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestVersionAndDeploymentPagination(t *testing.T) {
	server, store, base := workerTestServer(t)
	active := seedPublishedWorker(t, store)
	created := time.Now().UTC()
	if err := store.Update(context.Background(), PartitionWorkers, func(st *State) error {
		for i := 0; i < 5; i++ {
			version := active
			version.ID = fmt.Sprintf("page-%02d", i)
			// Equal timestamps must not lose items at page boundaries.
			version.Created = created
			version.Tag = "Candidate"
			version.CreatedBy = "admin"
			version.CreatedByName = "Release Author"
			st.Workers.Versions[version.ID] = version
			deployment := domain.WorkerDeployment{
				ID: "dep-" + version.ID, Organization: version.Organization, Worker: version.Worker,
				Environment: version.Environment, Version: version.ID, Operation: "op-" + version.ID,
				Created: created, Expires: created.Add(time.Hour),
			}
			st.Workers.Deployments[deployment.ID] = deployment
		}
		hidden := active
		hidden.ID = "page-other-environment"
		hidden.Environment = "fix-demo"
		worker := st.Workers.Workers[active.Worker]
		if env, ok := worker.Environments["fix-demo"]; ok && env.InstanceID != "" {
			hidden.EnvInstanceID = env.InstanceID
		} else {
			hidden.EnvInstanceID = "prv_fixdemo000000000000000000001"
			worker.Environments["fix-demo"] = domain.WorkerEnvironment{
				Name: "fix-demo", InstanceID: hidden.EnvInstanceID, Enabled: true, ConfigRevision: 1,
				Variables: map[string]any{}, SecretVersions: map[string]string{},
			}
			worker.PreviewRevision++
			st.Workers.Workers[active.Worker] = worker
		}
		hidden.Tag = "Candidate"
		st.Workers.Versions[hidden.ID] = hidden
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, endpoint := range []string{"versions", "deployments"} {
		seen := map[string]bool{}
		after := ""
		for _, count := range []int{2, 2, 1} {
			var page struct {
				Items []struct{ ID, Environment string } `json:"items"`
				Next  string                             `json:"next_after"`
			}
			response := request(server, "GET", base+"/"+endpoint+"?environment=production&q=PAGE-&limit=2&after="+url.QueryEscape(after), "krun_cli_admin", "")
			if err := json.Unmarshal(response.Body.Bytes(), &page); err != nil || response.Code != 200 || len(page.Items) != count {
				t.Fatalf("%s page: %d %s (%v)", endpoint, response.Code, response.Body.String(), err)
			}
			for _, item := range page.Items {
				if seen[item.ID] || item.Environment != "production" {
					t.Fatalf("duplicate or foreign item: %+v", item)
				}
				seen[item.ID] = true
			}
			after = page.Next
		}
		if after != "" || len(seen) != 5 {
			t.Fatalf("incomplete %s pages: %v, %q", endpoint, seen, after)
		}
		for _, query := range []string{"limit=0", "limit=201", "limit=bad", "after=bad"} {
			response := request(server, "GET", base+"/"+endpoint+"?"+query, "krun_cli_admin", "")
			if response.Code != 422 {
				t.Fatalf("invalid %s page: %d %s", endpoint, response.Code, response.Body.String())
			}
		}
	}
	response := request(server, "GET", base+"/versions?environment=production&q=release%20author&limit=2", "krun_cli_admin", "")
	var page struct {
		Items []WorkerVersion `json:"items"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &page); err != nil || response.Code != 200 || len(page.Items) != 2 || page.Items[0].CreatedByName != "Release Author" {
		t.Fatalf("author search failed: %d %s", response.Code, response.Body.String())
	}
	response = request(server, "GET", base+"/versions/page-04", "krun_cli_admin", "")
	if response.Code != 200 || !strings.Contains(response.Body.String(), `"created_by_name":"Release Author"`) {
		t.Fatalf("off-page detail missing author: %d %s", response.Code, response.Body.String())
	}
	response = request(server, "GET", "/api/v1/orgs/org-b/workers/svc-b/versions/page-04", "krun_cli_admin", "")
	if response.Code != 404 {
		t.Fatalf("cross-worker detail: %d %s", response.Code, response.Body.String())
	}
}

func TestWorkerHistoryPagination(t *testing.T) {
	server, store, base := workerTestServer(t)
	active := seedPublishedWorker(t, store)
	var first string
	for i := range 5 {
		payload := fmt.Sprintf(`{"name":"sample-%d","expected_configuration_revision":1,"idempotency_key":"save-%d"}`, i, i)
		var cfg struct {
			ID string `json:"id"`
		}
		configurationRequest(t, server, "POST", base+"/environments/production/configurations", payload, 201, &cfg)
		if i == 0 {
			first = cfg.ID
		}
	}

	active.ID = "rel-configured"
	active.Tag = "first-release"
	active.Configuration = first
	active.Created = now()
	created := now()
	if err := store.Update(t.Context(), PartitionWorkers, func(st *State) error {
		st.Workers.Versions[active.ID] = active
		worker := st.Workers.Workers[active.Worker]
		env := worker.Environments[active.Environment]
		env.Version, env.Confirmed = active.ID, active.ID
		worker.Environments[active.Environment] = env
		st.Workers.Workers[active.Worker] = worker
		for i := range 5 {
			id := fmt.Sprintf("sample-%d", i)
			artifact := active.Artifact
			if i == 1 {
				artifact = ""
			}
			st.Workers.Builds[id] = WorkerBuild{
				ID: id, Organization: active.Organization, Worker: active.Worker,
				Environment: active.Environment, Created: created, State: "succeeded", Artifact: artifact,
			}
			key := active.Worker + "/" + active.Environment
			st.Workers.Histories[key] = append(st.Workers.Histories[key], WorkerHistory{
				Revision: i + 1, Version: active.ID, Operation: id, Kind: "publish", Time: created,
			})
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	enriched := request(server, "GET", base+"/versions?environment=production&include_sources=true&limit=1", "krun_cli_admin", "")
	if enriched.Code != 200 || !strings.Contains(enriched.Body.String(), `"source_build_count":4`) || !strings.Contains(enriched.Body.String(), `"previously_deployed":true`) {
		t.Fatal(enriched.Body)
	}
	for _, watch := range []string{"", "sample-2"} {
		var summary struct {
			Builds       []WorkerBuild
			Versions     map[string]WorkerVersion
			Environments []struct{ History []WorkerHistory }
		}
		configurationRequest(t, server, "GET", base+"/overview?view=summary&watch_build="+watch, "", 200, &summary)
		if len(summary.Versions) != 1 || len(summary.Environments) == 0 || len(summary.Environments[0].History) != 1 || (watch == "" && len(summary.Builds) != 0) || (watch != "" && (len(summary.Builds) != 1 || summary.Builds[0].ID != watch)) {
			t.Fatalf("unexpected summary %+v", summary)
		}
	}
	type historyPage struct {
		Current  string              `json:"current_name"`
		Total    int                 `json:"total_count"`
		Counts   map[string]int      `json:"artifact_counts"`
		Versions map[string][]string `json:"version_ids"`
		Page     int
		Items    []struct {
			ID        string `json:"id"`
			Operation string `json:"operation_id"`
			Tag       string `json:"tag"`
		} `json:"items"`
		Next string `json:"next_after"`
	}

	for _, endpoint := range []string{"/builds", "/environments/production/history", "/environments/production/configurations"} {
		read := func(query string, count int) historyPage {
			t.Helper()
			response := request(server, "GET", base+endpoint+query, "krun_cli_admin", "")
			var page historyPage
			if err := json.Unmarshal(response.Body.Bytes(), &page); err != nil || response.Code != 200 || len(page.Items) != count {
				t.Fatalf("%s%s: %d %s", endpoint, query, response.Code, response.Body)
			}
			return page
		}
		if got := read("?page=2&per_page=2", 2); got.Total != 5 {
			t.Fatalf("page: %+v", got)
		}
		read("?page=4&per_page=2", 0)
		switch endpoint {
		case "/builds":
			got := read("?page=2&per_page=2&environment=production", 2)
			if got.Items[0].ID != "sample-3" || got.Items[1].ID != "sample-4" || got.Counts[active.Artifact] != 4 || len(got.Versions[active.Artifact]) != 1 {
				t.Fatalf("group: %+v", got)
			}
			read("?per_page=10&state=succeeded&artifact_id="+active.Artifact, 4)
		case "/environments/production/history":
			if got := read("?page=2&per_page=2", 2); got.Items[0].Operation != "sample-2" || got.Items[0].Tag != "first-release" {
				t.Fatalf("release: %+v", got)
			}
		case "/environments/production/configurations":
			if got := read("?page=1&per_page=2", 2); got.Current != "sample-0" {
				t.Fatalf("current config: %+v", got)
			}
			got := read("?page=1&per_page=2&selected="+first, 1)
			if got.Page != 3 || got.Items[0].ID != first {
				t.Fatalf("selection: %+v", got)
			}
		}
		if read("", 5).Next != "" || read("?q=SAMPLE-2", 1).Next != "" {
			t.Fatal("unexpected cursor")
		}
		after := ""
		seen := map[string]bool{}
		for _, count := range []int{2, 2, 1} {
			page := read("?limit=2&after="+url.QueryEscape(after), count)
			for _, item := range page.Items {
				id := item.ID
				if item.Operation != "" {
					id = item.Operation
				}
				if seen[id] || id == "" {
					t.Fatalf("%s missing or duplicate item: %+v", endpoint, item)
				}
				seen[id] = true
			}
			after = page.Next
		}
		if after != "" {
			t.Fatalf("%s: cursor after final item", endpoint)
		}
		for _, query := range []string{"?limit=201", "?after=invalid", "?page=0", "?page=1&limit=2", "?per_page=201"} {
			if res := request(server, "GET", base+endpoint+query, "krun_cli_admin", ""); res.Code != 422 {
				t.Fatalf("%s%s: %d", endpoint, query, res.Code)
			}
		}
	}
}
