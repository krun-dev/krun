package control

import (
	"context"
	"net/http"

	appconfig "github.com/krun-dev/krun/internal/config"
	workerapp "github.com/krun-dev/krun/internal/workers"
)

func (s *Server) requireWorkers(w http.ResponseWriter, r *http.Request) bool {
	if s.Config.Workers != nil {
		return true
	}
	s.writeError(w, r, problem(503, "WORKERS_NOT_CONFIGURED", "Workers is not configured"))
	return false
}

func (s *Server) workersRoutes(m *recordingMux) {
	base := "/api/v1/orgs/{org}/workers/{resource}"
	registerWorker := func(scope scopedMux, method, suffix string, handler http.HandlerFunc) {
		scope.HandleFunc(method+" "+base+suffix, handler)
		scope.HandleFunc(method+" /api/v1/orgs/{org}/workspaces/{workspace}/workers/{resource}"+suffix, handler)
	}
	protectWithBodyLimit := func(sessionOnly bool, bodyLimit int64, fn endpoint) http.HandlerFunc {
		return s.protectedWorkersWithBodyLimit(sessionOnly, bodyLimit, func(st *State, p Principal, r *http.Request) (any, int, error) {
			if s.Config.Workers == nil {
				return nil, 0, problem(503, "WORKERS_NOT_CONFIGURED", "Workers is not configured")
			}
			return fn(st, p, r)
		})
	}
	protect := func(sessionOnly bool, fn endpoint) http.HandlerFunc {
		return protectWithBodyLimit(sessionOnly, apiJSONBodyMax, fn)
	}
	org := m.scoped(scopeOrganization)
	none := m.scoped(scopeNone)
	hostnameTargets := m.scoped(scopeWorkerHostnameTargets)
	workerActivity := m.scoped(scopeWorkerActivity)
	workerSiteBar := m.scoped(scopeWorkerSiteBar)
	worker := m.scoped(scopeWorker)
	history := m.scoped(scopeWorkerHistory)

	org.HandleFunc("GET /api/v1/orgs/{org}/buckets", protect(false, s.workerBucketList))
	org.HandleFunc("GET /api/v1/orgs/{org}/buckets/{bucket}", protect(false, s.workerBucketGet))
	org.HandleFunc("PATCH /api/v1/orgs/{org}/buckets/{bucket}", protect(false, s.workerBucketUpdate))
	objects := "/api/v1/orgs/{org}/buckets/{bucket}/objects"
	// Object operations persist only the ordinary authorization audit, never
	// Workers snapshots or per-object database rows.
	objectHandler := s.protectedWith(false, PartitionAll, 0, apiJSONBodyMax, s.workerObjects)
	org.HandleFunc("GET "+objects, objectHandler)
	org.HandleFunc("DELETE "+objects, objectHandler)
	org.HandleFunc("POST "+objects+"/access", objectHandler)
	org.HandleFunc("GET "+objects+"/{objectOperation}", objectHandler)
	const workspace = "/api/v1/orgs/{org}/workspaces/{workspace}"
	org.HandleFunc("GET "+workspace+"/buckets", protect(false, s.workerBucketList))
	org.HandleFunc("GET "+workspace+"/buckets/{bucket}", protect(false, s.workerBucketGet))
	org.HandleFunc("PATCH "+workspace+"/buckets/{bucket}", protect(false, s.workerBucketUpdate))
	for _, method := range []string{"GET", "DELETE"} {
		org.HandleFunc(method+" "+workspace+"/buckets/{bucket}/objects", objectHandler)
	}
	org.HandleFunc("POST "+workspace+"/buckets/{bucket}/objects/access", objectHandler)
	org.HandleFunc("GET "+workspace+"/buckets/{bucket}/objects/{objectOperation}", objectHandler)
	m.handleFunc(scopeWorkerSummary, "GET /api/v1/orgs/{org}/workers", s.protectedWorkersWithBodyLimit(false, apiJSONBodyMax, s.workerList))
	org.HandleFunc("GET "+workspace+"/workers/domains", protect(false, s.workerDomains))
	org.HandleFunc("GET /api/v1/orgs/{org}/workers/domains", protect(false, s.workerDomains))
	hostnames := "/api/v1/orgs/{org}/worker-hostnames"
	hostnameEndpoint := func(fn endpoint) http.HandlerFunc {
		return s.protectedWith(false, PartitionAll, 0, apiJSONBodyMax, func(st *State, p Principal, r *http.Request) (any, int, error) {
			if s.Config.Workers == nil {
				return nil, 0, problem(503, "WORKERS_NOT_CONFIGURED", "Workers is not configured")
			}
			return fn(st, p, r)
		})
	}
	for _, base := range []string{hostnames, "/api/v1/orgs/{org}/domains", workspace + "/domains"} {
		org.HandleFunc("GET "+base, hostnameEndpoint(s.workerHostnameCatalog))
		hostnameTargets.HandleFunc("POST "+base, hostnameEndpoint(s.workerSaveHostname))
		hostnameTargets.HandleFunc("PUT "+base+"/{host}", hostnameEndpoint(s.workerSaveHostname))
		org.HandleFunc("DELETE "+base+"/{host}", hostnameEndpoint(s.workerSaveHostname))
	}
	org.HandleFunc("GET /api/v1/orgs/{org}/workers/network-profiles", protect(false, s.workerNetworkProfiles))
	org.HandleFunc("GET "+workspace+"/workers/network-profiles", protect(false, s.workerNetworkProfiles))
	org.HandleFunc("GET /api/v1/orgs/{org}/workers/repository-providers", protect(false, s.workerRepositoryProviders))
	org.HandleFunc("GET "+workspace+"/workers/repository-providers", protect(false, s.workerRepositoryProviders))
	org.HandleFunc("POST /api/v1/orgs/{org}/worker-repositories/{provider}/connect", protect(true, s.workerRepositoryConnect))
	org.HandleFunc("POST "+workspace+"/worker-repositories/{provider}/connect", protect(true, s.workerRepositoryConnect))
	org.HandleFunc("POST /api/v1/orgs/{org}/worker-repositories/{provider}/authorize", protect(true, s.workerRepositoryCLILaunch))
	org.HandleFunc("GET /api/v1/orgs/{org}/worker-repositories/{provider}/authorize", protect(true, s.workerRepositoryBrowserOpen))
	org.HandleFunc("POST /api/v1/orgs/{org}/worker-repositories/{provider}/repositories", protect(true, s.workerRepositoryCatalog))
	org.HandleFunc("POST "+workspace+"/worker-repositories/{provider}/repositories", protect(true, s.workerRepositoryCatalog))
	org.HandleFunc("DELETE /api/v1/orgs/{org}/worker-repositories/{provider}/disconnect", protect(true, s.workerRepositoryDisconnect))
	none.HandleFunc("GET /api/v1/workers/repository/{provider}/callback", s.workerRepositoryCallback)
	none.HandleFunc("POST /api/v1/workers/repository/{provider}/callback", s.workerRepositoryCallback)
	registerWorker(workerActivity, "GET", "/activity", protect(false, s.workerActivity))
	registerWorker(workerSiteBar, "GET", "/site-bar", protect(false, s.workerSiteBar))
	registerWorker(workerSiteBar, "PUT", "/site-bar", protect(false, s.workerSiteBar))
	registerWorker(org, "GET", "/domains", protect(false, s.workerRoutingDomains))
	registerWorker(worker, "GET", "/hostnames", hostnameEndpoint(s.workerManagedHostnames))
	registerWorker(worker, "POST", "/hostnames", hostnameEndpoint(s.workerSaveCustomDomain))
	registerWorker(worker, "DELETE", "/hostnames/{host}", hostnameEndpoint(s.workerSaveCustomDomain))
	registerWorker(worker, "PUT", "/hostnames/{host}/routes", hostnameEndpoint(s.workerSaveApplicationRoutes))
	registerWorker(worker, "PUT", "/domains", protect(false, s.workerRoutingDomainsUpdate))
	registerWorker(worker, "PUT", "/network-profile", protect(false, s.workerNetworkProfileUpdate))
	registerWorker(org, "GET", "/repository", protect(false, s.workerRepositoryGet))
	registerWorker(worker, "PUT", "/repository", protect(false, s.workerRepositoryUpdate))
	registerWorker(worker, "POST", "/builds", protectWithBodyLimit(false, workerapp.WorkerBuildRequestBodyMax, s.workerBuildCreate))
	registerWorker(worker, "POST", "/source-uploads", protect(false, s.workerSourceUploadCreate))
	registerWorker(worker, "POST", "/environments/{environment}/local-builds", localProjectUploadDeadline(protectWithBodyLimit(false, s.Config.Workers.EffectiveLimits().LocalUploadRequestMaxBytes(), s.workerLocalBuildCreate)))
	registerWorker(history, "GET", "/builds", protect(false, s.workerBuildList))
	registerWorker(worker, "GET", "/builds/{build}", protect(false, s.workerBuildGet))
	registerWorker(worker, "GET", "/builds/{build}/preflight", protect(false, s.workerBuildPreflight))
	registerWorker(worker, "GET", "/builds/{build}/logs", protect(false, s.workerBuildLogs))
	registerWorker(worker, "GET", "/builds/{build}/source", protect(false, s.workerBuildSource))
	registerWorker(m.scoped(scopeWorkerOverview), "GET", "/overview", protect(false, s.workerOverview))
	registerWorker(worker, "GET", "/metrics", protect(false, s.workerMetrics))
	registerWorker(worker, "GET", "/logs", protect(false, s.workerLogs))
	logEntries := protect(false, s.workerLogEntries)
	registerWorker(worker, "GET", "/environments/{environment}/log-entries", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		logEntries(w, r)
	})
	registerWorker(worker, "GET", "/environments", protect(false, s.workerEnvironments))
	registerWorker(worker, "PATCH", "/environments/{environment}", protect(false, s.workerEnvironmentUpdate))
	const accessPath = "/environments/{environment}/access"
	registerAccess := func(method, path, action string) {
		handler := s.protectedWith(false, PartitionAll, 0, apiJSONBodyMax, s.workerAccess(action))
		registerWorker(worker, method, accessPath+path, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "private, no-store")
			if s.requireWorkers(w, r) {
				handler(w, r)
			}
		})
	}
	registerAccess("GET", "", "get")
	registerAccess("PUT", "", "update")
	registerAccess("POST", "/revoke", "revoke")
	registerAccess("POST", "/service-tokens", "token.create")
	registerAccess("DELETE", "/service-tokens/{client_id}", "token.revoke")
	registerWorker(worker, "GET", "/environments/{environment}/secrets", protect(false, s.workerSecretList))
	registerWorker(worker, "PUT", "/environments/{environment}/secrets/{secret}", protect(false, s.workerSecretPut))
	registerWorker(worker, "DELETE", "/environments/{environment}/secrets/{secret}", protect(false, s.workerSecretDelete))
	registerWorker(worker, "POST", "/environments/{environment}/deployments", protect(false, s.workerPublish))
	registerWorker(worker, "POST", "/environments/{environment}/rollbacks", protect(false, s.workerRollback))
	registerWorker(history, "GET", "/environments/{environment}/history", protect(false, s.workerVersionHistory))
	registerWorker(worker, "GET", "/environments/{environment}/propagation", protect(false, s.workerPropagation))
	registerWorker(worker, "GET", "/operations", protect(false, s.workerOperationList))
	registerWorker(worker, "GET", "/previews-base", protect(false, s.workerPreviewBase))
	registerWorker(worker, "PATCH", "/previews-base", protect(false, s.workerPreviewBase))
	registerWorker(worker, "PATCH", "/previews-base/secrets", protect(false, s.workerSecretBatch))
	registerWorker(worker, "PATCH", "/environments/{environment}/secrets", protect(false, s.workerSecretBatch))
	registerWorker(worker, "POST", "/environments/{environment}/versions", protect(false, s.workerVersionUpload))
	registerWorker(history, "GET", "/environments/{environment}/configurations", protect(false, s.workerConfigurationList))
	registerWorker(worker, "POST", "/environments/{environment}/configurations", protect(false, s.workerConfigurationCreate))
	registerWorker(worker, "POST", "/environments/{environment}/configurations/{configuration}/deployments", protect(false, s.workerConfigurationDeploy))
	registerWorker(worker, "GET", "/versions", protect(false, s.workerVersionList))
	registerWorker(worker, "GET", "/deployments", protect(false, s.workerDeploymentList))
	registerWorker(worker, "GET", "/deployments/{deployment}", protect(false, s.workerDeploymentList))
	registerWorker(worker, "GET", "/versions/{version}", protect(false, s.workerVersionGet))
	registerWorker(worker, "GET", "/operations/{operation}", protect(false, s.workerOperationGet))
	registerWorker(worker, "GET", "/artifacts/{artifact}", protect(false, s.workerArtifactGet))
}

