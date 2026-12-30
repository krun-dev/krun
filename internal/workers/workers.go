package workers

import (
	context "context"
	"slices"
	"sort"
	"time"

	authorization "github.com/krun-dev/krun/internal/authorization"
	appconfig "github.com/krun-dev/krun/internal/config"
	domain "github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/repository"
	"github.com/krun-dev/krun/internal/securetoken"
)

type WorkerRoutingDomainsUpdateInput struct {
	Domains          []string `json:"domains"`
	ExpectedRevision *int     `json:"expected_revision"`
}

type WorkerNetworkProfileUpdateInput struct {
	Profile          string `json:"network_profile"`
	ExpectedRevision *int   `json:"expected_revision"`
}

type WorkerRepositoryUpdateInput struct {
	Source           *domain.WorkerRepositorySource `json:"source"`
	Revision         int                            `json:"expected_revision"`
	UseAuthorization bool                           `json:"use_authorization,omitempty"`
}

func (s *Service) Worker(st *domain.State, t authorization.Target) domain.Worker {
	if st.Workers == nil {
		st.Workers = domain.NewWorkerState()
	}
	ws, ok := st.Workers.Workers[t.ID]
	if !ok {
		ws = domain.Worker{Worker: t.ID, Organization: workerAccount(t), Domains: []string{}, Environments: map[string]domain.WorkerEnvironment{}}
	}
	ws.Organization = workerAccount(t)
	ws.AddressName = st.Resources[t.ID].Locator
	ws = s.NormalizeWorker(ws)
	if baseline := ws.Environments[appconfig.WorkerBaseline]; baseline.InstanceID == "" {
		baseline.InstanceID = securetoken.NewEnvInstanceID()
		ws.Environments[appconfig.WorkerBaseline] = baseline
	}
	st.Workers.Workers[t.ID] = ws
	s.EnsureWorkerPlacement(st, ws)
	return ws
}

func (s *Service) EnsureWorkerPlacement(st *domain.State, ws domain.Worker) domain.WorkerPlacement {
	if placement, ok := domain.ActiveWorkerPlacement(st.Workers, ws.Worker); ok &&
		placement.NetworkProfile == ws.NetworkProfile && s.Config.Workers.PoolAllowedForProfile(ws.NetworkProfile, placement.Pool) {
		return placement
	}
	pool, ok := s.Config.Workers.SelectPoolForWorker(ws.NetworkProfile, ws.Worker)
	if !ok {
		return domain.WorkerPlacement{}
	}
	return s.ReplaceWorkerPlacement(st, ws, pool.ID)
}

func (s *Service) ReplaceWorkerPlacement(st *domain.State, ws domain.Worker, pool string) domain.WorkerPlacement {
	for key, placement := range st.Workers.Placements {
		if placement.Worker == ws.Worker && placement.Role == "primary" {
			delete(st.Workers.Placements, key)
		}
	}
	timestamp := time.Now().UTC()
	placement := domain.WorkerPlacement{
		Worker: ws.Worker, Organization: ws.Organization, NetworkProfile: ws.NetworkProfile,
		Pool: pool, Role: "primary", State: "active", Revision: 1, Created: timestamp, Updated: timestamp,
	}
	st.Workers.Placements[domain.WorkerPlacementKey(ws.Worker, pool)] = placement
	return placement
}

// workerView is the read-only form of worker: it applies the same
// defaults to the returned value without touching the stored row. Read endpoints
// must use this so a GET never mutates the worker row.
//
// The environment map is copied first: normalizeWorker writes into it in
// place, so returning the stored map by reference would let a read mutate the
// request-local state.
func (s *Service) WorkerView(st *domain.State, t authorization.Target) domain.Worker {
	if st.Workers == nil {
		st.Workers = domain.NewWorkerState()
	}
	ws, ok := st.Workers.Workers[t.ID]
	if !ok {
		ws = domain.Worker{Worker: t.ID, Organization: workerAccount(t), Domains: []string{}, Environments: map[string]domain.WorkerEnvironment{}}
	}
	ws.Organization = workerAccount(t)
	ws.AddressName = st.Resources[t.ID].Locator
	ws.Domains = append([]string(nil), ws.Domains...)
	environments := make(map[string]domain.WorkerEnvironment, len(ws.Environments))
	for name, env := range ws.Environments {
		environments[name] = env
	}
	ws.Environments = environments
	return s.NormalizeWorker(ws)
}

