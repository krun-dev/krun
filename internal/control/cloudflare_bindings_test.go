package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/krun-dev/krun/internal/adapters/cfcompat"
	appconfig "github.com/krun-dev/krun/internal/config"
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

func TestCloudflarePreviewEnvNullRemovesAnyBindingKind(t *testing.T) {
	server, store, _ := cfTestServer(t)
	if err := store.View(t.Context(), PartitionAll, func(st *State) error {
		service := st.Workers.Workers["svc-a"]
		grant := domain.WorkerActor{User: "admin"}
		base := domain.WorkerEnvironment{
			Name:    domain.PreviewBaseName,
			Enabled: true,
			Variables: map[string]any{
				"DROP_TEXT": "v",
				"KEEP_TEXT": "ok",
				"DROP_JSON": map[string]any{"a": 1},
			},
			SecretVersions: map[string]string{
				"DROP_SECRET": "sec-1",
				"KEEP_SECRET": "sec-2",
			},
			R2Bindings: map[string]domain.WorkerR2Binding{
				"DROP_R2": {StoreID: "primary", BucketID: "b1", BucketName: "drop"},
				"KEEP_R2": {StoreID: "primary", BucketID: "b2", BucketName: "keep"},
			},
			HyperdriveBindings: map[string]string{
				"DROP_HD": "0123456789abcdef0123456789abcdef",
				"KEEP_HD": "fedcba9876543210fedcba9876543210",
			},
			ServiceBindings: map[string]domain.WorkerServiceBinding{
				"DROP_SVC": {Worker: "w-1", Service: "svc-1", Environment: "production", GrantedBy: &grant},
				"KEEP_SVC": {Worker: "w-2", Service: "svc-2", Environment: "production", GrantedBy: &grant},
			},
			VersionMetadata: "DROP_META",
			AssetsBinding:   "DROP_ASSETS",
		}
		service.PreviewBase = &base
		st.Workers.Workers["svc-a"] = service

		app := server.workerApplication(nil)
		app.Require = func(*domain.State, Principal, string, Target) error { return nil }
		p := Principal{User: domain.User{ID: "admin", Source: "local", Status: "active"}, Kind: "cli_session"}
		ref := workerapp.WorkerRef{Organization: "org-a", Workspace: workerTestWS, Worker: "svc-a", Environment: domain.PreviewBaseName}

		// Verify Preview creation deep-copies AssetsBinding and ServiceBindings from PreviewBase.
		created, _, err := app.WorkerEnvironmentCreate(t.Context(), st, p, ref, workerapp.WorkerEnvironmentCreateInput{Name: "pr-1"})
		if err != nil {
			return err
		}
		previewEnv := created.(domain.WorkerEnvironment)
		if previewEnv.AssetsBinding != "DROP_ASSETS" || previewEnv.ServiceBindings["KEEP_SVC"].GrantedBy == base.ServiceBindings["KEEP_SVC"].GrantedBy {
			t.Fatalf("preview did not deep-copy preview base bindings: %+v", previewEnv)
		}

		// Delete one binding of every kind via env: { name: null }.
		input, err := cfcompat.BindingInput(cfcompat.UploadMetadata{
			Env: map[string]*cfcompat.Binding{
				"DROP_TEXT":   nil,
				"DROP_JSON":   nil,
				"DROP_SECRET": nil,
				"DROP_R2":     nil,
				"DROP_HD":     nil,
				"DROP_SVC":    nil,
				"DROP_META":   nil,
				"DROP_ASSETS": nil,
			},
		}, true)
		if err != nil {
			return err
		}
		if err := app.StageBindings(t.Context(), st, p, ref, input); err != nil {
			return err
		}
		got := st.Workers.Workers["svc-a"].PreviewBase
		if _, ok := got.Variables["DROP_TEXT"]; ok {
			t.Fatalf("DROP_TEXT survived: %+v", got.Variables)
		}
		if _, ok := got.Variables["DROP_JSON"]; ok {
			t.Fatalf("DROP_JSON survived: %+v", got.Variables)
		}
		if got.Variables["KEEP_TEXT"] != "ok" {
			t.Fatalf("KEEP_TEXT lost: %+v", got.Variables)
		}
		if _, ok := got.SecretVersions["DROP_SECRET"]; ok || got.SecretVersions["KEEP_SECRET"] != "sec-2" {
			t.Fatalf("unexpected secrets: %+v", got.SecretVersions)
		}
		if _, ok := got.R2Bindings["DROP_R2"]; ok || got.R2Bindings["KEEP_R2"].BucketName != "keep" {
			t.Fatalf("unexpected R2 bindings: %+v", got.R2Bindings)
		}
		if _, ok := got.HyperdriveBindings["DROP_HD"]; ok || got.HyperdriveBindings["KEEP_HD"] != "fedcba9876543210fedcba9876543210" {
			t.Fatalf("unexpected Hyperdrive bindings: %+v", got.HyperdriveBindings)
		}
		if _, ok := got.ServiceBindings["DROP_SVC"]; ok || got.ServiceBindings["KEEP_SVC"].Service != "svc-2" {
			t.Fatalf("unexpected Service bindings: %+v", got.ServiceBindings)
		}
		if got.VersionMetadata != "" || got.AssetsBinding != "" {
			t.Fatalf("expected metadata and assets cleared, got meta=%q assets=%q", got.VersionMetadata, got.AssetsBinding)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestCloudflarePreviewDeploymentIncludesAllBindingTypes(t *testing.T) {
	server, store, _ := cfTestServer(t)
	const admin = "krun_cli_admin"
	committed := time.Now().UTC()
	if err := store.Update(t.Context(), PartitionAll, func(st *State) error {
		const previewInstance = "prv_prenv00000000000000000000001"
		service := st.Workers.Workers["svc-a"]
		service.Environments["pr-env"] = domain.WorkerEnvironment{Name: "pr-env", InstanceID: previewInstance, Enabled: true, ConfigRevision: 1, Hosts: []string{"pr-env-svc-a.workers.example"}, Variables: map[string]any{}, SecretVersions: map[string]string{}}
		service.PreviewRevision++
		st.Workers.Workers["svc-a"] = service
		st.Workers.Buckets["b1"] = domain.WorkerBucket{
			ID: "b1", Organization: workerTestWS, Name: "files", Store: "primary", Enabled: true, Revision: 1, Created: committed,
		}
		st.Workers.Artifacts["art-pr-1"] = domain.WorkerArtifact{
			ID: "art-pr-1", Organization: workerTestWS, State: "finalized", Profile: "default",
			ArchiveDigest: "a", ManifestDigest: "m", ModuleDigest: "d", CompatibilityDate: "2026-09-28", Created: committed,
		}
		st.Workers.SecretVersions["sv-1"] = domain.WorkerSecretVersion{
			ID: "sv-1", Organization: workerTestWS, Worker: "svc-a", Environment: "pr-env",
			Name: "TOKEN", ValueDigest: "digest", KeyVersion: "v1", CreatedBy: "admin", Created: committed,
		}
		if st.PendingWorkerSecrets == nil {
			st.PendingWorkerSecrets = map[string]domain.EncryptedWorkerSecret{}
		}
		st.PendingWorkerSecrets["sv-1"] = domain.EncryptedWorkerSecret{
			Version:    st.Workers.SecretVersions["sv-1"],
			Nonce:      make([]byte, 12),
			Ciphertext: make([]byte, 32),
		}
		st.Workers.Versions["ver-pr-1"] = domain.WorkerVersion{
			ID:                 "ver-pr-1",
			Organization:       workerTestWS,
			Worker:             "svc-a",
			Environment:        "pr-env",
			EnvInstanceID:      previewInstance,
			Artifact:           "art-pr-1",
			Profile:            "default",
			ArchiveDigest:      "a",
			ModuleDigest:       "d",
			CompatibilityDate:  "2026-09-28",
			Variables:          map[string]any{"PLAIN": "hello"},
			R2Bindings:         map[string]domain.WorkerR2Binding{"BUCKET": {StoreID: "primary", BucketID: "b1", BucketName: "files"}},
			HyperdriveBindings: map[string]string{"DB": "0123456789abcdef0123456789abcdef"},
			ServiceBindings:    map[string]domain.WorkerServiceBinding{"API": {Worker: "w-2", Service: "api", Environment: "production"}},
			VersionMetadata:    "META",
			AssetsBinding:      "ASSETS",
			SecretVersions:     map[string]string{"TOKEN": "sv-1"},
			Created:            committed,
		}
		st.Workers.Deployments["dep-pr-1"] = domain.WorkerDeployment{
			ID:           "dep-pr-1",
			Organization: workerTestWS,
			Worker:       "svc-a",
			Environment:  "pr-env",
			Version:      "ver-pr-1",
			Created:      committed,
			Expires:      committed.Add(time.Hour),
			Committed:    &committed,
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := postgresTestPool(store).Exec(t.Context(), `UPDATE krun_worker_deployments SET committed_at=now() WHERE deployment_id='dep-pr-1'`); err != nil {
		t.Fatal(err)
	}
	r := request(server, "GET", cfPrefix+"/accounts/"+workerTestWS+"/workers/workers/svc-a/previews/pr-env/deployments/latest", admin, "")
	if r.Code != 200 {
		t.Fatalf("status=%d body=%s", r.Code, r.Body.String())
	}
	var payload struct {
		Result struct {
			Env map[string]map[string]any `json:"env"`
		} `json:"result"`
	}
	if err := json.Unmarshal(r.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	for name, wantType := range map[string]string{
		"PLAIN":  "plain_text",
		"BUCKET": "r2_bucket",
		"DB":     "hyperdrive",
		"API":    "service",
		"META":   "version_metadata",
		"ASSETS": "assets",
		"TOKEN":  "secret_text",
	} {
		if got := payload.Result.Env[name]["type"]; got != wantType {
			t.Fatalf("binding %s type=%v, want %s (env=%+v)", name, got, wantType, payload.Result.Env)
		}
	}
}

func TestReviewMixedNull(t *testing.T) {
	server, store, _ := cfTestServer(t)
	ctx := t.Context()
	const admin = "krun_cli_admin"

	// Create a real second worker (for service binding resolution) and a real
	// Hyperdrive config (for hyperdrive binding validation).
	var target Resource
	mustWorkspaceRequest(t, server, "POST", "/api/v1/orgs/org-a/workspaces/"+workerTestWS+"/workers",
		admin, `{"name":"mixed-target"}`, 201, &target)
	const newHD = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	if _, err := postgresTestPool(store).Exec(ctx, `INSERT INTO krun_worker_hyperdrive_configs
		(config_id, org_id, name, scheme, host, port, database_name, user_name, secret_id, key_version, value_digest, ciphertext, nonce, revision, created_at)
		VALUES ($1,$2,'hd-new','postgresql','db.internal',5432,'app','user','sec-hd','v1','digest',$3,$4,1,now())`,
		newHD, workerTestWS, make([]byte, 32), make([]byte, 12)); err != nil {
		t.Fatal(err)
	}

	if err := store.View(ctx, PartitionAll, func(st *State) error {
		service := st.Workers.Workers["svc-a"]
		originalGrant := domain.WorkerActor{User: "original-granter"}
		base := domain.WorkerEnvironment{
			Name:    domain.PreviewBaseName,
			Enabled: true,
			Variables: map[string]any{
				"DROP_TEXT": "v",
				"KEEP_TEXT": "ok",
				"DROP_JSON": map[string]any{"a": 1},
			},
			SecretVersions: map[string]string{
				"DROP_SECRET": "sec-1",
				"KEEP_SECRET": "sec-2",
			},
			R2Bindings: map[string]domain.WorkerR2Binding{
				"DROP_R2": {StoreID: "primary", BucketID: "b1", BucketName: "drop"},
				"KEEP_R2": {StoreID: "primary", BucketID: "b2", BucketName: "keep"},
			},
			HyperdriveBindings: map[string]string{
				"DROP_HD": "0123456789abcdef0123456789abcdef",
				"KEEP_HD": "fedcba9876543210fedcba9876543210",
			},
			ServiceBindings: map[string]domain.WorkerServiceBinding{
				"DROP_SVC": {Worker: "w-1", Service: "svc-1", Environment: "production", GrantedBy: &originalGrant},
				"KEEP_SVC": {Worker: "w-2", Service: "svc-2", Environment: "production", GrantedBy: &originalGrant},
			},
			VersionMetadata: "DROP_META",
			AssetsBinding:   "DROP_ASSETS",
		}
		service.PreviewBase = &base
		st.Workers.Workers["svc-a"] = service

		app := server.workerApplication(nil)
		app.Require = func(*domain.State, Principal, string, Target) error { return nil }
		p := Principal{User: st.Users["admin"], Kind: "cli_session"}
		ref := workerapp.WorkerRef{Organization: "org-a", Workspace: workerTestWS, Worker: "svc-a", Environment: domain.PreviewBaseName}

		app.Config.Workers.SecretsActiveKey = "v1"
		app.Config.Workers.ObjectStorage = &appconfig.WorkerObjectStorageConfig{CursorKey: "test"}
		st.Workers.Buckets["b3"] = domain.WorkerBucket{ID: "b3", Store: "primary", Name: "new-bucket", Enabled: true, Organization: workerTestWS}

		// Mixed delete + add across R2, Hyperdrive, and Service bindings in one patch.
		input, err := cfcompat.BindingInput(cfcompat.UploadMetadata{Env: map[string]*cfcompat.Binding{
			"DROP_R2":  nil,
			"ADD_R2":   {Type: "r2_bucket", BucketName: "new-bucket"},
			"DROP_HD":  nil,
			"ADD_HD":   {Type: "hyperdrive", ID: newHD},
			"DROP_SVC": nil,
			"ADD_SVC":  {Type: "service", Service: "mixed-target"},
		}}, true)
		if err != nil {
			t.Fatalf("BindingInput mixed: %v", err)
		}
		if err := app.StageBindings(ctx, st, p, ref, input); err != nil {
			t.Fatalf("StageBindings mixed: %v", err)
		}
		got := st.Workers.Workers["svc-a"].PreviewBase
		if _, ok := got.R2Bindings["DROP_R2"]; ok {
			t.Errorf("DROP_R2 should be deleted; got=%v", got.R2Bindings)
		}
		if _, ok := got.R2Bindings["KEEP_R2"]; !ok {
			t.Errorf("omitted KEEP_R2 lost on mixed patch; remaining=%v", got.R2Bindings)
		}
		if got.R2Bindings["ADD_R2"].BucketName != "new-bucket" {
			t.Errorf("ADD_R2 not added; got=%v", got.R2Bindings)
		}
		if _, ok := got.HyperdriveBindings["DROP_HD"]; ok {
			t.Errorf("DROP_HD should be deleted; got=%v", got.HyperdriveBindings)
		}
		if got.HyperdriveBindings["KEEP_HD"] != "fedcba9876543210fedcba9876543210" || got.HyperdriveBindings["ADD_HD"] != newHD {
			t.Errorf("unexpected hyperdrive bindings after mixed patch: %v", got.HyperdriveBindings)
		}
		if _, ok := got.ServiceBindings["DROP_SVC"]; ok {
			t.Errorf("DROP_SVC should be deleted; got=%v", got.ServiceBindings)
		}
		keptSvc, ok := got.ServiceBindings["KEEP_SVC"]
		if !ok || keptSvc.GrantedBy == nil || keptSvc.GrantedBy.User != "original-granter" {
			t.Errorf("KEEP_SVC lost or had GrantedBy overwritten: %+v", keptSvc)
		}
		if got.ServiceBindings["ADD_SVC"].Worker != target.ID {
			t.Errorf("ADD_SVC not resolved: got %+v, want worker %s", got.ServiceBindings["ADD_SVC"], target.ID)
		}

		// Cross-type merge-patch replacement: turning KEEP_R2 into plain_text must
		// clear its old R2 entry without triggering a duplicate-binding error.
		replaceInput, err := cfcompat.BindingInput(cfcompat.UploadMetadata{Env: map[string]*cfcompat.Binding{
			"KEEP_R2": {Type: "plain_text", Text: "now-plain"},
		}}, true)
		if err != nil {
			t.Fatalf("BindingInput cross-type: %v", err)
		}
		if err := app.StageBindings(ctx, st, p, ref, replaceInput); err != nil {
			t.Fatalf("StageBindings cross-type: %v", err)
		}
		got = st.Workers.Workers["svc-a"].PreviewBase
		if _, ok := got.R2Bindings["KEEP_R2"]; ok {
			t.Errorf("old KEEP_R2 binding remained after cross-type replacement: %v", got.R2Bindings)
		}
		if got.Variables["KEEP_R2"] != "now-plain" {
			t.Errorf("expected KEEP_R2 plain variable after cross-type replacement, got %v", got.Variables["KEEP_R2"])
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestReviewKeepHyperdriveProductionUploadNoPanic(t *testing.T) {
	server, store, _ := cfTestServer(t)
	ctx := t.Context()

	if err := store.View(ctx, PartitionAll, func(st *State) error {
		service := st.Workers.Workers["svc-a"]
		prod := service.Environments["production"]
		prod.HyperdriveBindings = map[string]string{
			"DB": "fedcba9876543210fedcba9876543210",
		}
		prod.R2Bindings = map[string]domain.WorkerR2Binding{
			"ASSETS_BUCKET": {StoreID: "primary", BucketID: "b1", BucketName: "existing"},
		}
		service.Environments["production"] = prod
		st.Workers.Workers["svc-a"] = service

		app := server.workerApplication(nil)
		app.Require = func(*domain.State, Principal, string, Target) error { return nil }
		p := Principal{User: st.Users["admin"], Kind: "cli_session"}
		ref := workerapp.WorkerRef{Organization: "org-a", Workspace: workerTestWS, Worker: "svc-a", Environment: "production"}

		// Production upload (preview=false) keeping hyperdrive & r2_bucket with no new bindings declared.
		input, err := cfcompat.BindingInput(cfcompat.UploadMetadata{
			Keep: []string{"hyperdrive", "r2_bucket"},
		}, false)
		if err != nil {
			return err
		}
		if err := app.StageBindings(ctx, st, p, ref, input); err != nil {
			return err
		}
		got := st.Workers.Workers["svc-a"].Environments["production"]
		if got.HyperdriveBindings["DB"] != "fedcba9876543210fedcba9876543210" {
			t.Fatalf("expected existing Hyperdrive binding preserved, got %v", got.HyperdriveBindings)
		}
		if got.R2Bindings["ASSETS_BUCKET"].BucketName != "existing" {
			t.Fatalf("expected existing R2 binding preserved, got %v", got.R2Bindings)
		}

		// When an environment starts with no Hyperdrive bindings, keeping empty preserves nil serialization.
		prod = st.Workers.Workers["svc-a"].Environments["production"]
		prod.HyperdriveBindings = nil
		st.Workers.Workers["svc-a"].Environments["production"] = prod
		emptyInput, err := cfcompat.BindingInput(cfcompat.UploadMetadata{Keep: []string{"hyperdrive"}}, false)
		if err != nil {
			return err
		}
		if err := app.StageBindings(ctx, st, p, ref, emptyInput); err != nil {
			return err
		}
		if got := st.Workers.Workers["svc-a"].Environments["production"].HyperdriveBindings; got != nil {
			t.Fatalf("expected nil HyperdriveBindings when none exist, got %#v", got)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestReviewR2MergedLimitEnforced(t *testing.T) {
	server, store, _ := cfTestServer(t)
	ctx := t.Context()

	if err := store.View(ctx, PartitionAll, func(st *State) error {
		service := st.Workers.Workers["svc-a"]
		r2 := make(map[string]domain.WorkerR2Binding, 100)
		for i := range 100 {
			name := fmt.Sprintf("R2_%03d", i)
			r2[name] = domain.WorkerR2Binding{StoreID: "primary", BucketID: fmt.Sprintf("b-%03d", i), BucketName: fmt.Sprintf("bucket-%03d", i)}
		}
		base := domain.WorkerEnvironment{
			Name:           domain.PreviewBaseName,
			Enabled:        true,
			Variables:      map[string]any{},
			SecretVersions: map[string]string{},
			R2Bindings:     r2,
		}
		service.PreviewBase = &base
		st.Workers.Workers["svc-a"] = service

		app := server.workerApplication(nil)
		app.Require = func(*domain.State, Principal, string, Target) error { return nil }
		app.Config.Workers.ObjectStorage = &appconfig.WorkerObjectStorageConfig{CursorKey: "test"}
		st.Workers.Buckets["b-new"] = domain.WorkerBucket{ID: "b-new", Store: "primary", Name: "new-bucket", Enabled: true, Organization: workerTestWS}
		p := Principal{User: st.Users["admin"], Kind: "cli_session"}
		ref := workerapp.WorkerRef{Organization: "org-a", Workspace: workerTestWS, Worker: "svc-a", Environment: domain.PreviewBaseName}

		// Adding a 101st R2 binding via Preview PATCH must be rejected.
		overInput, err := cfcompat.BindingInput(cfcompat.UploadMetadata{
			Env: map[string]*cfcompat.Binding{"R2_EXTRA": {Type: "r2_bucket", BucketName: "new-bucket"}},
		}, true)
		if err != nil {
			return err
		}
		err = app.StageBindings(ctx, st, p, ref, overInput)
		var prob *domain.APIError
		if !errors.As(err, &prob) || prob.Code != "WORKER_BINDINGS_INVALID" {
			t.Fatalf("expected WORKER_BINDINGS_INVALID for 101 R2 bindings, got err=%v", err)
		}

		// Replacing 1 existing binding while adding 1 new binding keeps the total at 100 and succeeds.
		okInput, err := cfcompat.BindingInput(cfcompat.UploadMetadata{
			Env: map[string]*cfcompat.Binding{
				"R2_000":   nil,
				"R2_EXTRA": {Type: "r2_bucket", BucketName: "new-bucket"},
			},
		}, true)
		if err != nil {
			return err
		}
		if err := app.StageBindings(ctx, st, p, ref, okInput); err != nil {
			return err
		}
		if got := len(st.Workers.Workers["svc-a"].PreviewBase.R2Bindings); got != 100 {
			t.Fatalf("expected 100 R2 bindings after 1-for-1 replacement, got %d", got)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
