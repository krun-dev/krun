package control

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/krun-dev/krun/internal/domain"
)

func TestSystemInventoryAcrossOrganizations(t *testing.T) {
	stamp := time.Date(2026, 12, 1, 0, 0, 0, 123456000, time.UTC)
	s, store := serverWithFixture(t, func(st *State) {
		for i, id := range []string{"svc-a", "svc-b"} {
			worker := st.Resources[id]
			worker.Created = stamp.Add(time.Duration(i) * time.Microsecond)
			st.Resources[id] = worker
		}
	})
	const testKey = "krun_key_inventory_test"
	if err := store.Update(t.Context(), PartitionIAM, func(st *State) error {
		org := st.Organizations["org-b"]
		org.Sources = []string{"other-source"}
		st.Organizations[org.ID] = org
		st.Workspaces["ws-inventory"] = domain.Workspace{ID: "ws-inventory", Organization: org.ID, Name: "Backup workspace", Revision: 1, OwnershipRevision: 1}
		for _, key := range []domain.APIKey{
			{ID: "key-a", Organization: "org-a", ScopeKind: "organization", Owner: "admin", Name: "Deploy", Prefix: "krun_key_example", Policy: domain.Policy{Version: 1}, Revision: 1},
			{ID: "key-b", Organization: "org-b", ScopeKind: "organization", Owner: "viewer", Name: "Backup", Revoked: true, Policy: domain.Policy{Version: 1}, Revision: 1},
			{ID: "key-c", ScopeKind: "system", Owner: "admin", Name: "Personal", Policy: domain.Policy{Version: 1}, Revision: 1},
			{ID: "key-d", Workspace: "ws-inventory", ScopeKind: "workspace", Name: "Uploader", Policy: domain.Policy{Version: 1}, Revision: 1},
		} {
			st.Keys[key.ID] = key
		}
		st.KeyHashes["key-c"] = digest(testKey)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.Update(t.Context(), PartitionWorkers, func(st *State) error {
		st.Workers.Buckets["bucket-a"] = domain.WorkerBucket{
			ID: "bucket-a", Organization: "org-a", Name: "assets", Store: "internal-store", Enabled: true, Revision: 1, Created: stamp,
		}
		st.Workers.Buckets["bucket-b"] = domain.WorkerBucket{
			ID: "bucket-b", Organization: "ws-inventory", Name: "backups", Store: "internal-store", Revision: 1, Created: stamp.Add(time.Hour),
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	const base = "/api/v1/system/inventory/"
	const admin = "krun_cli_admin"
	for _, kind := range []string{"workers", "buckets", "api-keys"} {
		for token, want := range map[string]int{"": 401, "krun_cli_viewer": 403, testKey: 403} {
			if w := request(s, http.MethodGet, base+kind, token, ""); w.Code != want {
				t.Fatalf("%s: status %d, want %d: %s", kind, w.Code, want, w.Body.String())
			}
		}
	}

	readPage := func(path string) ([]map[string]any, string) {
		t.Helper()
		w := request(s, http.MethodGet, path, admin, "")
		if w.Code != http.StatusOK {
			t.Fatalf("%s: status %d: %s", path, w.Code, w.Body.String())
		}
		for _, private := range []string{testKey, digest(testKey), "internal-store"} {
			if strings.Contains(w.Body.String(), private) {
				t.Fatalf("%s: returned private data", path)
			}
		}
		var page struct {
			Items []map[string]any `json:"items"`
			Next  string           `json:"next_after"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
			t.Fatal(err)
		}
		return page.Items, page.Next
	}
	workers, next := readPage(base + "workers?limit=1")
	if len(workers) != 1 || workers[0]["id"] != "svc-b" || next == "" {
		t.Fatalf("unexpected first Workers page: %v, %q", workers, next)
	}
	search, _ := readPage("/api/v1/system/reports/search?q=svc-&limit=1")
	if len(search) != 1 || search[0]["id"] != "svc-b" {
		t.Fatalf("global search did not select the newest worker: %v", search)
	}
	workerCursor := next
	workers, next = readPage(base + "workers?limit=1&after=" + url.QueryEscape(next))
	if len(workers) != 1 || workers[0]["organization_id"] != "org-a" || next != "" {
		t.Fatalf("unexpected second Workers page: %v, %q", workers, next)
	}
	workers, _ = readPage(base + "workers?after=svc-b")
	if len(workers) != 1 || workers[0]["id"] != "svc-a" {
		t.Fatalf("legacy ID cursor: %v", workers)
	}
	buckets, next := readPage(base + "buckets?limit=1")
	if len(buckets) != 1 || buckets[0]["id"] != "bucket-b" || next == "" {
		t.Fatalf("newest bucket missing: %v, %q", buckets, next)
	}
	buckets, _ = readPage(base + "buckets?after=" + url.QueryEscape(next))
	if len(buckets) != 1 || buckets[0]["id"] != "bucket-a" {
		t.Fatalf("older bucket missing: %v", buckets)
	}
	buckets, _ = readPage(base + "buckets?q=org-b")
	if len(buckets) != 1 || buckets[0]["id"] != "bucket-b" || buckets[0]["enabled"] != false || buckets[0]["workspace_name"] != "Backup workspace" {
		t.Fatalf("unexpected Buckets search: %v", buckets)
	}
	keys, _ := readPage(base + "api-keys")
	if len(keys) != 4 || keys[0]["prefix"] != "krun_key_example" ||
		keys[1]["organization_name"] != "org-b" || keys[2]["organization_id"] != nil {
		t.Fatalf("unexpected API keys: %v", keys)
	}
	keys, _ = readPage(base + "api-keys?q=ws-inventory")
	if len(keys) != 1 || keys[0]["workspace_id"] != "ws-inventory" ||
		keys[0]["organization_id"] != "org-b" || keys[0]["organization_name"] != "org-b" {
		t.Fatalf("missing workspace key ownership: %v", keys)
	}
	keys, _ = readPage(base + "api-keys?status=revoked")
	if len(keys) != 1 || keys[0]["id"] != "key-b" || keys[0]["revoked"] != true {
		t.Fatalf("unexpected revoked keys: %v", keys)
	}
	keys, _ = readPage("/api/v1/system/api-keys")
	if len(keys) != 1 || keys[0]["id"] != "key-c" {
		t.Fatalf("unexpected keys on existing system endpoint: %v", keys)
	}
	if _, err := postgresTestPool(store).Exec(t.Context(), `UPDATE krun_api_keys SET created_at=created_at+interval '1 hour' WHERE key_id='key-d'`); err != nil {
		t.Fatal(err)
	}
	risks, _ := readPage("/api/v1/system/reports/risks?limit=1")
	if len(risks) != 1 || risks[0]["id"] != "key-d" {
		t.Fatalf("expected newest risk first: %v", risks)
	}
	keys, next = readPage(base + "api-keys?status=active&limit=2")
	if len(keys) != 2 || keys[0]["id"] != "key-d" || keys[1]["id"] != "key-a" || next == "" {
		t.Fatalf("unexpected active keys: %v, %q", keys, next)
	}
	keys, next = readPage(base + "api-keys?status=active&limit=2&after=" + url.QueryEscape(next))
	if len(keys) != 1 || keys[0]["id"] != "key-c" || next != "" {
		t.Fatalf("unexpected tied key page: %v, %q", keys, next)
	}
	if _, err := postgresTestPool(store).Exec(t.Context(), `DELETE FROM krun_resources WHERE resource_id='svc-b'`); err != nil {
		t.Fatal(err)
	}
	workers, _ = readPage(base + "workers?after=" + url.QueryEscape(workerCursor))
	if len(workers) != 1 || workers[0]["id"] != "svc-a" {
		t.Fatalf("lost page after cursor row deletion: %v", workers)
	}
	w := request(s, http.MethodGet, "/api/v1/orgs/org-b/permissions", admin, "")
	if w.Code != http.StatusNotFound {
		t.Fatalf("inventory access widened organization access: %d", w.Code)
	}
}