// normalizeWorker applies catalog defaults and derives hosts. Hosts are never
// persisted: routing, the edge projection and API responses all compute them
// here, so they cannot drift apart.
func (s *Service) NormalizeWorker(ws domain.Worker) domain.Worker {
	ws = s.Config.Workers.NormalizeWorkerNetwork(ws)
	if ws.Environments == nil {
		ws.Environments = map[string]domain.WorkerEnvironment{}
	}
	// The baseline always exists and always serves production traffic.
	baseline, ok := ws.Environments[appconfig.WorkerBaseline]
	if !ok {
		baseline = domain.WorkerEnvironment{ConfigRevision: 1}
	}
	baseline.Name = appconfig.WorkerBaseline
	baseline.Enabled = true
	if baseline.ConfigRevision == 0 {
		baseline.ConfigRevision = 1
	}
	if baseline.Variables == nil {
		baseline.Variables = map[string]any{}
	}
	if baseline.SecretVersions == nil {
		baseline.SecretVersions = map[string]string{}
	}
	ws.Environments[appconfig.WorkerBaseline] = baseline
	for name, env := range ws.Environments {
		if env.SecretVersions == nil {
			env.SecretVersions = map[string]string{}
		}
		env.SecretNames = domain.WorkerSecretNames(env.SecretVersions)
		s.syncWorkerEnvironmentHosts(&env, ws)
		ws.Environments[name] = env
	}
	return ws
}

func workerEnvironmentNames(environments map[string]domain.WorkerEnvironment) []string {
	names := make([]string, 1, len(environments)+1)
	names[0] = appconfig.WorkerBaseline
	for name := range environments {
		if name != appconfig.WorkerBaseline {
			names = append(names, name)
		}
	}
	sort.Strings(names[1:])
	return names
}

func environmentHistory(history []domain.WorkerHistory, floor int) []domain.WorkerHistory {
	out := []domain.WorkerHistory{}
	for _, h := range history {
		if h.Revision > floor {
			out = append(out, h)
		}
	}
	return out
}

type WorkerOverviewEnvironment struct {
	Environment      domain.WorkerEnvironment `json:"environment"`
	History          []domain.WorkerHistory   `json:"history"`
	CurrentVersion   *domain.WorkerVersion    `json:"current_version,omitempty"`
	ConfirmedVersion *domain.WorkerVersion    `json:"confirmed_version,omitempty"`
}

