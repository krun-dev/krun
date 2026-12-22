package workers

import (
	"regexp"
	"strings"
	"time"

	"github.com/krun-dev/krun/internal/authorization"
	appconfig "github.com/krun-dev/krun/internal/config"
	"github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/storage"
)

var previewAliasPattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)

func PreviewAliasValid(alias string) bool {
	return previewAliasPattern.MatchString(alias)
}

func PreviewAliasKey(workerID, environment, alias string) string {
	return workerID + "\x00" + environment + "\x00" + alias
}

// LatestPreviewAliasVersions maps (worker, environment, alias) to the newest
// active version ID holding that alias.
func LatestPreviewAliasVersions(versions map[string]domain.WorkerVersion, now time.Time) map[string]string {
	winners := map[string]domain.WorkerVersion{}
	for _, v := range versions {
		if !v.VersionURL || v.PreviewAlias == "" || !v.Created.Add(storage.WorkerArtifactRetain).After(now) {
			continue
		}
		key := PreviewAliasKey(v.Worker, v.Environment, v.PreviewAlias)
		prev, ok := winners[key]
		if !ok || v.Created.After(prev.Created) || (v.Created.Equal(prev.Created) && v.ID > prev.ID) {
			winners[key] = v
		}
	}
	out := make(map[string]string, len(winners))
	for key, v := range winners {
		out[key] = v.ID
	}
	return out
}

func QueueVersionURL(st *domain.State, p authorization.Principal, v domain.WorkerVersion) domain.WorkerOperation {
	return queueWorkerDeployment(st, p, domain.WorkerOperation{
		Kind: domain.WorkerVersionURLOperation, Organization: v.Organization, Worker: v.Worker,
		Environment: v.Environment, Version: v.ID, ConfigRevision: v.ConfigRevision,
	}, "", nil)
}

// VersionURLSuffixes uses the prefix format Wrangler expects when it builds a
// Version URL from the first eight characters of a Version ID.
func VersionURLSuffixes(config *appconfig.WorkersConfig, worker domain.Worker) []string {
	if worker.PreviewURLsDisabled {
		return nil
	}
	var suffixes []string
	for _, pattern := range WorkerHostPatterns(worker, config) {
		slug, suffix, _ := strings.Cut(pattern, "\x00")
		if len(slug)+9 <= 63 && len(slug)+len(suffix)+10 <= 253 {
			suffixes = append(suffixes, "-"+slug+"."+suffix)
		}
	}
	return suffixes
}

func VersionURLHosts(config *appconfig.WorkersConfig, worker domain.Worker, version domain.WorkerVersion, now time.Time) []string {
	if !version.VersionURL || len(version.ID) < 8 || !version.Created.Add(storage.WorkerArtifactRetain).After(now) {
		return nil
	}
	var hosts []string
	for _, suffix := range VersionURLSuffixes(config, worker) {
		hosts = append(hosts, version.ID[:8]+suffix)
	}
	return hosts
}

func VersionURLAliasHosts(config *appconfig.WorkersConfig, worker domain.Worker, version domain.WorkerVersion, now time.Time) []string {
	if !version.VersionURL || version.PreviewAlias == "" || !PreviewAliasValid(version.PreviewAlias) || !version.Created.Add(storage.WorkerArtifactRetain).After(now) {
		return nil
	}
	if worker.PreviewURLsDisabled {
		return nil
	}
	var hosts []string
	for _, pattern := range WorkerHostPatterns(worker, config) {
		slug, suffix, _ := strings.Cut(pattern, "\x00")
		labelLen := len(version.PreviewAlias) + 1 + len(slug)
		if labelLen <= 63 && labelLen+1+len(suffix) <= 253 {
			hosts = append(hosts, version.PreviewAlias+"-"+slug+"."+suffix)
		}
	}
	return hosts
}

func (s *Service) versionView(worker domain.Worker, v domain.WorkerVersion) domain.WorkerVersion {
	return s.versionViewWithAlias(worker, v, false)
}

func (s *Service) versionViewWithAlias(worker domain.Worker, v domain.WorkerVersion, includeAlias bool) domain.WorkerVersion {
	v = PublicWorkerVersion(v)
	if worker.Environments[v.Environment].Enabled {
		now := time.Now()
		hosts := VersionURLHosts(s.Config.Workers, worker, v, now)
		if includeAlias {
			hosts = append(hosts, VersionURLAliasHosts(s.Config.Workers, worker, v, now)...)
		}
		v.PreviewHosts = hosts
	}
	return v
}
