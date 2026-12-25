package workers

import (
	"encoding/json"
	"testing"

	"github.com/krun-dev/krun/internal/authorization"
	"github.com/krun-dev/krun/internal/domain"
)

func TestPublicWorkerOperationUsesOrganizationAndWorkspaceIDs(t *testing.T) {
	stored := domain.WorkerOperation{
		ID:           "op-1",
		Kind:         "publish",
		Worker:       "wrk-1",
		Organization: "ws-eed5",
		Environment:  "production",
		State:        "queued",
	}
	target := authorization.Target{
		Organization: "org-1",
		Workspace:    "ws-eed5",
		ID:           "wrk-1",
	}

	pub := publicWorkerOperation(target, stored)
	if stored.Organization != "ws-eed5" || stored.Workspace != "" {
		t.Fatalf("stored operation mutated: %+v", stored)
	}
	if pub.Organization != "org-1" || pub.Workspace != "ws-eed5" {
		t.Fatalf("expected org-1 / ws-eed5, got %+v", pub)
	}

	raw, err := json.Marshal(pub)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded["organization_id"] != "org-1" || decoded["workspace_id"] != "ws-eed5" {
		t.Fatalf("unexpected JSON fields: %s", string(raw))
	}
}

func TestActivityAndOverviewOperationTokenMatch(t *testing.T) {
	stored := domain.WorkerOperation{
		ID:           "op-1",
		Kind:         "publish",
		Worker:       "wrk-1",
		Organization: "ws-eed5",
		Environment:  "production",
		State:        "queued",
	}
	target := authorization.Target{
		Organization: "org-1",
		Workspace:    "ws-eed5",
		ID:           "wrk-1",
	}
	visible := map[string]bool{"production": true}
	fromActivity, err := summarizeWorkerActivity(visible, nil, []domain.WorkerOperation{publicWorkerOperation(target, stored)})
	if err != nil {
		t.Fatal(err)
	}
	fromOverview, err := summarizeWorkerActivity(visible, nil, []domain.WorkerOperation{publicWorkerOperation(target, stored)})
	if err != nil {
		t.Fatal(err)
	}
	if !fromActivity.Active || fromActivity.Token != fromOverview.Token {
		t.Fatalf("activity token mismatch: %+v vs %+v", fromActivity, fromOverview)
	}
}