func (s *Server) workerTarget(st *State, r *http.Request, env, action string, p Principal) (Target, error) {
	return s.workerApplication(r).WorkerTarget(st, workerRef(r), env, action, p)
}

func (s *Server) workerBuildCreate(st *State, p Principal, r *http.Request) (any, int, error) {
	var in workerapp.WorkerBuildCreateInput
	if e := bodyWithLimit(r, &in, workerBuildRequestBodyMax); e != nil {
		return nil, 0, e
	}
	out, outcome, err := s.workerApplication(r).WorkerBuildCreate(r.Context(), st, p, workerRef(r), in)
	return out, workerHTTPStatus(outcome), err
}

// Clients upload a source bundle (src/ + assets/) with the returned URL, then
// reference the key in POST /builds. Signing is offline; the upload goes
// directly to object storage.
func (s *Server) workerSourceUploadCreate(st *State, p Principal, r *http.Request) (any, int, error) {
	out, outcome, err := s.workerApplication(r).WorkerSourceUploadCreate(r.Context(), st, p, workerRef(r))
	return out, workerHTTPStatus(outcome), err
}

func (s *Server) workerBuildList(st *State, p Principal, r *http.Request) (any, int, error) {
	if numberedHistoryRequest(r) {
		options, err := numberedHistoryOptions(r)
		if err != nil {
			return nil, 0, err
		}
		ref := workerRef(r)
		ref.Environment = r.URL.Query().Get("environment")
		out, err := s.workerApplication(r).BuildPage(r.Context(), st, p, ref, options)
		return out, http.StatusOK, err
	}
	options, err := workerHistoryOptions(r)
	if err != nil {
		return nil, 0, err
	}
	out, outcome, err := s.workerApplication(r).WorkerBuildList(r.Context(), st, p, workerRef(r), options...)
	return out, workerHTTPStatus(outcome), err
}

