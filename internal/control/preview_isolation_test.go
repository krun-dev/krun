package control

import (
	"encoding/json"
	"strings"
	"testing"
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
	if err := store.Update(ctx, PartitionWorkers, func(st *State) error {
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