func (s *Service) WorkerOverview(ctx context.Context, st *domain.State, p authorization.Principal, ref WorkerRef) (any, Outcome, error) {
	t, err := s.WorkerCollectionTarget(st, ref, "worker.read", p)
	if err != nil {
		return nil, Read, err
	}
	ws := s.WorkerView(st, t)
	customDomains, err := s.CustomPreviewDomains(ctx, ws, nil)
	if err != nil {
		return nil, Read, err
	}

	environments := []WorkerOverviewEnvironment{}
	versionVisible := map[string]bool{}
	for _, name := range workerEnvironmentNames(ws.Environments) {
		target := authorization.Target{Kind: "worker", ID: t.ID, Organization: t.Organization, Workspace: t.Workspace, Environment: name}
		read, versions, authErr := workerEnvironmentReadAccess(st, p, target)
		if authErr != nil {
			return nil, Read, authErr
		}
		if !read {
			continue
		}
		env := ws.Environments[name]
		env.PreviewHosts = customDomains.Hosts(name, "")
		entry := WorkerOverviewEnvironment{Environment: env, History: []domain.WorkerHistory{}}
		versionVisible[name] = versions
		if versions {
			entry.History = environmentHistory(st.Workers.Histories[t.ID+"/"+name], env.MinHistoryRevision)
			if version, ok := st.Workers.Versions[env.Version]; ok {
				value := PublicWorkerVersion(version)
				entry.CurrentVersion = &value
			}
			if version, ok := st.Workers.Versions[env.Confirmed]; ok {
				value := PublicWorkerVersion(version)
				entry.ConfirmedVersion = &value
			}
		}
		environments = append(environments, entry)
	}

	builds := []domain.WorkerBuild{}
	for _, build := range st.Workers.Builds {
		if build.Worker == t.ID && build.Organization == workerAccount(t) && versionVisible[build.Environment] {
			builds = append(builds, build)
		}
	}
	sort.Slice(builds, func(i, j int) bool { return builds[i].Created.After(builds[j].Created) })

	operations := []domain.WorkerOperation{}
	for _, operation := range st.Workers.Operations {
		if operation.Kind != domain.WorkerVersionURLOperation && operation.Worker == t.ID && operation.Organization == workerAccount(t) && versionVisible[operation.Environment] {
			operations = append(operations, publicWorkerOperation(t, operation))
		}
	}
	activity, err := summarizeWorkerActivity(versionVisible, builds, operations)
	if err != nil {
		return nil, Read, err
	}
	sort.Slice(operations, func(i, j int) bool { return operations[i].Created.After(operations[j].Created) })
	if len(operations) > 100 {
		operations = operations[:100]
	}
	versions := map[string]domain.WorkerVersion{}
	for id, version := range st.Workers.Versions {
		if version.Worker == t.ID && version.Organization == workerAccount(t) && versionVisible[version.Environment] {
			versions[id] = s.versionView(ws, version)
		}
	}
	return map[string]any{
		"builds": builds, "environments": environments, "operations": operations, "versions": versions,
		"domains_revision": ws.DomainsRevision, "activity": activity,
	}, Read, nil

}

func (s *Service) WorkerRoutingDomains(ctx context.Context, st *domain.State, p authorization.Principal, ref WorkerRef) (any, Outcome, error) {
	t, e := s.WorkerTarget(st, ref, appconfig.WorkerBaseline, "worker.read", p)
	if e != nil {
		return nil, Read, e
	}
	ws := s.WorkerView(st, t)
	profile, _ := s.Config.Workers.NetworkProfile(ws.NetworkProfile)
	return map[string]any{
		"site_bar": s.siteBarView(st, p, t, ws),
		"selected": s.SyncWorkerDomains(ws), "catalog": s.DomainCatalogForProfile(profile), "revision": ws.DomainsRevision,
		"network_profile": WorkerNetworkProfileView{ID: profile.ID, Name: profile.Name, Description: profile.Description, ApprovalRequired: profile.Approval == "required", Default: profile.Default},
	}, Read, nil

}

func (s *Service) WorkerRoutingDomainsUpdate(ctx context.Context, st *domain.State, p authorization.Principal, ref WorkerRef, t authorization.Target, in WorkerRoutingDomainsUpdateInput) (any, Outcome, error) {
	if len(in.Domains) == 0 {
		return nil, Read, domain.Invalid("DOMAINS_INVALID", "Select at least one domain")
	}
	ws := s.Worker(st, t)
	profile, ok := s.Config.Workers.NetworkProfile(ws.NetworkProfile)
	if !ok {
		return nil, Read, domain.Conflict("WORKER_NETWORK_PROFILE_INVALID", "The worker network profile is no longer available")
	}
	allowed := map[string]bool{}
	for _, domain := range s.Config.Workers.WorkerDefaultDomainsForProfile(profile) {
		allowed[domain.ID] = true
	}
	seen := map[string]bool{}
	for _, id := range in.Domains {
		if !allowed[id] {
			return nil, Read, domain.Invalid("DOMAINS_INVALID", "Domain is not allowed by the selected network profile: "+id)
		}
		if seen[id] {
			return nil, Read, domain.Invalid("DOMAINS_INVALID", "Duplicate domain: "+id)
		}
		seen[id] = true
	}
	if in.ExpectedRevision == nil {
		return nil, Read, domain.Invalid("DOMAINS_INVALID", "expected_revision is required")
	}
	if *in.ExpectedRevision != ws.DomainsRevision {
		return nil, Read, domain.Conflict("REVISION_CONFLICT", "Domain configuration changed")
	}
	ws.Domains = append([]string(nil), in.Domains...)
	ws.DomainsRevision++
	selected := s.SyncWorkerHosts(&ws)
	st.Workers.Workers[t.ID] = ws
	s.audit(st, p, "workers.domains.update", t.ID, true)
	return map[string]any{"selected": selected, "catalog": s.DomainCatalogForProfile(profile), "revision": ws.DomainsRevision}, Read, nil

}

