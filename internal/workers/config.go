package workers

import (
	"slices"
	"sort"
	"strings"
	"time"

	appconfig "github.com/krun-dev/krun/internal/config"
	domain "github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/storage"
)

// RuntimeBindingsFromState derives stable hostname bindings from the domain catalogue.
// Runtime resolves current versions and environment state from deployment resources.
func RuntimeBindingsFromState(st *domain.State, config *appconfig.WorkersConfig) []domain.RuntimeRouteBinding {
	out := []domain.RuntimeRouteBinding{}
	if st == nil || st.Workers == nil {
		return out
	}
	placements := map[string]domain.WorkerPlacement{}
	for _, p := range st.Workers.Placements {
		if p.Role == "primary" && p.State == "active" {
			placements[p.Worker] = p
		}
	}
	managedTargets := map[string]domain.EdgeConfigRoute{}
	for id, ws := range st.Workers.Workers {
		resource, ok := st.Resources[id]
		if !ok || resource.Kind != "worker" || resource.Workspace == "" || resource.Workspace != ws.Organization {
			continue
		}
		if _, ok := st.Organizations[resource.Organization]; !ok {
			continue
		}
		ws = config.NormalizeWorkerNetwork(ws)
		ws.AddressName = resource.Locator
		placement, placed := placements[id]
		if !placed || placement.NetworkProfile != ws.NetworkProfile || !config.PoolAllowedForProfile(ws.NetworkProfile, placement.Pool) {
			continue
		}
		pool := placement.Pool
		hosts := WorkerHostPatterns(ws, config)
		for name := range ws.Environments {
			// The map key is authoritative: Environment.Name is a denormalised
			// copy; the key defines the environment identity.
			if name == "" {
				continue
			}
			systemRoute := domain.EdgeConfigRoute{
				Worker: id, Path: "/", Enabled: true, Pool: pool,
				Environment: name, ScriptName: resource.Locator,
			}
			if name == appconfig.WorkerBaseline {
				managedTargets[id] = systemRoute
			}
			if ((name == appconfig.WorkerBaseline && !ws.WorkersDevDisabled) || (name != appconfig.WorkerBaseline && !ws.PreviewURLsDisabled)) &&
				(st.Workers.ProjectionWorkers == nil || slices.Contains(st.Workers.ProjectionWorkers, id)) {
				for _, host := range hosts {
					if expanded := EnvHostName(host, name); expanded != "" {
						route := systemRoute
						route.Host = expanded
						route.Public = publicWorkerHost(config, expanded)
						out = append(out, domain.RuntimeRouteBinding{EdgeConfigRoute: route})
					}
				}
			}

		}
	}

	previewDomains := map[string][]customPreviewDomain{}
	for _, hostname := range st.Workers.ManagedHostnames {
		suffix, ok := config.DomainForHost(hostname.Host)
		kind := appconfig.WorkerDomainType(hostname.Type)
		if !ok || suffix.ID != hostname.SuffixID || !suffix.Allows(kind) || (kind != appconfig.WorkerDomainCustom && kind != appconfig.WorkerDomainApplication) || hostname.Retired || config.ManagedHostReserved(hostname.Host) {
			continue
		}
		pool, err := config.DomainRuntimePool(suffix.ID)
		if err != nil {
			continue
		}
		for _, rule := range hostname.Routes {
			if rule.Origin != "" || (rule.CustomDomain != (kind == appconfig.WorkerDomainCustom)) {
				continue
			}
			target := managedTargets[rule.Worker]
			worker := st.Workers.Workers[rule.Worker]
			if target.Pool != pool.ID || resourceAccount(st.Resources[rule.Worker]) != hostname.Organization || !config.ManagedDomainAllowsWorker(suffix.ID, worker.NetworkProfile) {
				// Retain the path when its target disappears; a broader route must
				// not start handling this path just because a Worker was deleted.
				target = domain.EdgeConfigRoute{Worker: rule.Worker, Pool: pool.ID, Environment: appconfig.WorkerBaseline}
			}
			if config.CustomDomainPreviewsEnabled() && rule.PreviewsEnabled && target.Enabled && target.Environment == appconfig.WorkerBaseline {
				previewDomains[rule.Worker] = append(previewDomains[rule.Worker], customPreviewDomain{hostname.Host, suffix.Access == "public"})
			}
			if rule.CustomDomain && rule.PreviewsEnabled && !rule.Enabled {
				continue
			}
			target.Host = hostname.Host
			target.Public = suffix.Access == "public"
			target.Match = rule.Match
			target.Path = rule.Path
			target.Enabled = target.Enabled && rule.Enabled
			out = append(out, domain.RuntimeRouteBinding{EdgeConfigRoute: target})
		}
	}

	for id, domains := range previewDomains {
		worker := st.Workers.Workers[id]
		base := managedTargets[id]
		for name := range worker.Environments {
			for _, binding := range domains {
				host := customPreviewHost(config, binding.host, name, "")
				if host == "" {
					continue
				}
				out = append(out, domain.RuntimeRouteBinding{FlatPreviewClaim: flatPreviewClaim(config, host), EdgeConfigRoute: domain.EdgeConfigRoute{
					Worker: id, Host: host, Path: "/", Enabled: true,
					Pool: base.Pool, Environment: name, ScriptName: base.ScriptName, Public: binding.public,
				}})
			}
		}
	}

	for _, deployment := range st.Workers.Deployments {
		if st.Workers.ProjectionWorkers != nil && !slices.Contains(st.Workers.ProjectionWorkers, deployment.Worker) {
			continue
		}
		if deployment.Committed == nil || !deployment.Expires.After(time.Now()) || deployment.Candidate != "" {
			continue
		}
		worker, ok := st.Workers.Workers[deployment.Worker]
		if !ok {
			continue
		}
		resource := st.Resources[deployment.Worker]
		if resource.Workspace == "" || resource.Workspace != worker.Organization {
			continue
		}
		if resource.Locator != "" {
			worker.AddressName = resource.Locator
		}
		_, ok = worker.Environments[deployment.Environment]
		if !ok {
			continue
		}
		placement, ok := placements[worker.Worker]
		if !ok || !config.PoolAllowedForProfile(worker.NetworkProfile, placement.Pool) {
			continue
		}
		version, ok := st.Workers.Versions[deployment.Version]
		if !ok || version.Worker != worker.Worker || version.Organization != worker.Organization {
			continue
		}
		route := domain.EdgeConfigRoute{
			Worker: worker.Worker, Path: "/", Expires: &deployment.Expires, Enabled: true,
			Version: version.ID, Pool: placement.Pool, Environment: version.Environment, ScriptName: worker.AddressName,
		}
		for _, host := range DeploymentHosts(config, worker, deployment.ID) {
			route.Host = host
			out = append(out, domain.RuntimeRouteBinding{EdgeConfigRoute: route, Fixed: true})
		}
		for _, binding := range previewDomains[worker.Worker] {
			if host := customPreviewHost(config, binding.host, deployment.Environment, deployment.ID); host != "" {
				route.Host = host
				route.Public = binding.public
				out = append(out, domain.RuntimeRouteBinding{EdgeConfigRoute: route, Fixed: true, FlatPreviewClaim: flatPreviewClaim(config, host)})
			}
		}
	}
	now := time.Now()
	latestAlias := LatestPreviewAliasVersions(st.Workers.Versions, now)
	for _, version := range st.Workers.Versions {
		if st.Workers.ProjectionWorkers != nil && !slices.Contains(st.Workers.ProjectionWorkers, version.Worker) {
			continue
		}
		worker, ok := st.Workers.Workers[version.Worker]
		if !ok || version.Organization != worker.Organization || !worker.Environments[version.Environment].Enabled {
			continue
		}
		if locator := st.Resources[version.Worker].Locator; locator != "" {
			worker.AddressName = locator
		}
		target, active := managedTargets[worker.Worker]
		if !active {
			continue
		}
		hosts := VersionURLHosts(config, worker, version, now)
		if version.PreviewAlias != "" && latestAlias[PreviewAliasKey(version.Worker, version.Environment, version.PreviewAlias)] == version.ID {
			hosts = append(hosts, VersionURLAliasHosts(config, worker, version, now)...)
		}
		for _, host := range hosts {
			expires := version.Created.Add(storage.WorkerArtifactRetain)
			route := domain.EdgeConfigRoute{
				Worker: worker.Worker, Host: host, Path: "/", Expires: &expires, Enabled: true,
				Version: version.ID, Pool: target.Pool, Public: publicWorkerHost(config, host),
				Environment: version.Environment, ScriptName: worker.AddressName,
			}
			out = append(out, domain.RuntimeRouteBinding{EdgeConfigRoute: route, Fixed: true})
		}
	}

	// Include fixed version URLs, custom routes and every preview environment.
	for i := range out {
		out[i].SiteBarDisabled = st.Workers.Workers[out[i].Worker].SiteBarDisabled
	}
	sort.Slice(out, func(i, j int) bool { return edgeRouteLess(out[i].EdgeConfigRoute, out[j].EdgeConfigRoute) })
	return out
}

func WorkerHostPatterns(ws domain.Worker, config *appconfig.WorkersConfig) []string {
	selected := map[string]bool{}
	selection := ws.Domains
	if len(selection) == 0 {
		selection = config.NormalizeWorkerNetwork(ws).Domains
	}
	for _, id := range selection {
		selected[id] = true
	}
	slug := ws.AddressName
	out := []string{}
	for _, d := range config.Domains {
		if d.Allows(appconfig.WorkerDomainDefault) && selected[d.ID] {
			out = append(out, slug+"\x00"+d.Domain)
		}
	}
	return out
}

func EnvHostName(pattern, env string) string {
	for i := 0; i < len(pattern); i++ {
		if pattern[i] == 0 {
			return appconfig.HostFor(pattern[:i], env, pattern[i+1:])
		}
	}
	return ""
}

func publicWorkerHost(config *appconfig.WorkersConfig, host string) bool {
	for _, d := range config.Domains {
		if _, suffix, ok := strings.Cut(host, "."); ok && suffix == d.Domain {
			return d.Access == "public"
		}
	}
	return false
}

func edgeRouteLess(a, b domain.EdgeConfigRoute) bool {
	if a.Host != b.Host {
		return a.Host < b.Host
	}
	return a.Key() < b.Key()
}