func (s *Server) workerBuildGet(st *State, p Principal, r *http.Request) (any, int, error) {
	out, outcome, err := s.workerApplication(r).WorkerBuildGet(r.Context(), st, p, workerRef(r))
	return out, workerHTTPStatus(outcome), err
}

func (s *Server) workerBuildPreflight(st *State, p Principal, r *http.Request) (any, int, error) {
	app := s.workerApplication(r)
	ref := workerRef(r)
	build, err := app.WorkerGetBuild(st, p, ref, "worker.version.read")
	if err != nil {
		return nil, 0, err
	}
	name := r.URL.Query().Get("environment")
	if name == "" {
		name = build.Environment
	}
	target, err := app.WorkerTarget(st, ref, name, "worker.publish", p)
	if err != nil {
		return nil, 0, err
	}
	env, ok := app.WorkerView(st, target).Environments[name]
	if !ok {
		return nil, 0, problem(404, "RESOURCE_NOT_FOUND", "Environment unavailable")
	}
	a, ok := st.Workers.Artifacts[build.Artifact]
	if !ok || a.Organization != build.Organization || a.State != "finalized" || build.State != "succeeded" || s.workers == nil {
		return nil, 0, problem(409, "BUILD_NOT_READY", "Build must have a finalized artifact")
	}
	return deferredResponse{run: func(ctx context.Context) (any, int, error) {
		code, err := s.workers.ArtifactCode(ctx, a)
		if err != nil {
			return nil, 0, problem(503, "ARTIFACT_UNAVAILABLE", "Cannot read build artifact")
		}
		return workerapp.Preflight(code.Requirements, env), 200, nil
	}}, 200, nil
}