func (s *Service) WorkerNetworkProfileUpdate(ctx context.Context, st *domain.State, p authorization.Principal, ref WorkerRef, t authorization.Target, in WorkerNetworkProfileUpdateInput) (any, Outcome, error) {
	if in.ExpectedRevision == nil {
		return nil, Read, domain.Invalid("NETWORK_PROFILE_INVALID", "expected_revision is required")
	}
	profile, ok := s.Config.Workers.NetworkProfile(in.Profile)
	if !ok || profile.Visibility != "public" {
		return nil, Read, domain.NotFoundCode("NETWORK_PROFILE_NOT_FOUND", "Network profile not found")
	}
	if profile.Approval == "required" {
		return nil, Read, domain.ForbiddenCode("NETWORK_PROFILE_APPROVAL_REQUIRED", "This network profile requires platform approval")
	}
	pool, ok := s.Config.Workers.SelectPoolForWorker(profile.ID, t.ID)
	if !ok {
		return nil, Read, domain.Conflict("NETWORK_PROFILE_UNAVAILABLE", "The selected network profile has no available runtime placement")
	}
	ws := s.Worker(st, t)
	if ws.DomainsRevision != *in.ExpectedRevision {
		return nil, Read, domain.Conflict("REVISION_CONFLICT", "Network configuration changed")
	}
	if ws.NetworkProfile == profile.ID {
		return s.WorkerRoutingDomains(ctx, st, p, ref)
	}
	for _, env := range ws.Environments {
		if env.Version != "" {
			return nil, Read, domain.Conflict("WORKER_NETWORK_REASSIGNMENT_REQUIRED", "Published Workers require a platform-managed runtime reassignment before changing network profile")
		}
	}
	ws.NetworkProfile = profile.ID
	ws.Domains = s.Config.Workers.DefaultDomainsForProfile(profile)
	ws.DomainsRevision++
	selected := s.SyncWorkerHosts(&ws)
	st.Workers.Workers[t.ID] = ws
	s.ReplaceWorkerPlacement(st, ws, pool.ID)
	s.audit(st, p, "workers.network-profile.update", t.ID, true)
	return map[string]any{
		"selected": selected, "catalog": s.DomainCatalogForProfile(profile), "revision": ws.DomainsRevision,
		"network_profile": WorkerNetworkProfileView{ID: profile.ID, Name: profile.Name, Description: profile.Description, ApprovalRequired: false, Default: profile.Default},
	}, Read, nil

}

// syncEnvironmentHosts recomputes an environment's Hosts from the worker's
// domain selection. Every write path funnels through it so persisted hosts, the
// edge projection and the HTTPRoutes cannot drift apart. Domains that no longer
// exist in the catalog are dropped.
func (s *Service) SyncEnvironmentHosts(env *domain.WorkerEnvironment, organization, worker string, workerDomains []string) {
	if s.Config.Workers == nil || env == nil {
		return
	}
	c := s.Config.Workers
	slug := worker
	selected := map[string]bool{}
	for _, id := range workerDomains {
		selected[id] = true
	}
	// Emit in catalog order so Domains[i] and Hosts[i] stay aligned for clients.
	env.Domains = make([]string, 0, len(selected))
	env.Hosts = make([]string, 0, len(selected))
	env.DisplayHosts = map[string]string{}
	for _, d := range c.Domains {
		if !d.Allows(appconfig.WorkerDomainDefault) || !selected[d.ID] {
			continue
		}
		host := appconfig.HostFor(slug, env.Name, d.Domain)
		if host == "" {
			continue
		}
		env.Domains = append(env.Domains, d.ID)
		env.Hosts = append(env.Hosts, host)
		env.DisplayHosts[d.ID] = host
	}
}

