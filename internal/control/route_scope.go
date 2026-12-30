package control

import "net/http"

// readScopeMode is declared per route at registration time. The storage layer
// still makes authorization decisions from the loaded rows; this mode only
// bounds which rows a request loads.
type readScopeMode uint8

const (
	scopeUnset readScopeMode = iota
	// scopeNone deliberately loads the requested partitions without filtering.
	scopeNone
	// scopeActor loads the actor's own users, groups and grants.
	scopeActor
	// scopeActorAllOrganizations is scopeActor plus every organization the
	// actor can reach; it is used by the organization catalog.
	scopeActorAllOrganizations
	// scopeActorAudit is scopeActor without the shared pagination parser.
	scopeActorAudit
	// scopeOrganization bounds workers and IAM rows to one organization.
	scopeOrganization
	// scopeWorkspaceDiscovery loads only Workspaces the actor may discover.
	scopeWorkspaceDiscovery
	scopeWorkspaceDirectory
	// scopeWorkspacePolicies loads the actor and one workspace’s grants and subject names.
	scopeWorkspacePolicies
	// scopeOrganizationWide loads every user, group and grant in one
	// organization for its administration lists.
	scopeOrganizationWide
	// scopeWorker bounds workers and subordinate rows to one Worker.
	scopeWorker
	// Numbered history lists fetch their page after authorization. The compact
	// overview only needs the live targets and the latest release per environment.
	scopeWorkerHistory
	scopeWorkerOverview
	// scopeWorkerActivity reads only the environments and unfinished work used by polling.
	scopeWorkerActivity
	// scopeWorkerSiteBar reads only the Worker row needed by site-bar settings.
	scopeWorkerSiteBar
	// scopeWorkerSummary bounds the Worker list and its search/cursor options.
	scopeWorkerSummary
	// scopeWorkerHostnameTargets loads the organization Worker catalog for route authorization.
	scopeWorkerHostnameTargets
	// scopeCloudflareOrganization is the Cloudflare API's organization scope.
	// Its list handlers own pagination and need full organization collections.
	scopeCloudflareOrganization
	// scopeCloudflareAccounts is the Cloudflare account catalog scope.
	scopeCloudflareAccounts
)

type recordingMux struct {
	mux    *http.ServeMux
	scopes map[string]readScopeMode
}

// scopedMux binds one explicit readScopeMode to route registrations without
// mutating shared state on recordingMux.
type scopedMux struct {
	root  *recordingMux
	scope readScopeMode
}

func newRecordingMux() *recordingMux {
	return &recordingMux{
		mux:    http.NewServeMux(),
		scopes: map[string]readScopeMode{},
	}
}

func (m *recordingMux) scoped(mode readScopeMode) scopedMux {
	if mode == scopeUnset {
		panic("read scope must be explicitly declared")
	}
	return scopedMux{root: m, scope: mode}
}

func (m *recordingMux) handleFunc(mode readScopeMode, pattern string, handler http.HandlerFunc) {
	m.scoped(mode).HandleFunc(pattern, handler)
}

func (s scopedMux) HandleFunc(pattern string, handler http.HandlerFunc) {
	if s.scope == scopeUnset {
		panic("route " + pattern + " does not declare a read scope")
	}
	s.root.scopes[pattern] = s.scope
	s.root.mux.HandleFunc(pattern, handler)
}

func (s scopedMux) Handle(pattern string, handler http.Handler) {
	if s.scope == scopeUnset {
		panic("route " + pattern + " does not declare a read scope")
	}
	s.root.scopes[pattern] = s.scope
	s.root.mux.Handle(pattern, handler)
}
