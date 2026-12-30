package workers

import (
	"context"
	"sort"
	"time"

	"github.com/krun-dev/krun/internal/authorization"
	"github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/securetoken"
)

// A version freezes executable content and bindings without changing traffic.
type WorkerVersionUploadInput struct {
	Tag                   string `json:"tag,omitempty"`
	Message               string `json:"message,omitempty"`
	PreviewAlias          string `json:"preview_alias,omitempty"`
	DeployedFrom          string `json:"deployed_from,omitempty"`
	Build                 string `json:"build_id,omitempty"`
	Artifact              string `json:"artifact_id,omitempty"`
	ConfigurationRevision *int   `json:"expected_configuration_revision,omitempty"`
	Key                   string `json:"idempotency_key"`
}

func (s *Service) WorkerVersionUpload(ctx context.Context, st *domain.State, p authorization.Principal, ref WorkerRef, in WorkerVersionUploadInput) (any, Outcome, error) {
	target, err := s.WorkerTarget(st, ref, ref.Environment, "worker.publish", p)
	if err != nil {
		return nil, Read, err
	}
	if len(in.Tag) > 100 || len(in.Message) > 1000 {
		return nil, Read, domain.Invalid("WORKER_VERSION_INVALID", "Version tag or message is too long")
	}
	if s.Config.Workers.ReservedPreviewLabel(in.PreviewAlias) {
		return nil, Read, domain.Invalid("WORKER_VERSION_INVALID", "Double hyphens are reserved for flat previews")
	}
	if in.PreviewAlias != "" && !PreviewAliasValid(in.PreviewAlias) {
		return nil, Read, domain.Invalid("WORKER_VERSION_INVALID", "Preview alias must be a lowercase DNS label")
	}
	if in.Key == "" || len(in.Key) > 128 {
		return nil, Read, domain.Invalid("IDEMPOTENCY_REQUIRED", "idempotency_key required")
	}
	worker := s.Worker(st, target)
	environment, ok := worker.Environments[ref.Environment]
	if !ok || !ref.MatchesEnvironment(environment) {
		return nil, Read, domain.NotFound()
	}
	key := WorkerIdempotencyKey(target, p, "version-upload", EnvironmentIdempotencyScope(environment), in.Key)
	if id, err := WorkerIdempotent(st, key, in); err != nil {
		return nil, Read, err
	} else if id != "" {
		return st.Workers.Versions[id].WithoutServiceBindingGrants(), Read, nil
	}
	if !environment.Enabled {
		return nil, Read, domain.Conflict("ENVIRONMENT_DISABLED", "Target environment is disabled")
	}
	if in.ConfigurationRevision != nil && *in.ConfigurationRevision != environment.ConfigRevision {
		return nil, Read, domain.Conflict("REVISION_CONFLICT", "Environment configuration changed")
	}
	artifactID := in.Artifact
	if in.Build != "" {
		if artifactID != "" {
			return nil, Read, domain.Invalid("WORKER_VERSION_INVALID", "Use build_id or artifact_id")
		}
		build, ok := st.Workers.Builds[in.Build]
		if !ok || build.Worker != ref.Worker || build.Organization != ref.RuntimeNamespace() {
			return nil, Read, domain.NotFound()
		}
		if build.State != "succeeded" {
			return nil, Read, domain.Conflict("BUILD_NOT_READY", "Build must have a finalized artifact")
		}
		artifactID = build.Artifact
	}
	artifact, ok := st.Workers.Artifacts[artifactID]
	if !ok || artifact.Organization != ref.RuntimeNamespace() || artifact.State != "finalized" {
		return nil, Read, domain.Conflict("ARTIFACT_UNAVAILABLE", "Artifact unavailable")
	}
	// Only a build belonging to this worker or an existing version can authorize
	// reusing an artifact. An organization-wide artifact ID is not a capability.
	owned := false
	for _, b := range st.Workers.Builds {
		if b.Worker == ref.Worker && b.Organization == ref.RuntimeNamespace() && b.Artifact == artifactID {
			owned = true
			break
		}
	}
	for _, v := range st.Workers.Versions {
		if v.Worker == ref.Worker && v.Organization == ref.RuntimeNamespace() && v.Artifact == artifactID {
			owned = true
			break
		}
	}
	if !owned {
		return nil, Read, domain.NotFound()
	}
	version := SnapshotVersion(workerAccount(target), target.ID, ref.Environment, artifact, environment)
	version.Tag, version.Message = in.Tag, in.Message
	version.PreviewAlias = in.PreviewAlias
	version.DeployedFrom = in.DeployedFrom
	version.CreatedBy = p.User.ID
	version.CreatedByName = p.User.Name
	version.Configuration = inheritedConfiguration(st, environment)
	st.Workers.Versions[version.ID] = version
	WorkerRemember(st, key, in, version.ID)
	s.audit(st, p, "workers.version.create", target.ID+"/"+ref.Environment, true)
	return version.WithoutServiceBindingGrants(), Created, nil
}
func SnapshotVersion(org, worker, environment string, artifact domain.WorkerArtifact, config domain.WorkerEnvironment) domain.WorkerVersion {
	version := versionSnapshot(org, worker, environment, artifact, config)
	version.ID = securetoken.UUID()
	version.Created = time.Now().UTC()
	return version
}