func (s *Service) syncWorkerEnvironmentHosts(env *domain.WorkerEnvironment, worker domain.Worker) {
	if (env.Name == appconfig.WorkerBaseline && worker.WorkersDevDisabled) || (env.Name != appconfig.WorkerBaseline && worker.PreviewURLsDisabled) {
		env.Domains = []string{}
		env.Hosts = []string{}
		env.DisplayHosts = map[string]string{}
		return
	}
	s.SyncEnvironmentHosts(env, worker.Organization, worker.AddressName, worker.Domains)
}

// syncWorkerHosts applies the worker's domain selection to every environment
// and returns the normalised (catalog-ordered) selection.
func (s *Service) SyncWorkerHosts(ws *domain.Worker) []string {
	if s.Config.Workers == nil || ws == nil {
		return nil
	}
	ws.Domains = s.SyncWorkerDomains(*ws)
	for name, env := range ws.Environments {
		s.syncWorkerEnvironmentHosts(&env, *ws)
		ws.Environments[name] = env
	}
	return ws.Domains
}

// syncWorkerDomains returns the selection limited to catalog entries, in
// catalog order, without touching any environment. Read endpoints use it so a
// GET never rewrites a worker row.
func (s *Service) SyncWorkerDomains(ws domain.Worker) []string {
	if s.Config.Workers == nil {
		return ws.Domains
	}
	normalized := s.Config.Workers.NormalizeWorkerNetwork(ws)
	kept := make([]string, 0, len(normalized.Domains))
	for _, d := range s.Config.Workers.Domains {
		if slices.Contains(normalized.Domains, d.ID) {
			kept = append(kept, d.ID)
		}
	}
	return kept
}

type WorkerSummary struct {
	domain.Resource
	Repository     *domain.WorkerRepositorySource `json:"repository_source,omitempty"`
	NetworkProfile WorkerNetworkProfileView       `json:"network_profile"`
	Environments   []WorkerEnvironmentSummary     `json:"environments"`
}

// WorkerDomainView is the client-facing domain catalog entry. It deliberately
// omits access classes, selectors, Gateway and pool identifiers: organization
// users only see domains made available by their selected network profile.
type WorkerDomainView struct {
	Types   []appconfig.WorkerDomainType `json:"types"`
	ID      string                       `json:"id"`
	Domain  string                       `json:"domain"`
	Label   string                       `json:"label"`
	Default bool                         `json:"default"`
}

type WorkerNetworkProfileView struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	Description      string `json:"description"`
	ApprovalRequired bool   `json:"approval_required"`
	Default          bool   `json:"default"`
}

func (s *Service) WorkerNetworkProfiles(ctx context.Context, st *domain.State, p authorization.Principal, ref WorkerRef) (any, Outcome, error) {
	target, err := s.orgTarget(st, ref)
	if err != nil {
		return nil, Read, err
	}
	if err := s.require(st, p, "worker.list", target); err != nil {
		return nil, Read, err
	}
	out := []WorkerNetworkProfileView{}
	for _, profile := range s.Config.Workers.ConfiguredNetworkProfiles() {
		if profile.Visibility != "public" {
			continue
		}
		out = append(out, WorkerNetworkProfileView{ID: profile.ID, Name: profile.Name, Description: profile.Description, ApprovalRequired: profile.Approval == "required", Default: profile.Default})
	}
	return collection(out)

}

// domainCatalog renders the platform domain catalog for clients.
func (s *Service) DomainCatalog() []WorkerDomainView {
	out := make([]WorkerDomainView, 0, len(s.Config.Workers.Domains))
	for _, d := range s.Config.Workers.Domains {
		out = append(out, WorkerDomainView{Types: d.Types, ID: d.ID, Domain: d.Domain, Label: d.Label, Default: d.Default})
	}
	return out
}

