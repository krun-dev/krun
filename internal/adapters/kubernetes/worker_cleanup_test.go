package kubernetes

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCleanupBuildResourcesScopesAndUIDPreconditions(t *testing.T) {
	var deleted []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/jobs") {
			if r.URL.Query().Get("labelSelector") != "app=krun-builder,krun.dev/organization-id=org-a,krun.dev/worker-id=worker-a" {
				t.Errorf("selector %s", r.URL.RawQuery)
			}
			_, _ = w.Write([]byte(`{"metadata":{},"items":[{"metadata":{"name":"job-a","uid":"job-uid","labels":{"app":"krun-builder","krun.dev/organization-id":"org-a","krun.dev/worker-id":"worker-a"}}}]}`))
			return
		}
		if r.Method == http.MethodGet && (strings.HasSuffix(r.URL.Path, "/pods") || strings.HasSuffix(r.URL.Path, "/secrets")) {
			_, _ = w.Write([]byte(`{"metadata":{},"items":[]}`))
			return
		}
		if r.Method == http.MethodDelete {
			var options struct {
				Preconditions struct {
					UID string `json:"uid"`
				} `json:"preconditions"`
			}
			if err := json.NewDecoder(r.Body).Decode(&options); err != nil {
				t.Error(err)
			}
			if options.Preconditions.UID != "job-uid" {
				t.Errorf("missing UID precondition: %+v", options)
			}
			deleted = append(deleted, r.URL.Path)
			w.WriteHeader(200)
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()
	client := &Client{Base: server.URL, Namespace: "test", Client: server.Client()}
	count, err := client.CleanupLabeledBuildResources(context.Background(), "org-a", "worker-a")
	if err != nil || count != 1 || len(deleted) != 1 || !strings.HasSuffix(deleted[0], "/jobs/job-a") {
		t.Fatalf("count=%d deleted=%v err=%v", count, deleted, err)
	}
	if _, err := client.CleanupLabeledBuildResources(context.Background(), "org-a", "worker-a,app!=krun-builder"); err == nil {
		t.Fatal("accepted invalid selector input")
	}
}

func TestCleanupRejectsForeignOrUnlabeledObject(t *testing.T) {
	for _, tc := range []struct {
		name  string
		items string
	}{
		{"foreign", `[{"metadata":{"name":"job-b","uid":"uid","labels":{"app":"krun-builder","krun.dev/organization-id":"org-a","krun.dev/worker-id":"someone-else"}}}]`},
		{"missing-labels", `[{"metadata":{"name":"job-c","uid":"uid","labels":{"app":"krun-builder"}}}]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/jobs") {
					_, _ = w.Write([]byte(`{"metadata":{},"items":` + tc.items + `}`))
					return
				}
				_, _ = w.Write([]byte(`{"metadata":{},"items":[]}`))
			}))
			defer server.Close()
			client := &Client{Base: server.URL, Namespace: "test", Client: server.Client()}
			if _, err := client.CleanupLabeledBuildResources(context.Background(), "org-a", "worker-a"); err == nil {
				t.Fatalf("accepted %s builder resource", tc.name)
			}
		})
	}
}
