package storage

import (
	"testing"

	"github.com/krun-dev/krun/internal/domain"
)

func TestWorkerCreateReloadsWorkspaceAfterCAS(t *testing.T) {
	store := postgresTestStore(t)
	ctx := t.Context()
	const ws = "ws-create"
	if err := store.Update(ctx, PartitionIAM, func(st *domain.State) error {
		st.Organizations["org-a"] = domain.Organization{ID: "org-a", Name: "A", Revision: 1}
		st.Workspaces[ws] = domain.Workspace{
			ID: ws, Organization: "org-a", Name: "Workers", Revision: 1, OwnershipRevision: 1,
		}
		st.Revision++
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	ctx, err := store.WorkspaceWriteContext(ctx, ws, "org-a")
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	err = store.CreateWorker(ctx, func(st *domain.State) error {
		calls++
		w := st.Workspaces[ws]
		if w.Admission.DisablePersonalKeys {
			return domain.Forbidden()
		}
		if calls != 1 {
			t.Fatal("retry did not reload the updated policy")
		}

		// Simulate a policy change between authorization and persistence.
		_, err := store.pool.Exec(ctx, `UPDATE krun_workspaces
			SET revision=revision+1, disable_personal_keys=true WHERE workspace_id=$1`, ws)
		if err != nil {
			return err
		}
		w.Revision++
		st.Workspaces[ws] = w
		st.Revision++
		return nil
	})
	if denied, ok := err.(*domain.APIError); !ok || denied.HTTPStatus() != 403 || calls != 2 {
		t.Fatalf("got %v after %d attempts, want fresh denial on second attempt", err, calls)
	}
}