func (s *Service) DomainCatalogForProfile(profile appconfig.WorkerNetworkProfile) []WorkerDomainView {
	allowed := map[string]bool{}
	for _, domain := range s.Config.Workers.WorkerDefaultDomainsForProfile(profile) {
		allowed[domain.ID] = true
	}
	out := []WorkerDomainView{}
	for _, domain := range s.DomainCatalog() {
		if allowed[domain.ID] {
			out = append(out, domain)
		}
	}
	return out
}

func (s *Service) WorkerDomains(ctx context.Context, st *domain.State, p authorization.Principal, ref WorkerRef) (any, Outcome, error) {
	target, err := s.orgTarget(st, ref)
	if err != nil {
		return nil, Read, err
	}
	if err := s.require(st, p, "worker.list", target); err != nil {
		return nil, Read, err
	}
	seen := map[string]bool{}
	out := []WorkerDomainView{}
	for _, profile := range s.Config.Workers.ConfiguredNetworkProfiles() {
		if profile.Visibility != "public" {
			continue
		}
		for _, domain := range s.DomainCatalogForProfile(profile) {
			if !seen[domain.ID] {
				seen[domain.ID] = true
				out = append(out, domain)
			}
		}
	}
	return collection(out)

}

func (s *Service) WorkerList(ctx context.Context, st *domain.State, p authorization.Principal, ref WorkerRef) (any, Outcome, error) {
	target, err := s.orgTarget(st, ref)
	if err != nil {
		return nil, Read, err
	}
	if err := s.require(st, p, "worker.list", target); err != nil {
		return nil, Read, err
	}
	organization := target.ID
	workspace := ""
	if target.Kind == "workspace" {
		organization, workspace = target.Organization, target.ID
	}
	out := make([]WorkerSummary, 0)
	for _, resource := range st.Resources {
		if resource.Kind != "worker" || resource.Organization != organization || (workspace != "" && resource.Workspace != workspace) {
			continue
		}
		summary := WorkerSummary{Resource: resource, Environments: []WorkerEnvironmentSummary{}}
		worker := st.Workers.Workers[resource.ID]
		if s.Config.Workers != nil {
			worker = s.Config.Workers.NormalizeWorkerNetwork(worker)
			if profile, ok := s.Config.Workers.NetworkProfile(worker.NetworkProfile); ok {
				summary.NetworkProfile = WorkerNetworkProfileView{ID: profile.ID, Name: profile.Name, Description: profile.Description, ApprovalRequired: profile.Approval == "required", Default: profile.Default}
			}
		}
		visible := false
		for _, env := range workerEnvironmentNames(worker.Environments) {
			decision, err := authorization.Authorize(st, p, "worker.read", authorization.Target{Kind: "worker", ID: resource.ID, Organization: organization, Workspace: resource.Workspace, Environment: env})
			if err != nil {
				return nil, Read, err
			}
			if !decision.Allowed {
				continue
			}
			visible = true
			if current, exists := worker.Environments[env]; exists {
				// Hosts are derived for display; the persisted row is not rewritten
				// from a read path.
				if s.Config.Workers != nil {
					s.syncWorkerEnvironmentHosts(&current, worker)
				}
				summary.Environments = append(summary.Environments, WorkerEnvironmentSummary{Name: env, Domains: current.Domains, Hosts: current.Hosts, Enabled: current.Enabled, Version: current.Version, Confirmed: current.Confirmed})
			}
		}
		if visible {
			summary.Repository = worker.Repository
			out = append(out, summary)
		}
	}
	// The native page orders all candidates, including those hidden by permissions.
	return out, Read, nil

}

func (s *Service) WorkerRepositoryProviders(ctx context.Context, st *domain.State, p authorization.Principal, ref WorkerRef) (any, Outcome, error) {
	target, err := s.orgTarget(st, ref)
	if err != nil {
		return nil, Read, err
	}
	if err := s.require(st, p, "worker.list", target); err != nil {
		return nil, Read, err
	}
	connected, err := s.Store.RepositoryConnectionStatuses(ctx, p.User.ID)
	if err != nil {
		return nil, Read, err
	}
	organization := target.ID
	if target.Kind == "workspace" {
		organization = target.Organization
	}
	return collection(s.Repository.VisibleRepositoryProviders(organization, connected))

}