func versionSnapshot(org, worker, environment string, artifact domain.WorkerArtifact, config domain.WorkerEnvironment) domain.WorkerVersion {
	return domain.WorkerVersion{
		R2Bindings:         domain.CloneR2Bindings(config.R2Bindings),
		HyperdriveBindings: domain.CloneHyperdriveBindings(config.HyperdriveBindings),
		ServiceBindings:    domain.CloneServiceBindings(config.ServiceBindings),
		VersionMetadata:    config.VersionMetadata,
		AssetsBinding:      config.AssetsBinding,
		Organization:       org,
		Worker:             worker,
		Environment:        environment,
		EnvInstanceID:      config.InstanceID,
		Artifact:           artifact.ID,
		Profile:            artifact.Profile,
		ArchiveDigest:      artifact.ArchiveDigest,
		ModuleDigest:       artifact.ModuleDigest,
		CompatibilityDate:  artifact.CompatibilityDate,
		CompatibilityFlags: append([]string(nil), artifact.CompatibilityFlags...),
		ConfigRevision:     config.ConfigRevision,
		Variables:          domain.CloneWorkerVariables(config.Variables),
		SecretVersions:     domain.CloneStringsMap(config.SecretVersions),
		SecretDigest:       WorkerSecretsDigest(config.SecretVersions),
	}
}
func (s *Service) WorkerVersionList(ctx context.Context, st *domain.State, p authorization.Principal, ref WorkerRef, options ...VersionPageOptions) (any, Outcome, error) {
	target, err := s.WorkerCollectionTarget(st, ref, "worker.version.read", p)
	if err != nil {
		return nil, Read, err
	}
	worker := s.WorkerView(st, target)
	now := time.Now()
	latestAlias := LatestPreviewAliasVersions(st.Workers.Versions, now)
	out := []domain.WorkerVersion{}
	for _, v := range st.Workers.Versions {
		if v.Organization != ref.RuntimeNamespace() || v.Worker != ref.Worker || ref.Environment != "" && v.Environment != ref.Environment {
			continue
		}
		env, envExists := worker.Environments[v.Environment]
		if !envExists || !ref.MatchesEnvironment(env) {
			continue
		}
		if _, err := s.WorkerTarget(st, ref, v.Environment, "worker.version.read", p); err == nil {
			includeAlias := v.PreviewAlias != "" && latestAlias[PreviewAliasKey(v.Worker, v.Environment, v.PreviewAlias)] == v.ID
			out = append(out, s.versionViewWithAlias(worker, v, includeAlias))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Created.After(out[j].Created) || out[i].Created.Equal(out[j].Created) && out[i].ID < out[j].ID
	})
	describe := func(v domain.WorkerVersion) (time.Time, string, string) {
		return v.Created, v.ID, v.ID + " " + v.Tag + " " + v.Message + " " + v.CreatedBy + " " + v.CreatedByName
	}
	if len(options) == 0 || !options[0].IncludeSources {
		return versionPage(out, options, describe)
	}
	builds, err := s.ReadableBuilds(st, p, ref)
	if err != nil {
		return nil, Read, err
	}
	type source struct {
		ID         string                        `json:"id"`
		Repository *domain.WorkerBuildRepository `json:"repository_source,omitempty"`
	}
	first := map[string]*source{}
	counts := map[string]int{}
	for _, b := range builds {
		if b.Artifact == "" {
			continue
		}
		if counts[b.Artifact] == 0 {
			first[b.Artifact] = &source{ID: b.ID, Repository: b.Repository}
		}
		counts[b.Artifact]++
	}
	published := map[string]bool{}
	for name, env := range worker.Environments {
		for _, h := range st.Workers.Histories[ref.Worker+"/"+name] {
			if h.Revision > env.MinHistoryRevision {
				published[h.Version] = true
			}
		}
	}
	type entry struct {
		domain.WorkerVersion
		SourceBuild        *source `json:"source_build,omitempty"`
		SourceBuildCount   int     `json:"source_build_count"`
		PreviouslyDeployed bool    `json:"previously_deployed"`
	}
	entries := make([]entry, 0, len(out))
	for _, v := range out {
		entries = append(entries, entry{v, first[v.Artifact], counts[v.Artifact], published[v.ID]})
	}
	return versionPage(entries, options, func(item entry) (time.Time, string, string) { return describe(item.WorkerVersion) })
}
