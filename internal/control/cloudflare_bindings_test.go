package control

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/krun-dev/krun/internal/adapters/cfcompat"
	"github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/securetoken"
	workerapp "github.com/krun-dev/krun/internal/workers"
)

func TestCloudflareJSONAndMetadataBindings(t *testing.T) {
	server, store, _ := cfTestServer(t)
	var meta cfcompat.UploadMetadata
	if err := json.Unmarshal([]byte(`{"bindings":[{"name":"CONFIG","type":"json","json":{"nested":[1,true,null,{"x":"y"}]}},{"name":"META","type":"version_metadata"}],"annotations":{"workers/tag":"v1"}}`), &meta); err != nil {
		t.Fatal(err)
	}
	in, err := cfcompat.BindingInput(meta, false)
	if err != nil {
		t.Fatal(err)
	}
	if err = store.View(context.Background(), PartitionAll, func(st *State) error {
		p := Principal{User: st.Users["admin"], Kind: "cli_session"}
		// Isolate snapshot and binding validation from the Cedar policy tests.
		p.User = domain.User{ID: "admin", Source: "local", Status: "active"}
		app := server.workerApplication(nil)
		app.Require = func(*domain.State, Principal, string, Target) error { return nil }
		ref := workerapp.WorkerRef{Organization: "org-a", Workspace: workerTestWS, Worker: "svc-a", Environment: "production"}
		if e := app.StageBindings(t.Context(), st, p, ref, in); e != nil {
			return e
		}
		env := st.Workers.Workers["svc-a"].Environments["production"]
		version := workerapp.SnapshotVersion(workerTestWS, "svc-a", "production", WorkerArtifact{}, env)
		original := version.Variables["CONFIG"].(map[string]any)["nested"].([]any)[3].(map[string]any)
		env.Variables["CONFIG"].(map[string]any)["nested"].([]any)[3].(map[string]any)["x"] = "changed"
		if original["x"] != "y" || version.VersionMetadata != "META" {
			t.Fatal("version bindings were not frozen")
		}
		bindings := cfcompat.Bindings(WorkerEnvironment{Variables: version.Variables, VersionMetadata: version.VersionMetadata})
		if bindings[0].(map[string]any)["type"] != "json" || bindings[1].(map[string]any)["type"] != "version_metadata" {
			t.Fatal(bindings)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, bindings := range [][]cfcompat.Binding{
		{{Name: "X", Type: "json"}},
		{{Name: "X", Type: "json", JSON: json.RawMessage(`{}`)}, {Name: "X", Type: "version_metadata"}},
		{{Name: "M1", Type: "version_metadata"}, {Name: "M2", Type: "version_metadata"}},
	} {
		if _, e := cfcompat.BindingInput(cfcompat.UploadMetadata{Bindings: bindings}, false); e == nil {
			t.Fatal("invalid bindings accepted", bindings)
		}
	}
}

func TestAssetSessionCapabilitiesAndValidation(t *testing.T) {
	_, store, _ := cfTestServer(t)
	cfg, s3 := newTestAssetS3(t)
	controller := &workerapp.Controller{
		Service:   &workerapp.Service{Store: store},
		Config:    cfg,
		S3:        s3,
		PutObject: s3.PutObject,
	}
	ref := workerapp.WorkerRef{Organization: "org-a", Workspace: workerTestWS, Worker: "svc-a"}
	data := []byte("asset data")
	if workerapp.AssetUploadHash(".nojekyll", data) != workerapp.AssetUploadHash("extensionless", data) {
		t.Fatal("dotfile hashing differs from Wrangler path.extname")
	}
	hash := workerapp.AssetUploadHash("index.html", data)
	started, err := controller.StartAssetUpload(context.Background(), ref, map[string]workerapp.AssetUploadFile{"/index.html": {Hash: hash, Size: len(data)}})
	if err != nil {
		t.Fatal(err)
	}
	a, err := store.WorkerAssetSession(context.Background(), ref.RuntimeNamespace(), securetoken.Digest(started.Token), false)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(started.Buckets, [][]string{{hash}}) {
		t.Fatal(started.Buckets)
	}
	if _, err = store.WorkerAssetSession(context.Background(), "org-b", securetoken.Digest(started.Token), false); err == nil {
		t.Fatal("cross-account token accepted")
	}
	if _, err = store.WorkerAssetSession(context.Background(), ref.RuntimeNamespace(), securetoken.Digest(started.Token+"forged"), false); err == nil {
		t.Fatal("forged token accepted")
	}
	if token, e := controller.CompleteAssetUpload(context.Background(), ref.RuntimeNamespace(), started.Token); e != nil || token != "" {
		t.Fatal("incomplete upload completed", e)
	}
	if err = controller.UploadAssetFile(context.Background(), a, hash, []byte("wrong")); err == nil {
		t.Fatal("corrupt asset accepted")
	}
	if err = controller.UploadAssetFile(context.Background(), a, hash, data); err != nil {
		t.Fatal(err)
	}
	complete, err := controller.CompleteAssetUpload(context.Background(), ref.RuntimeNamespace(), started.Token)
	if err != nil || complete == "" {
		t.Fatal("completion token missing", err)
	}
	if _, err = store.WorkerAssetSession(context.Background(), ref.RuntimeNamespace(), securetoken.Digest(complete), false); err == nil {
		t.Fatal("completion token can upload")
	}
	if _, err = store.WorkerAssetSession(context.Background(), ref.RuntimeNamespace(), securetoken.Digest(complete), true); err != nil {
		t.Fatal(err)
	}
	if _, _, err = controller.UploadedAssets(context.Background(), workerapp.WorkerRef{Organization: "org-a", Worker: "other"}, complete, domain.WorkerAssetsConfig{}); err == nil {
		t.Fatal("cross-Worker completion accepted")
	}
	for _, name := range []string{"relative.html", "/../escape.html", "//double.html", "/bad\\path.html"} {
		if _, err = controller.StartAssetUpload(context.Background(), ref, map[string]workerapp.AssetUploadFile{name: {Hash: hash, Size: len(data)}}); err == nil {
			t.Fatal("unsafe asset path", name)
		}
	}
	expired := domain.WorkerAssetSession{ID: "expired", Organization: ref.RuntimeNamespace(), UploadHash: securetoken.Digest("expired-token"), CompletionHash: securetoken.Digest("expired-completion"), Created: time.Now().Add(-2 * time.Hour), Expires: time.Now().Add(-time.Hour)}
	if err = store.InsertWorkerAssetSession(context.Background(), expired); err != nil {
		t.Fatal(err)
	}
	if _, err = store.WorkerAssetSession(context.Background(), ref.RuntimeNamespace(), expired.UploadHash, false); err == nil {
		t.Fatal("expired upload accepted")
	}
}

func TestCloudflareKeepVariableTypes(t *testing.T) {
	for _, test := range []struct {
		name string
		keep []string
		want map[string]any
	}{
		{"replace", nil, map[string]any{"CHANGED": "new"}},
		{"text", []string{"plain_text"}, map[string]any{"CHANGED": "new", "TEXT": "old"}},
		{"json", []string{"json"}, map[string]any{"CHANGED": "new", "JSON": map[string]any{"enabled": true}, "NULL": nil}},
		{"keep-vars", []string{"plain_text", "json"}, map[string]any{"CHANGED": "new", "TEXT": "old", "JSON": map[string]any{"enabled": true}, "NULL": nil}},
	} {
		t.Run(test.name, func(t *testing.T) {
			server, store, _ := cfTestServer(t)
			input, err := cfcompat.BindingInput(cfcompat.UploadMetadata{Keep: test.keep, Bindings: []cfcompat.Binding{{Name: "CHANGED", Type: "plain_text", Text: "new"}}}, false)
			if err != nil {
				t.Fatal(err)
			}
			err = store.View(context.Background(), PartitionAll, func(st *State) error {
				service := st.Workers.Workers["svc-a"]
				env := service.Environments["production"]
				env.Variables = map[string]any{"TEXT": "old", "CHANGED": "old", "JSON": map[string]any{"enabled": true}, "NULL": nil}
				service.Environments["production"] = env
				st.Workers.Workers["svc-a"] = service
				app := server.workerApplication(nil)
				app.Require = func(*domain.State, Principal, string, Target) error { return nil }
				err := app.StageBindings(t.Context(), st, Principal{User: domain.User{ID: "admin", Source: "local", Status: "active"}, Kind: "cli_session"}, workerapp.WorkerRef{Organization: "org-a", Workspace: workerTestWS, Worker: "svc-a", Environment: "production"}, input)
				if err != nil {
					return err
				}
				actual := st.Workers.Workers["svc-a"].Environments["production"].Variables
				if !reflect.DeepEqual(map[string]any(actual), test.want) {
					t.Fatalf("got %#v, want %#v", actual, test.want)
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestCloudflareUploadPreservesNativeServiceBindings(t *testing.T) {
	server, store, base := workerTestServer(t)
	const admin = "krun_cli_admin"
	var target Resource
	mustWorkspaceRequest(t, server, "POST", "/api/v1/orgs/org-a/workspaces/"+workerTestWS+"/workers",
		admin, `{"name":"binding-target"}`, 201, &target)
	path := base + "/environments/production"
	mustWorkspaceRequest(t, server, "PATCH", path, admin,
		`{"expected_revision":1,"service_bindings":{"SVC":{"service":"binding-target","environment":"production"}}}`, 200, nil)

	ref := workerapp.WorkerRef{Organization: "org-a", Workspace: workerTestWS, Worker: "svc-a", Environment: "production"}
	app := server.workerApplication(nil)
	// Simulate a deploy-only publisher. The grant must remain the member's.
	app.Require = func(_ *State, _ Principal, action string, _ Target) error {
		if action != "worker.publish" {
			return domain.Forbidden()
		}
		return nil
	}
	publish := func(st *State, meta cfcompat.UploadMetadata) error {
		input, err := cfcompat.BindingInput(meta, false)
		if err != nil {
			return err
		}
		return app.StageBindings(t.Context(), st, Principal{}, ref, input)
	}
	if err := store.Update(t.Context(), PartitionAll, func(st *State) error {
		for _, keep := range [][]string{{"secret_text", "secret_key"}, {"plain_text", "json", "secret_text", "secret_key"}} {
			if err := publish(st, cfcompat.UploadMetadata{Keep: keep}); err != nil {
				return err
			}
			env := st.Workers.Workers[ref.Worker].Environments[ref.Environment]
			version := workerapp.SnapshotVersion(workerTestWS, ref.Worker, ref.Environment, WorkerArtifact{}, env)
			svc := version.ServiceBindings["SVC"]
			if svc.Worker != target.ID || svc.GrantedBy == nil || svc.GrantedBy.User != "admin" {
				t.Fatalf("native service grant lost: %+v", svc)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.View(t.Context(), PartitionAll, func(st *State) error {
		for _, binding := range []cfcompat.Binding{
			{Name: "SVC", Type: "plain_text", Text: "conflict"},
			{Name: "SVC", Type: "service", Service: "binding-target"},
		} {
			if err := publish(st, cfcompat.UploadMetadata{Bindings: []cfcompat.Binding{binding}}); err == nil {
				t.Fatalf("accepted unauthorized replacement with %s", binding.Type)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var cleared WorkerEnvironment
	mustWorkspaceRequest(t, server, "PATCH", path, admin, `{"expected_revision":4,"service_bindings":{}}`, 200, &cleared)
	if len(cleared.ServiceBindings) != 0 {
		t.Fatal("explicit removal failed")
	}
}