func (s *Server) workerBuildLogs(st *State, p Principal, r *http.Request) (any, int, error) {
	service := s.workerApplication(r)
	read, err := service.ResolveWorkerBuildLog(r.Context(), st, p, workerRef(r))
	if err != nil {
		return nil, http.StatusOK, err
	}
	inline := r.URL.Query().Get("inline") == "true"
	return deferredResponse{run: func(ctx context.Context) (any, int, error) {
		out, err := service.ReadWorkerBuildLog(ctx, read, inline)
		if err != nil {
			return nil, http.StatusOK, err
		}
		active := out.State != "succeeded" && out.State != "failed"
		return buildLogResponse{body: out, active: active}, http.StatusOK, nil
	}}, http.StatusOK, nil
}

type buildLogResponse struct {
	body   any
	active bool
}

func (s *Server) workerBuildSource(st *State, p Principal, r *http.Request) (any, int, error) {
	out, outcome, err := s.workerApplication(r).WorkerBuildSource(r.Context(), st, p, workerRef(r))
	return out, workerHTTPStatus(outcome), err
}

func (s *Server) workerEnvironments(st *State, p Principal, r *http.Request) (any, int, error) {
	out, outcome, err := s.workerApplication(r).WorkerEnvironments(r.Context(), st, p, workerRef(r))
	return out, workerHTTPStatus(outcome), err
}

