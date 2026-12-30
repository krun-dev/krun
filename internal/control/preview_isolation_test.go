package control

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/krun-dev/krun/internal/domain"
	workerapp "github.com/krun-dev/krun/internal/workers"
)

func TestWorkerRecreatedPreviewIsolation(t *testing.T) {
	s, store, base := workerTestServer(t)
	b := seedWorkerBuild(t, s, store, base)
	ctx := t.Context()
	path := base + "/environments/fix-demo"
	const admin = "krun_cli_admin"
	r := request(s, "POST", path+"/deployments", admin, `{"build_id":"`+b.ID+`","expected_revision":0,"idempotency_key":"before"}`)
	var op WorkerOperation
	if r.Code != 202 || json.Unmarshal(r.Body.Bytes(), &op) != nil || op.Version == "" {
		t.Fatal(r.Code, r.Body.String())
	}
	if err := store.Mutate(ctx, PartitionAll, PartitionWorkers, func(st *State) error {
		op.Organization = op.Workspace
		addOperationTestPlacement(st, op)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	claim, ok, err := store.ClaimOperation(ctx, op.ID, "replica-a")
	if !ok || err != nil {
		t.Fatal(ok, err)
	}
	if ok, err = store.CommitOperation(ctx, claim); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if _, err := postgresTestPool(store).Exec(ctx, `UPDATE krun_worker_operations SET resource_generation=5,resource_pool='default',resource_epoch=(SELECT value FROM krun_meta WHERE key='worker_config_epoch') WHERE operation_id=$1`, op.ID); err != nil {
		t.Fatal(err)
	}
	if err := confirmOperationAtCurrentEpoch(store, ctx, op.ID, "default", 5); err != nil {
		t.Fatal(err)
	}
	if r := request(s, "GET", path+"/history", admin, ""); r.Code != 200 || !strings.Contains(r.Body.String(), op.Version) {
		t.Fatal("missing initial history", r.Code, r.Body.String())
	}
	previews := cfPrefix + "/accounts/" + workerTestWS + "/workers/workers/svc-a/previews"
	if r := request(s, "DELETE", previews+"/fix-demo", admin, ""); r.Code != 200 {
		t.Fatal(r.Code, r.Body.String())
	}
	if r := request(s, "GET", path+"/history", admin, ""); r.Code != 404 {
		t.Errorf("history of deleted preview returned %d", r.Code)
	}
	if r := request(s, "GET", base+"/versions/"+op.Version, admin, ""); r.Code != 404 {
		t.Errorf("version of deleted preview returned %d", r.Code)
	}
	if r := request(s, "GET", base+"/versions?environment=fix-demo", admin, ""); r.Code != 200 || strings.Contains(r.Body.String(), op.Version) {
		t.Errorf("deleted preview version still listed: status=%d body=%s", r.Code, r.Body.String())
	}
	if r := request(s, "POST", previews, admin, `{"name":"fix-demo"}`); r.Code != 200 {
		t.Fatal(r.Code, r.Body.String())
	}
	if r := request(s, "GET", path+"/history", admin, ""); r.Code != 200 || strings.Contains(r.Body.String(), op.Version) {
		t.Error("prior preview history visible", r.Code, r.Body.String())
	}
	if r := request(s, "GET", base+"/versions?environment=fix-demo", admin, ""); r.Code != 200 || strings.Contains(r.Body.String(), op.Version) {
		t.Error("prior preview version visible", r.Code, r.Body.String())
	}
	if r := request(s, "GET", base+"/versions/"+op.Version, admin, ""); r.Code != 404 {
		t.Errorf("prior preview version detail returned %d", r.Code)
	}
	r = request(s, "POST", path+"/deployments", admin, `{"version_id":"`+op.Version+`","expected_revision":1,"idempotency_key":"republish"}`)
	if r.Code != 404 {
		t.Errorf("republish prior preview version returned %d: %s", r.Code, r.Body.String())
	}
	r = request(s, "POST", path+"/rollbacks", admin, `{"version_id":"`+op.Version+`","expected_revision":1,"idempotency_key":"after"}`)
	if r.Code != 404 {
		t.Errorf("rollback to deleted preview returned %d: %s", r.Code, r.Body.String())
	}
}

func TestCloudflarePreviewInstanceIDDualReadAndRecreation(t *testing.T) {
	s, _, _ := workerTestServer(t)
	const admin = "krun_cli_admin"
	previews := cfPrefix + "/accounts/" + workerTestWS + "/workers/workers/svc-a/previews"

	var first struct {
		Result struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"result"`
	}
	r := request(s, "POST", previews, admin, `{"name":"dual-demo"}`)
	if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &first) != nil {
		t.Fatalf("create preview: status=%d body=%s", r.Code, r.Body.String())
	}
	if first.Result.Name != "dual-demo" || first.Result.ID == "" || first.Result.ID == first.Result.Name {
		t.Fatalf("expected opaque preview instance_id, got %+v", first.Result)
	}

	// Both instance_id and legacy name resolve the same preview.
	for _, ref := range []string{first.Result.ID, first.Result.Name} {
		if r := request(s, "GET", previews+"/"+ref, admin, ""); r.Code != 200 || !strings.Contains(r.Body.String(), first.Result.ID) {
			t.Fatalf("GET preview by %q failed: status=%d body=%s", ref, r.Code, r.Body.String())
		}
	}

	// Delete by instance_id (Wrangler path).
	if r := request(s, "DELETE", previews+"/"+first.Result.ID, admin, ""); r.Code != 200 {
		t.Fatalf("DELETE preview by instance_id: status=%d body=%s", r.Code, r.Body.String())
	}

	// Recreate with the same name: must get a new instance_id, and the stale ID must 404.
	var second struct {
		Result struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"result"`
	}
	r = request(s, "POST", previews, admin, `{"name":"dual-demo"}`)
	if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &second) != nil {
		t.Fatalf("recreate preview: status=%d body=%s", r.Code, r.Body.String())
	}
	if second.Result.ID == "" || second.Result.ID == first.Result.ID {
		t.Fatalf("recreated preview reused instance_id: first=%q second=%q", first.Result.ID, second.Result.ID)
	}
	if r := request(s, "GET", previews+"/"+first.Result.ID, admin, ""); r.Code != 404 {
		t.Fatalf("stale instance_id should 404, got %d: %s", r.Code, r.Body.String())
	}
	// Legacy name delete still works (krun CLI compatibility).
	if r := request(s, "DELETE", previews+"/dual-demo", admin, ""); r.Code != 200 {
		t.Fatalf("DELETE preview by name: status=%d body=%s", r.Code, r.Body.String())
	}
}

func TestReviewOldIDResolution(t *testing.T) {
	s, _, _ := workerTestServer(t)
	const admin = "krun_cli_admin"
	previews := cfPrefix + "/accounts/" + workerTestWS + "/workers/workers/svc-a/previews"

	var first struct {
		Result struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"result"`
	}
	r := request(s, "POST", previews, admin, `{"name":"dual-demo"}`)
	if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &first) != nil {
		t.Fatalf("create preview: status=%d body=%s", r.Code, r.Body.String())
	}
	if first.Result.Name != "dual-demo" || !strings.HasPrefix(first.Result.ID, "prv_") || first.Result.ID == first.Result.Name {
		t.Fatalf("expected prv_-namespaced preview instance_id, got %+v", first.Result)
	}

	// Both instance_id and legacy name resolve the same preview.
	for _, ref := range []string{first.Result.ID, first.Result.Name} {
		if r := request(s, "GET", previews+"/"+ref, admin, ""); r.Code != 200 || !strings.Contains(r.Body.String(), first.Result.ID) {
			t.Fatalf("GET preview by %q failed: status=%d body=%s", ref, r.Code, r.Body.String())
		}
	}

	// Delete by instance_id (Wrangler path).
	if r := request(s, "DELETE", previews+"/"+first.Result.ID, admin, ""); r.Code != 200 {
		t.Fatalf("DELETE preview by instance_id: status=%d body=%s", r.Code, r.Body.String())
	}

	// Reusing a deleted instance_id as a Preview name must be rejected because
	// prv_ IDs and valid Preview names occupy disjoint namespaces.
	r = request(s, "POST", previews, admin, `{"name":"`+first.Result.ID+`"}`)
	if r.Code != 422 {
		t.Fatalf("expected 422 when reusing instance_id as preview name, got status=%d body=%s", r.Code, r.Body.String())
	}
	if r := request(s, "GET", previews+"/"+first.Result.ID, admin, ""); r.Code != 404 {
		t.Fatalf("stale ID must remain 404, got status=%d body=%s", r.Code, r.Body.String())
	}
}

func TestReviewInFlightDeleteRecreatedPreview(t *testing.T) {
	s, store, _ := workerTestServer(t)
	ctx := t.Context()
	const admin = "krun_cli_admin"
	previews := cfPrefix + "/accounts/" + workerTestWS + "/workers/workers/svc-a/previews"

	var first, second struct {
		Result struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"result"`
	}
	// T1: Create demo -> prv_A.
	r := request(s, "POST", previews, admin, `{"name":"demo"}`)
	if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &first) != nil {
		t.Fatalf("create first preview: status=%d body=%s", r.Code, r.Body.String())
	}
	// Simulate Request A already having resolved prv_A -> environment "demo"
	// with ExpectedInstanceID pinned to prv_A.
	inFlightRef := workerapp.WorkerRef{
		Organization:       "org-a",
		Workspace:          workerTestWS,
		Worker:             "svc-a",
		Environment:        "demo",
		ExpectedInstanceID: first.Result.ID,
	}

	// T2-T3: Request B deletes demo (prv_A) and recreates demo -> prv_B.
	if r := request(s, "DELETE", previews+"/"+first.Result.ID, admin, ""); r.Code != 200 {
		t.Fatalf("delete first preview: status=%d body=%s", r.Code, r.Body.String())
	}
	r = request(s, "POST", previews, admin, `{"name":"demo"}`)
	if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &second) != nil {
		t.Fatalf("recreate preview: status=%d body=%s", r.Code, r.Body.String())
	}
	if second.Result.ID == "" || second.Result.ID == first.Result.ID {
		t.Fatalf("expected distinct recreated instance_id: first=%q second=%q", first.Result.ID, second.Result.ID)
	}

	// T4: In-flight Request A resumes DELETE, StageBindings, VersionUpload,
	// and DeploymentCreate against the latest state -> all must reject with 404.
	if err := store.Mutate(ctx, PartitionAll, PartitionWorkers, func(st *State) error {
		app := s.workerApplication(nil)
		p := Principal{User: st.Users["admin"], Kind: "cli_session"}
		target := Target{Kind: "worker", ID: "svc-a", Organization: "org-a", Workspace: workerTestWS, Environment: "demo"}

		checkNotFound := func(label string, err error) {
			t.Helper()
			var prob *domain.APIError
			if !errors.As(err, &prob) || prob.HTTPStatus() != 404 {
				t.Fatalf("%s with stale ExpectedInstanceID=%s: got err=%v, want 404", label, first.Result.ID, err)
			}
		}
		_, _, err := app.WorkerEnvironmentDelete(ctx, st, p, inFlightRef)
		checkNotFound("WorkerEnvironmentDelete", err)

		err = app.StageBindings(ctx, st, p, inFlightRef, workerapp.BindingsInput{Variables: map[string]any{"X": "1"}})
		checkNotFound("StageBindings", err)

		_, _, err = app.WorkerVersionUpload(ctx, st, p, inFlightRef, workerapp.WorkerVersionUploadInput{Artifact: "art-1", Key: "k1"})
		checkNotFound("WorkerVersionUpload", err)

		_, _, err = app.WorkerDeploymentCreate(ctx, st, p, inFlightRef, target, "demo", "publish", workerapp.WorkerDeploymentCreateInput{Version: "v1", Revision: 0, Key: "k2"})
		checkNotFound("WorkerDeploymentCreate", err)
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// T5: prv_B must still exist and answer 200.
	if r := request(s, "GET", previews+"/"+second.Result.ID, admin, ""); r.Code != 200 || !strings.Contains(r.Body.String(), second.Result.ID) {
		t.Fatalf("recreated preview prv_B was clobbered: status=%d body=%s", r.Code, r.Body.String())
	}
}

func TestRecreatedPreviewDoesNotHitStaleIdempotency(t *testing.T) {
	s, store, base := workerTestServer(t)
	b := seedWorkerBuild(t, s, store, base)
	ctx := t.Context()
	const admin = "krun_cli_admin"
	previews := cfPrefix + "/accounts/" + workerTestWS + "/workers/workers/svc-a/previews"

	createPreview := func() string {
		t.Helper()
		var out struct {
			Result struct {
				ID string `json:"id"`
			} `json:"result"`
		}
		r := request(s, "POST", previews, admin, `{"name":"idem-demo"}`)
		if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &out) != nil || out.Result.ID == "" {
			t.Fatalf("create preview: status=%d body=%s", r.Code, r.Body.String())
		}
		return out.Result.ID
	}

	firstID := createPreview()
	var firstVersionID string
	if err := store.Mutate(ctx, PartitionAll, PartitionWorkers, func(st *State) error {
		app := s.workerApplication(nil)
		p := Principal{User: st.Users["admin"], Kind: "cli_session"}
		ref := workerapp.WorkerRef{
			Organization: "org-a", Workspace: workerTestWS, Worker: "svc-a",
			Environment: "idem-demo", ExpectedInstanceID: firstID,
		}
		out, _, err := app.WorkerVersionUpload(ctx, st, p, ref, workerapp.WorkerVersionUploadInput{
			Build: b.ID, Key: "shared-idem-key",
		})
		if err != nil {
			return err
		}
		firstVersionID = out.(domain.WorkerVersion).ID
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Delete and recreate idem-demo -> new instance ID.
	if r := request(s, "DELETE", previews+"/"+firstID, admin, ""); r.Code != 200 {
		t.Fatalf("delete preview: status=%d body=%s", r.Code, r.Body.String())
	}
	secondID := createPreview()
	if secondID == firstID {
		t.Fatalf("expected distinct recreated preview ID, got %q", secondID)
	}

	if err := store.Mutate(ctx, PartitionAll, PartitionWorkers, func(st *State) error {
		app := s.workerApplication(nil)
		p := Principal{User: st.Users["admin"], Kind: "cli_session"}

		// 1) Stale retry pinned to firstID with the same idempotency key must 404 before idempotency replay.
		staleRef := workerapp.WorkerRef{
			Organization: "org-a", Workspace: workerTestWS, Worker: "svc-a",
			Environment: "idem-demo", ExpectedInstanceID: firstID,
		}
		_, _, err := app.WorkerVersionUpload(ctx, st, p, staleRef, workerapp.WorkerVersionUploadInput{
			Build: b.ID, Key: "shared-idem-key",
		})
		var prob *domain.APIError
		if !errors.As(err, &prob) || prob.HTTPStatus() != 404 {
			t.Fatalf("stale idempotent retry against deleted preview must 404, got err=%v", err)
		}

		// 2) Fresh upload on the recreated preview with the same idempotency key must create a new version for secondID.
		newRef := workerapp.WorkerRef{
			Organization: "org-a", Workspace: workerTestWS, Worker: "svc-a",
			Environment: "idem-demo", ExpectedInstanceID: secondID,
		}
		out, _, err := app.WorkerVersionUpload(ctx, st, p, newRef, workerapp.WorkerVersionUploadInput{
			Build: b.ID, Key: "shared-idem-key",
		})
		if err != nil {
			t.Fatalf("fresh upload on recreated preview failed: %v", err)
		}
		secondVersion := out.(domain.WorkerVersion)
		if secondVersion.ID == firstVersionID || secondVersion.EnvInstanceID != secondID {
			t.Fatalf("recreated preview hit stale idempotency or wrong instance: v1=%q v2=%+v wantInst=%q", firstVersionID, secondVersion, secondID)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestReplayProductionAcrossScopeUpgrade(t *testing.T) {
	server, store, base := workerTestServer(t)
	b := seedWorkerBuild(t, server, store, base)
	ctx := t.Context()
	path := base + "/environments/production/versions"
	body := `{"build_id":"` + b.ID + `","idempotency_key":"rolling-retry"}`
	upload := func() (int, string) {
		t.Helper()
		r := request(server, "POST", path, "krun_cli_admin", body)
		var v domain.WorkerVersion
		if (r.Code != 201 && r.Code != 200) || json.Unmarshal(r.Body.Bytes(), &v) != nil || v.ID == "" {
			t.Fatal(r.Code, r.Body.String())
		}
		return r.Code, v.ID
	}
	_, first := upload()
	// Verify durable key format matches dev (6023441) before 0010.
	pool := postgresTestPool(store)
	var oldKey string
	err := pool.QueryRow(ctx, `UPDATE krun_worker_idempotency
		SET idem_key=regexp_replace(idem_key,'/version-upload/[^/]+/', '/version-upload/production/')
		WHERE target_id=$1 RETURNING idem_key`, first).Scan(&oldKey)
	if err != nil || !strings.HasSuffix(oldKey, "/version-upload/production/rolling-retry") {
		t.Fatal(err, oldKey)
	}
	status, second := upload()
	if first != second || status != 200 {
		t.Errorf("same request across upgrade: status %d, original %s, retry %s", status, first, second)
	}
}

func TestUploadCommitAfterPreviewRecreation(t *testing.T) {
	server, store, base := workerTestServer(t)
	b := seedWorkerBuild(t, server, store, base)
	ctx := t.Context()
	const admin = "krun_cli_admin"
	path := cfPrefix + "/accounts/" + workerTestWS + "/workers/workers/svc-a/previews"
	create := func() string {
		t.Helper()
		var data struct {
			Result struct {
				ID string `json:"id"`
			} `json:"result"`
		}
		r := request(server, "POST", path, admin, `{"name":"upload-race"}`)
		if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &data) != nil || data.Result.ID == "" {
			t.Fatal(r.Code, r.Body.String())
		}
		return data.Result.ID
	}
	first := create()
	var second, version string
	err := store.Mutate(ctx, PartitionAll, PartitionWorkers, func(st *State) error {
		app := server.workerApplication(nil)
		p := Principal{User: st.Users["admin"], Kind: "cli_session"}
		ref := workerapp.WorkerRef{Organization: "org-a", Workspace: workerTestWS, Worker: "svc-a", Environment: "upload-race", ExpectedInstanceID: first}
		out, _, err := app.WorkerVersionUpload(ctx, st, p, ref, workerapp.WorkerVersionUploadInput{Build: b.ID, Key: "late-version"})
		if err != nil {
			t.Fatal(err)
		}
		v := out.(domain.WorkerVersion)
		if v.EnvInstanceID != first {
			t.Fatal("version not pinned to original instance")
		}
		version = v.ID
		// Interleave a second writer after service validation but before persistWorkers.
		if r := request(server, "DELETE", path+"/"+first, admin, ""); r.Code != 200 {
			t.Fatal(r.Code, r.Body.String())
		}
		second = create()
		if first == second {
			t.Fatal("expected distinct instances")
		}
		return nil
	})
	var prob *domain.APIError
	if !errors.As(err, &prob) || (prob.HTTPStatus() != 409 && prob.HTTPStatus() != 404) {
		t.Errorf("old upload should not commit to a replaced environment, got %v", err)
	}
	list := request(server, "GET", base+"/versions?environment=upload-race", admin, "")
	if list.Code != 200 {
		t.Fatal(list.Code, list.Body.String())
	}
	if strings.Contains(list.Body.String(), version) {
		t.Errorf("old version listed under recreated Preview")
	}
	if got := request(server, "GET", base+"/versions/"+version, admin, ""); got.Code != 404 {
		t.Errorf("GET old version returned %d", got.Code)
	}
}

func TestConfigurationCommitAfterPreviewRecreation(t *testing.T) {
	server, store, base := workerTestServer(t)
	ctx := t.Context()
	const admin = "krun_cli_admin"
	path := cfPrefix + "/accounts/" + workerTestWS + "/workers/workers/svc-a/previews"
	create := func() string {
		t.Helper()
		var data struct {
			Result struct {
				ID string `json:"id"`
			} `json:"result"`
		}
		r := request(server, "POST", path, admin, `{"name":"config-race"}`)
		if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &data) != nil || data.Result.ID == "" {
			t.Fatal(r.Code, r.Body.String())
		}
		return data.Result.ID
	}
	first := create()
	var second, configID string
	err := store.Mutate(ctx, PartitionAll, PartitionWorkers, func(st *State) error {
		app := server.workerApplication(nil)
		p := Principal{User: st.Users["admin"], Kind: "cli_session"}
		ref := workerapp.WorkerRef{Organization: "org-a", Workspace: workerTestWS, Worker: "svc-a", Environment: "config-race", ExpectedInstanceID: first}
		out, _, err := app.WorkerConfigurationCreate(ctx, st, p, ref, workerapp.WorkerConfigurationCreateInput{Name: "saved-before-recreate", Revision: 1, Key: "late-config"})
		if err != nil {
			t.Fatal(err)
		}
		configID = out.(domain.WorkerConfiguration).ID
		// Interleave a second writer after service validation but before persistWorkers.
		if r := request(server, "DELETE", path+"/"+first, admin, ""); r.Code != 200 {
			t.Fatal(r.Code, r.Body.String())
		}
		second = create()
		if first == second {
			t.Fatal("expected distinct instances")
		}
		return nil
	})
	var prob *domain.APIError
	if !errors.As(err, &prob) || (prob.HTTPStatus() != 409 && prob.HTTPStatus() != 404) {
		t.Errorf("old configuration should not commit to a replaced environment, got %v", err)
	}
	list := request(server, "GET", base+"/environments/config-race/configurations", admin, "")
	if list.Code != 200 {
		t.Fatal(list.Code, list.Body.String())
	}
	if strings.Contains(list.Body.String(), configID) {
		t.Errorf("old configuration listed under recreated Preview")
	}
}

func TestConcurrentConfigurationSavesNoDeadlock(t *testing.T) {
	server, store, base := workerTestServer(t)
	ctx := t.Context()
	pool := postgresTestPool(store)
	// Hold a table SHARE lock so both requests reach their initial FOR SHARE
	// guard on krun_worker_environments before either proceeds; previously
	// upgrading FOR SHARE -> UPDATE deadlocked with SQLSTATE 40P01.
	barrier, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer barrier.Rollback(ctx)
	if _, err = barrier.Exec(ctx, "LOCK TABLE krun_worker_environments IN SHARE MODE"); err != nil {
		t.Fatal(err)
	}
	type result struct {
		code int
		body string
	}
	done := make(chan result, 2)
	for i := 1; i <= 2; i++ {
		go func(n int) {
			body := fmt.Sprintf(`{"name":"snapshot-%d","expected_configuration_revision":1,"idempotency_key":"save-%d"}`, n, n)
			r := request(server, "POST", base+"/environments/fix-demo/configurations", "krun_cli_admin", body)
			done <- result{r.Code, r.Body.String()}
		}(i)
	}
	time.Sleep(150 * time.Millisecond)
	if err := barrier.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		select {
		case r := <-done:
			if r.code != 201 {
				t.Errorf("expected 201 for concurrent configuration snapshot, got %d %s", r.code, r.body)
			}
		case <-time.After(8 * time.Second):
			t.Fatal("save timeout")
		}
	}
}

func TestPreviewDeletionDuringPublishValidation(t *testing.T) {
	server, store, base := workerTestServer(t)
	build := seedWorkerBuild(t, server, store, base)
	ctx := t.Context()
	const admin = "krun_cli_admin"
	previews := cfPrefix + "/accounts/" + workerTestWS + "/workers/workers/svc-a/previews"
	pool := postgresTestPool(store)
	var original string
	err := pool.QueryRow(ctx, `SELECT instance_id FROM krun_worker_environments
		WHERE worker_id='svc-a' AND env_name='fix-demo'`).Scan(&original)
	if err != nil {
		t.Fatal(err)
	}

	// Pause DELETE after WorkerBusy and before it locks the worker row. This
	// statement trigger and its advisory lock are scoped to the test schema.
	_, err = pool.Exec(ctx, `CREATE FUNCTION pause_preview_change() RETURNS trigger LANGUAGE plpgsql AS $barrier$
		BEGIN
			PERFORM pg_advisory_xact_lock(TG_RELID::bigint);
			RETURN NULL;
		END $barrier$;
		CREATE TRIGGER wait_at_preview_change BEFORE UPDATE OF preview_revision ON krun_workers
		FOR EACH STATEMENT EXECUTE FUNCTION pause_preview_change()`)
	if err != nil {
		t.Fatal(err)
	}
	barrier, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer barrier.Rollback(ctx)
	if _, err := barrier.Exec(ctx, "SELECT pg_advisory_xact_lock('krun_workers'::regclass::oid::bigint)"); err != nil {
		t.Fatal(err)
	}

	deleted := make(chan int, 1)
	go func() {
		deleted <- request(server, "DELETE", previews+"/"+original, admin, "").Code
	}()
	for deadline := time.Now().Add(5 * time.Second); ; {
		var waiting bool
		err := barrier.QueryRow(ctx, `SELECT EXISTS(SELECT FROM pg_locks
			WHERE locktype='advisory' AND objid='krun_workers'::regclass::oid AND NOT granted)`).Scan(&waiting)
		if err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("delete never reached preview update")
		}
		time.Sleep(5 * time.Millisecond)
	}

	body := `{"build_id":"` + build.ID + `","expected_revision":0,"idempotency_key":"publish"}`
	r := request(server, "POST", base+"/environments/fix-demo/deployments", admin, body)
	var op WorkerOperation
	if r.Code != 202 || json.Unmarshal(r.Body.Bytes(), &op) != nil || op.Version == "" {
		t.Fatal(r.Code, r.Body.String())
	}
	claim, ok, err := store.ClaimOperation(ctx, op.ID, "replica")
	if err != nil || !ok {
		t.Fatalf("claim: ok=%t err=%v", ok, err)
	}
	var owner string
	err = pool.QueryRow(ctx, "SELECT env_instance_id FROM krun_worker_versions WHERE version_id=$1", op.Version).Scan(&owner)
	if err != nil || owner != original {
		t.Fatalf("version owner=%q want=%q err=%v", owner, original, err)
	}

	if err := barrier.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case code := <-deleted:
		if code != 200 {
			t.Fatalf("delete: status=%d", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("delete did not finish")
	}
	r = request(server, "POST", previews, admin, `{"name":"fix-demo"}`)
	if r.Code != 200 {
		t.Fatal(r.Code, r.Body.String())
	}

	// The validator loaded the old version before deletion. Its claim must
	// not advance the new instance even though the revision matches again.
	committed, err := store.CommitOperation(ctx, claim)
	if err != nil {
		t.Fatal(err)
	}
	var instance, version string
	var revision int
	var oldVersionExists bool
	err = pool.QueryRow(ctx, `SELECT instance_id, version_id, deployment_revision,
		EXISTS(SELECT FROM krun_worker_versions WHERE version_id=$1)
		FROM krun_worker_environments WHERE worker_id='svc-a' AND env_name='fix-demo'`,
		op.Version).Scan(&instance, &version, &revision, &oldVersionExists)
	if err != nil {
		t.Fatal(err)
	}
	if instance == original || oldVersionExists {
		t.Fatal("expected a new Preview without the old version")
	}
	if committed || version != "" || revision != 0 {
		t.Fatalf("stale publish changed recreated Preview: committed=%t version=%q revision=%d", committed, version, revision)
	}
}
