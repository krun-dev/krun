package control

import (
	"encoding/json"
	"testing"

	"github.com/krun-dev/krun/internal/domain"
	workerapp "github.com/krun-dev/krun/internal/workers"
)

func TestWorkerSiteBar(t *testing.T) {
	s, store, base := workerTestServer(t)
	s.Config.Workers.SiteBarAutoHideSeconds = 30
	const admin = "krun_cli_admin"
	const viewer = "krun_cli_viewer"
	const disable = `{"enabled":false,"expected_revision":0}`
	call := func(method, key, payload string, want int) workerapp.SiteBarView {
		t.Helper()
		r := request(s, method, base+"/site-bar", key, payload)
		if r.Code != want {
			t.Fatalf("%s: %d %s", method, r.Code, r.Body)
		}
		var result workerapp.SiteBarView
		if want == 200 {
			if err := json.Unmarshal(r.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
		}
		return result
	}
	v := call("GET", viewer, "", 200)
	if !v.Enabled || v.CanManage || v.Revision != 0 || v.AutoHideSeconds != 30 {
		t.Fatal(v)
	}
	call("PUT", viewer, disable, 403)
	call("PUT", admin, `{"enabled":false}`, 422)
	call("PUT", admin, `{"expected_revision":0}`, 422)
	v = call("PUT", admin, disable, 200)
	if v.Enabled || !v.CanManage || v.Revision != 1 {
		t.Fatal(v)
	}
	call("PUT", admin, disable, 409)
	if got := call("GET", admin, "", 200); got != v {
		t.Fatal(got)
	}
	domains := request(s, "GET", base+"/domains", admin, "")
	var routing struct {
		Selected []string              `json:"selected"`
		Revision int                   `json:"revision"`
		SiteBar  workerapp.SiteBarView `json:"site_bar"`
	}
	if err := json.Unmarshal(domains.Body.Bytes(), &routing); err != nil || routing.SiteBar != v || routing.Revision != 0 {
		t.Fatalf("domain view: %s", domains.Body)
	}
	st, err := store.EdgeConfigState(t.Context(), []string{"svc-a"})
	if err != nil {
		t.Fatal(err)
	}
	routes := workerapp.RuntimeBindingsFromState(st, s.Config.Workers)
	if len(routes) < 2 {
		t.Fatalf("routes: %v", routes)
	}
	for _, route := range routes {
		if !route.SiteBarDisabled {
			t.Fatalf("missing opt-out: %+v", route)
		}
	}
	publish := func() domain.RuntimeRouteBinding {
		t.Helper()
		state, err := store.EdgeConfigState(t.Context(), []string{"svc-a"})
		if err != nil {
			t.Fatal(err)
		}
		bindings := workerapp.RuntimeBindingsFromState(state, s.Config.Workers)
		changes, err := store.RuntimeRouteDirty(t.Context(), 128)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range changes {
			if d.ID == "svc-a" {
				if ok, err := store.PublishRuntimeBindings(t.Context(), d, bindings); err != nil || !ok {
					t.Fatal(ok, err)
				}
				return bindings[0]
			}
		}
		t.Fatal("missing site bar route notification")
		return domain.RuntimeRouteBinding{}
	}
	route := publish()
	checkRoute := func(disabled bool) int64 {
		t.Helper()
		ref := domain.ResourceRef{Kind: "route", ID: route.Pool + "/" + route.Host}
		_, resources, err := store.RuntimeResources(t.Context(), route.Pool, []domain.ResourceRef{ref})
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range resources {
			if r.Kind != "route" {
				continue
			}
			var payload []domain.RuntimeRouteBinding
			if err := json.Unmarshal(r.Payload, &payload); err != nil || len(payload) == 0 || payload[0].SiteBarDisabled != disabled {
				t.Fatalf("route %s %v", r.Payload, err)
			}
			return r.Generation
		}
		t.Fatal("runtime route missing")
		return 0
	}
	generation := checkRoute(true)
	v = call("PUT", admin, `{"enabled":true,"expected_revision":1}`, 200)
	if !v.Enabled || v.Revision != 2 {
		t.Fatal(v)
	}

	publish()
	if next := checkRoute(false); next <= generation {
		t.Fatal("worker change did not invalidate route")
	} else {
		generation = next
	}
	// Site-bar updates use an independent revision and must not conflict with
	// concurrent domain updates still holding domains_revision=0.
	domainPayload, _ := json.Marshal(map[string]any{"domains": routing.Selected, "expected_revision": 0})
	if r := request(s, "PUT", base+"/domains", admin, string(domainPayload)); r.Code != 200 {
		t.Fatalf("domain update after site-bar toggles should not conflict: %d %s", r.Code, r.Body)
	}
	const path = "/api/v1/system/config/site-bar"
	set := func(key, payload string, want int) {
		t.Helper()
		w := request(s, "PUT", path, key, payload)
		if w.Code != want {
			t.Fatalf("%d %s", w.Code, w.Body.String())
		}
	}
	set(viewer, disable, 403)
	set(admin, `{"enabled":false}`, 422)
	set(admin, disable, 200)
	set(admin, disable, 409)
	if next := checkRoute(false); next != generation {
		t.Fatal("global change rewrote Worker routes")
	}
	if _, _, err := store.RuntimeGenerations(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if !store.CachedRuntimeHeader().Bar.Disabled {
		t.Fatal("missing global override")
	}
	if got := call("GET", admin, "", 200); !got.Enabled || !got.GloballyDisabled || got.Revision != 2 {
		t.Fatal(got)
	}
	call("PUT", admin, `{"enabled":false,"expected_revision":2}`, 200)
	publish()
	set(admin, `{"enabled":true,"expected_revision":1,"guide_url":"javascript:alert(1)"}`, 422)
	set(admin, `{"enabled":true,"expected_revision":1,"auto_hide_seconds":-1}`, 422)
	set(admin, `{"enabled":true,"expected_revision":1,"auto_hide_seconds":8,"guide_url":"https://docs.example.org/start"}`, 200)
	head, err := store.RuntimeHeader(t.Context())
	if err != nil || head.Bar.Disabled || head.Bar.AutoHideSeconds != 8 || head.Bar.GuideURL != "https://docs.example.org/start" {
		t.Fatal(head, err)
	}
	checkRoute(true)
	if got := call("GET", admin, "", 200); got.Enabled || got.GloballyDisabled {
		t.Fatal(got)
	}
	call("PUT", admin, `{"enabled":true,"expected_revision":3}`, 200)
	publish()
	checkRoute(false)
}