func (s *Server) workerActivity(st *State, p Principal, r *http.Request) (any, int, error) {
	out, err := s.workerApplication(r).WorkerActivity(st, p, workerRef(r))
	return out, http.StatusOK, err
}

// workerOverview is the full console detail read model. It deliberately contains
// only public Workers fields and applies the same per-environment permissions
// as the individual collection endpoints.
func (s *Server) workerOverview(st *State, p Principal, r *http.Request) (any, int, error) {
	out, outcome, err := s.workerApplication(r).WorkerOverview(r.Context(), st, p, workerRef(r))
	return out, workerHTTPStatus(outcome), err
}

// workerRoutingDomains returns the Worker-level domain selection together with
// the catalog, so the console can render the routing page in one round trip.
func (s *Server) workerRoutingDomains(st *State, p Principal, r *http.Request) (any, int, error) {
	out, outcome, err := s.workerApplication(r).WorkerRoutingDomains(r.Context(), st, p, workerRef(r))
	return out, workerHTTPStatus(outcome), err
}

// workerRoutingDomainsUpdate replaces the Worker-level domain selection. Every
// environment of the Worker is re-homed onto the new set.
func (s *Server) workerRoutingDomainsUpdate(st *State, p Principal, r *http.Request) (any, int, error) {
	t, e := s.workerTarget(st, r, appconfig.WorkerBaseline, "worker.update", p)
	if e != nil {
		return nil, 0, e
	}
	var in workerapp.WorkerRoutingDomainsUpdateInput
	if e = body(r, &in); e != nil {
		return nil, 0, e
	}
	out, outcome, err := s.workerApplication(r).WorkerRoutingDomainsUpdate(r.Context(), st, p, workerRef(r), t, in)
	return out, workerHTTPStatus(outcome), err
}

func (s *Server) workerNetworkProfileUpdate(st *State, p Principal, r *http.Request) (any, int, error) {
	t, err := s.workerTarget(st, r, appconfig.WorkerBaseline, "worker.update", p)
	if err != nil {
		return nil, 0, err
	}
	var in workerapp.WorkerNetworkProfileUpdateInput
	if err = body(r, &in); err != nil {
		return nil, 0, err
	}
	out, outcome, err := s.workerApplication(r).WorkerNetworkProfileUpdate(r.Context(), st, p, workerRef(r), t, in)
	return out, workerHTTPStatus(outcome), err
}

func (s *Server) workerEnvironmentUpdate(st *State, p Principal, r *http.Request) (any, int, error) {
	env := r.PathValue("environment")
	if !appconfig.WorkerEnvValid(env) {
		return nil, 0, notFound()
	}
	t, e := s.workerTarget(st, r, env, "worker.update", p)
	if e != nil {
		return nil, 0, e
	}
	var in workerapp.WorkerEnvironmentUpdateInput
	if e = body(r, &in); e != nil {
		return nil, 0, e
	}
	out, outcome, err := s.workerApplication(r).WorkerEnvironmentUpdate(r.Context(), st, p, workerRef(r), t, env, in)
	return out, workerHTTPStatus(outcome), err
}

