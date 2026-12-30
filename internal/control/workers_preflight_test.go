package control

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/krun-dev/krun/internal/artifact"
	appconfig "github.com/krun-dev/krun/internal/config"
	workerapp "github.com/krun-dev/krun/internal/workers"
)

func TestBuildPreflight(t *testing.T) {
	server, store, base := workerTestServer(t)
	manifest := workerAssetManifest(nil, nil)
	delete(manifest, "assets")
	manifest["binding_requirements"] = []artifact.BindingRequirement{{Kind: "vars", Name: "MODE"}, {Kind: "services", Name: "ORDERS"}}
	raw := workerAssetArchive(t, manifest, nil)
	code, digest, err := artifact.ParseWorkerArchive(raw)
	if err != nil {
		t.Fatal(err)
	}
	cfg := server.Config.Workers
	storage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Last-Modified", "Mon, 02 Jan 2006 15:04:05 GMT")
		_, _ = w.Write(raw)
	}))
	defer storage.Close()
	cfg.ArtifactStorage = appconfig.WorkerArtifactStorageConfig{
		Endpoint: storage.URL, BuilderEndpoint: storage.URL, RuntimeEndpoint: storage.URL,
		Region: "us-east-1", Bucket: "artifacts", LocationID: "test",
		Credentials: appconfig.ArtifactStorageCredentials{Mode: "ak_sk", AccessKeyID: "access", SecretAccessKey: "secret"},
	}
	s3, err := workerapp.NewWorkerS3(cfg)
	if err != nil {
		t.Fatal(err)
	}
	server.workers = &workerapp.Controller{Service: server.workerApplication(nil), Config: cfg, S3: s3}
	a := WorkerArtifact{
		ID: "art-check", Organization: workerTestWS, State: "finalized",
		StorageLocation: cfg.ArtifactStorage.LocationID, Bucket: cfg.ArtifactStorage.Bucket, ObjectKey: "fixture",
		Profile: code.Profile, ArchiveDigest: code.ArchiveDigest, ManifestDigest: digest,
		ModuleDigest: code.Digest, CompatibilityDate: code.CompatibilityDate, Size: len(raw), Created: now(),
	}
	if err := store.Update(t.Context(), PartitionWorkers, func(st *State) error {
		w := st.Workers.Workers["svc-a"]
		env := w.Environments["production"]
		env.Variables = map[string]any{"MODE": "private-value"}
		w.Environments["production"] = env
		st.Workers.Workers["svc-a"] = w
		st.Workers.Artifacts[a.ID] = a
		st.Workers.Builds["build-check"] = WorkerBuild{ID: "build-check", Organization: workerTestWS, Worker: "svc-a", Environment: "production", State: "succeeded", Artifact: a.ID, Created: now()}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	path := base + "/builds/build-check/preflight?environment=production"
	if res := request(server, "GET", path, "krun_cli_viewer", ""); res.Code != 403 {
		t.Fatalf("viewer %d", res.Code)
	}
	res := request(server, "GET", path, "krun_cli_admin", "")
	body := res.Body.String()
	if res.Code != 200 || !strings.Contains(body, `"ready":false`) || !strings.Contains(body, `"status":"matched"`) || !strings.Contains(body, `"status":"missing"`) || strings.Contains(body, "private-value") {
		t.Fatalf("%d %s", res.Code, body)
	}

	run := cfTestCLI(t, server)
	report, err := run("workers", "preflight", "--worker", "svc-a", "--build", "build-check", "--env", "production")
	if err == nil || !strings.Contains(report, "ORDERS") {
		t.Fatalf("expected failing CLI report: %v %s", err, report)
	}
}