func (s *Service) WorkerRepositoryGet(ctx context.Context, st *domain.State, p authorization.Principal, ref WorkerRef) (any, Outcome, error) {
	target, err := s.WorkerCollectionTarget(st, ref, "worker.read", p)
	if err != nil {
		return nil, Read, err
	}
	worker := s.WorkerView(st, target)
	return s.repositoryBinding(ctx, worker, target.Organization)

}

func (s *Service) WorkerRepositoryUpdate(ctx context.Context, st *domain.State, p authorization.Principal, ref WorkerRef, target authorization.Target, in WorkerRepositoryUpdateInput) (any, Outcome, error) {
	worker := s.Worker(st, target)
	if worker.RepositoryRevision != in.Revision {
		return nil, Read, domain.Conflict("REVISION_CONFLICT", "Repository configuration changed")
	}
	if in.Source == nil {
		worker.Repository = nil
	} else {
		provider, err := s.Repository.ValidateRepositorySource(in.Source, target.Organization)
		if err != nil {
			return nil, Read, err
		}
		// This field is server-assigned; clients cannot bind another user.
		in.Source.AuthorizationUser = ""
		if in.UseAuthorization {
			if p.Kind == "api_key" {
				return nil, Read, domain.ForbiddenCode("SESSION_REQUIRED", "A user session is required to bind repository authorization")
			}
			if err := s.Repository.CheckBindingAuthorization(ctx, provider, p.User.ID); err != nil {
				return nil, Read, err
			}
			in.Source.AuthorizationUser = p.User.ID
		} else if worker.Repository != nil && worker.Repository.ProviderID == in.Source.ProviderID && worker.Repository.Repository == in.Source.Repository {
			in.Source.AuthorizationUser = worker.Repository.AuthorizationUser
		}
		worker.Repository = in.Source
	}
	worker.RepositoryRevision++
	st.Workers.Workers[target.ID] = worker
	return s.repositoryBinding(ctx, worker, target.Organization)

}

func (s *Service) repositoryBinding(ctx context.Context, worker domain.Worker, org string) (any, Outcome, error) {
	out := map[string]any{"source": worker.Repository, "revision": worker.RepositoryRevision}
	if worker.Repository == nil || worker.Repository.AuthorizationUser == "" {
		return out, Read, nil
	}
	status := "reconnect_required"
	provider, err := s.Repository.RepositoryProvider(worker.Repository.ProviderID, org)
	if err == nil && provider.ClientID != "" {
		statuses, err := s.Store.RepositoryConnectionStatuses(ctx, worker.Repository.AuthorizationUser)
		if err != nil {
			return nil, Read, err
		}
		if current := repository.AuthorizationStatus(provider, statuses); current != "" {
			status = current
		}
	}
	out["authorization_status"] = status
	return out, Read, nil
}

func (s *Service) UpdateWorkerSubdomain(st *domain.State, p authorization.Principal, target authorization.Target, enabled, previewsEnabled *bool) domain.Worker {
	ws := s.Worker(st, target)
	workersDevDisabled := ws.WorkersDevDisabled
	previewURLsDisabled := ws.PreviewURLsDisabled
	if enabled != nil {
		workersDevDisabled = !*enabled
	}
	if previewsEnabled != nil {
		previewURLsDisabled = !*previewsEnabled
	}
	if ws.WorkersDevDisabled != workersDevDisabled || ws.PreviewURLsDisabled != previewURLsDisabled {
		ws.WorkersDevDisabled = workersDevDisabled
		ws.PreviewURLsDisabled = previewURLsDisabled
		ws.DomainsRevision++
		st.Workers.Workers[target.ID] = ws
		s.audit(st, p, "workers.subdomain.update", target.ID, true)
	}
	return ws
}
