package control

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestConcurrentWorkerCreate(t *testing.T) {
	s, store := testServer(t)
	ws := newWorkerWorkspace(t, s, "org-a")
	path := "/api/v1/orgs/org-a/workspaces/" + ws + "/workers"
	const admin = "krun_cli_admin"
	const count = 4

	before, err := store.Open(t.Context(), PartitionIAM)
	if err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	results := make(chan *httptest.ResponseRecorder, count)
	for i := range count {
		go func() {
			<-start
			body := fmt.Sprintf(`{"name":"concurrent-%d"}`, i)
			results <- request(s, http.MethodPost, path, admin, body)
		}()
	}
	close(start)
	for range count {
		w := <-results
		if w.Code != http.StatusCreated {
			t.Errorf("create returned %d: %s", w.Code, w.Body.String())
		}
	}
	after, err := store.Open(t.Context(), PartitionIAM)
	if err != nil {
		t.Fatal(err)
	}
	if delta := after.Workspaces[ws].Revision - before.Workspaces[ws].Revision; delta != count {
		t.Errorf("workspace advanced by %d, want %d", delta, count)
	}
	if delta := len(after.Resources) - len(before.Resources); delta != count {
		t.Errorf("created %d resources, want %d", delta, count)
	}
	w := request(s, http.MethodPost, path, admin, `{"name":"concurrent-0"}`)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "LOCATOR_CONFLICT") {
		t.Errorf("duplicate returned %d: %s", w.Code, w.Body.String())
	}
}
