package control

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/krun-dev/krun/internal/domain"
)

func TestCloudflareVersionListsKeepTheirProtocolWhenConsolePages(t *testing.T) {
	server, store, cfBase := cfTestServer(t)
	active := seedPublishedWorker(t, store)
	created := time.Now().UTC()
	if err := store.Update(context.Background(), PartitionWorkers, func(st *State) error {
		for index := 0; index < 105; index++ {
			version := active
			version.ID = fmt.Sprintf("cf-version-%03d", index)
			version.Created = created.Add(time.Duration(index) * time.Second)
			version.CreatedBy = "admin"
			version.CreatedByName = "Release Author"
			st.Workers.Versions[version.ID] = version

			deployment := domain.WorkerDeployment{
				ID:           fmt.Sprintf("cf-deployment-%03d", index),
				Organization: version.Organization,
				Worker:       version.Worker,
				Environment:  version.Environment,
				Version:      version.ID,
				Operation:    fmt.Sprintf("cf-operation-%03d", index),
				Created:      version.Created,
				Expires:      created.Add(time.Hour),
			}
			st.Workers.Deployments[deployment.ID] = deployment
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := postgresTestPool(store).Exec(t.Context(), "UPDATE krun_worker_deployments SET committed_at=created_at WHERE worker_id=$1", active.Worker); err != nil {
		t.Fatal(err)
	}

	for _, endpoint := range []string{"versions", "deployments"} {
		response := request(server, http.MethodGet, "/api/v1/orgs/org-a/workspaces/"+workerTestWS+"/workers/svc-a/"+endpoint+"?limit=1", "krun_cli_admin", "")
		var native struct {
			Items []json.RawMessage `json:"items"`
			Next  string            `json:"next_after"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &native); err != nil || response.Code != http.StatusOK || len(native.Items) != 1 || native.Next == "" {
			t.Fatalf("native %s pagination: %d %s", endpoint, response.Code, response.Body.String())
		}

		// Console-only search, limit and cursor parameters must not truncate
		// Wrangler's version/deployment lists or change its result envelope.
		response = request(server, http.MethodGet, cfBase+"/"+endpoint+"?q=missing&limit=1&after=invalid", "krun_cli_admin", "")
		var cf struct {
			Success bool                       `json:"success"`
			Result  map[string]json.RawMessage `json:"result"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &cf); err != nil || response.Code != http.StatusOK || !cf.Success {
			t.Fatalf("CF %s envelope: %d %s", endpoint, response.Code, response.Body.String())
		}
		if _, exists := cf.Result["next_after"]; exists {
			t.Fatalf("console cursor leaked into CF %s", endpoint)
		}
		itemKey := "items"
		if endpoint == "deployments" {
			itemKey = "deployments"
		}
		var items []map[string]json.RawMessage
		if err := json.Unmarshal(cf.Result[itemKey], &items); err != nil {
			t.Fatal(err)
		}
		want := 105
		if endpoint == "versions" {
			want++ // The original published version is also visible.
		}
		if len(items) != want {
			t.Fatalf("CF %s truncated: got %d, want %d", endpoint, len(items), want)
		}
		if endpoint == "versions" && (items[0]["metadata"] == nil || items[0]["resources"] == nil || items[0]["annotations"] == nil) {
			t.Fatalf("CF version representation changed: %s", cf.Result[itemKey])
		}
		if endpoint == "deployments" && (items[0]["strategy"] == nil || items[0]["versions"] == nil || items[0]["created_on"] == nil) {
			t.Fatalf("CF deployment representation changed: %s", cf.Result[itemKey])
		}
	}

	modern := cfPrefix + "/accounts/" + workerTestWS + "/workers/workers/fixture/versions"
	response := request(server, "GET", modern+"?page=2&per_page=10", "krun_cli_admin", "")
	var page struct {
		Result []map[string]any `json:"result"`
		Info   map[string]int   `json:"result_info"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &page); err != nil || response.Code != 200 ||
		len(page.Result) != 10 || page.Info["page"] != 2 || page.Info["per_page"] != 10 ||
		page.Info["total_count"] != 106 || page.Info["total_pages"] != 11 || page.Info["count"] != 10 {
		t.Fatalf("modern page: %d %s", response.Code, response.Body)
	}
	first := page.Result[0]
	if first["id"] != "cf-version-094" || first["number"] != float64(96) || first["resources"] != nil || first["bindings"] == nil || first["created_on"] == nil {
		t.Fatalf("unexpected version: %v", first)
	}
	response = request(server, "GET", modern, "krun_cli_admin", "")
	if err := json.Unmarshal(response.Body.Bytes(), &page); err != nil || len(page.Result) != 10 || page.Info["page"] != 1 || page.Info["per_page"] != 10 {
		t.Fatalf("default page: %s", response.Body)
	}
	response = request(server, "GET", modern+"/latest", "krun_cli_admin", "")
	var latest struct {
		Result struct {
			ID string `json:"id"`
		} `json:"result"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &latest); err != nil || latest.Result.ID != "cf-version-104" {
		t.Fatalf("latest: %s", response.Body)
	}
	for path, status := range map[string]int{
		"/cf-version-000": 200, "/missing": 404, "?page=0": 422,
		"?per_page=101": 422, "?page=bad": 422, "/cf-version-000?include=modules": 422,
	} {
		if res := request(server, "GET", modern+path, "krun_cli_admin", ""); res.Code != status {
			t.Fatalf("%s: %d %s", path, res.Code, res.Body)
		}
	}
	for _, endpoint := range []string{"versions/cf-version-000", "deployments/cf-deployment-000"} {
		response := request(server, http.MethodGet, cfBase+"/"+endpoint, "krun_cli_admin", "")
		if response.Code != http.StatusOK {
			t.Fatalf("CF off-page detail %s: %d %s", endpoint, response.Code, response.Body.String())
		}
	}
}

func TestOfficialCloudflareVersionReads(t *testing.T) {
	binary := os.Getenv("KRUN_TEST_CF")
	if binary == "" {
		t.Skip("set KRUN_TEST_CF to the absolute path of the cf CLI")
	}
	s, store, _ := cfTestServer(t)
	version := seedPublishedWorker(t, store)
	server := httptest.NewServer(s)
	defer server.Close()
	for _, args := range [][]string{{"list", "--page", "1", "--per-page", "10"}, {"get", version.ID}} {
		command := append([]string{"workers", "versions"}, args...)
		cmd := exec.CommandContext(t.Context(), binary, append(command, "--worker-id", "fixture")...)
		cmd.Dir = t.TempDir()
		cmd.Env = []string{
			"PATH=" + os.Getenv("PATH"), "HOME=" + cmd.Dir, "CI=true",
			"CF_QUIET=1", "CF_DELEGATION=1", "CF_SEND_TELEMETRY=false",
			"CLOUDFLARE_API_TOKEN=krun_cli_admin", "CLOUDFLARE_ACCOUNT_ID=" + workerTestWS,
			"CLOUDFLARE_API_BASE_URL=" + server.URL + cfPrefix,
		}
		if out, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(out), version.ID) {
			t.Fatalf("cf workers versions %s: %v %s", args[0], err, out)
		}
	}
}