func (s *Server) workerPublish(st *State, p Principal, r *http.Request) (any, int, error) {
	return s.workerDeploymentCreate(st, p, r, "publish")
}

func (s *Server) workerRollback(st *State, p Principal, r *http.Request) (any, int, error) {
	return s.workerDeploymentCreate(st, p, r, "rollback")
}

func (s *Server) workerDeploymentCreate(st *State, p Principal, r *http.Request, kind string) (any, int, error) {
	env := r.PathValue("environment")
	if !appconfig.WorkerEnvValid(env) {
		return nil, 0, notFound()
	}
	t, e := s.workerTarget(st, r, env, "worker."+kind, p)
	if e != nil {
		return nil, 0, e
	}
	var request struct {
		workerapp.WorkerDeploymentCreateInput
		Versions []workerapp.DeploymentPercentage `json:"versions,omitempty"`
	}
	if e = body(r, &request); e != nil {
		return nil, 0, e
	}
	in := request.WorkerDeploymentCreateInput
	if request.Versions != nil {
		in.Versions, e = workerapp.DeploymentWeights(request.Versions)
		if e != nil {
			return nil, 0, e
		}
	}
	out, outcome, err := s.workerApplication(r).WorkerDeploymentCreate(r.Context(), st, p, workerRef(r), t, env, kind, in)
	return out, workerHTTPStatus(outcome), err
}

func (s *Server) workerOperationGet(st *State, p Principal, r *http.Request) (any, int, error) {
	out, outcome, err := s.workerApplication(r).WorkerOperationGet(r.Context(), st, p, workerRef(r))
	return out, workerHTTPStatus(outcome), err
}

func (s *Server) workerPropagation(st *State, p Principal, r *http.Request) (any, int, error) {
	out, outcome, err := s.workerApplication(r).WorkerPropagation(r.Context(), st, p, workerRef(r), r.PathValue("environment"))
	return out, workerHTTPStatus(outcome), err
}

func (s *Server) workerVersionHistory(st *State, p Principal, r *http.Request) (any, int, error) {
	if numberedHistoryRequest(r) {
		options, err := numberedHistoryOptions(r)
		if err != nil {
			return nil, 0, err
		}
		out, err := s.workerApplication(r).ReleasePage(r.Context(), st, p, workerRef(r), options)
		return out, http.StatusOK, err
	}
	options, err := workerHistoryOptions(r)
	if err != nil {
		return nil, 0, err
	}
	out, outcome, err := s.workerApplication(r).WorkerVersionHistory(r.Context(), st, p, workerRef(r), options...)
	return out, workerHTTPStatus(outcome), err
}

func (s *Server) workerArtifactGet(st *State, p Principal, r *http.Request) (any, int, error) {
	out, outcome, err := s.workerApplication(r).WorkerArtifactGet(r.Context(), st, p, workerRef(r))
	return out, workerHTTPStatus(outcome), err
}

func (s *Server) workerOperationList(st *State, p Principal, r *http.Request) (any, int, error) {
	out, outcome, err := s.workerApplication(r).WorkerOperationList(r.Context(), st, p, workerRef(r))
	return out, workerHTTPStatus(outcome), err
}

func (s *Server) workerVersionGet(st *State, p Principal, r *http.Request) (any, int, error) {
	out, outcome, err := s.workerApplication(r).WorkerVersionGet(r.Context(), st, p, workerRef(r))
	return out, workerHTTPStatus(outcome), err
}

func (s *Server) workerSiteBar(st *State, p Principal, r *http.Request) (any, int, error) {
	action := "worker.read"
	if r.Method == http.MethodPut {
		action = "worker.update"
	}
	target, err := s.workerTarget(st, r, appconfig.WorkerBaseline, action, p)
	if err != nil {
		return nil, 0, err
	}
	var update *workerapp.SiteBarUpdate
	if r.Method == http.MethodPut {
		update = &workerapp.SiteBarUpdate{}
		if err := body(r, update); err != nil {
			return nil, 0, err
		}
	}
	result, err := s.workerApplication(r).WorkerSiteBar(st, p, target, update)
	return result, http.StatusOK, err
}
