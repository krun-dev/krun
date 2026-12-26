package workers

import (
	context "context"
	"maps"

	authorization "github.com/krun-dev/krun/internal/authorization"
	appconfig "github.com/krun-dev/krun/internal/config"
	domain "github.com/krun-dev/krun/internal/domain"
)

type WorkerEnvironmentCreateInput struct {
	Name       string `json:"name"`
	IgnoreBase bool   `json:"ignore_base_config,omitempty"`
}

type WorkerEnvironmentUpdateInput struct {
	AssetRetentionSeconds *int                                    `json:"gradual_asset_retention_seconds,omitempty"`
	ServiceBindings       *map[string]domain.WorkerServiceBinding `json:"service_bindings,omitempty"`
	HyperdriveBindings    *map[string]string                      `json:"hyperdrive_bindings,omitempty"`
	R2Buckets             *map[string]string                      `json:"r2_buckets,omitempty"`
	VersionMetadata       *string                                 `json:"version_metadata,omitempty"`
	Revision              int                                     `json:"expected_revision"`
	Enabled               *bool                                   `json:"enabled"`
	Variables             map[string]any                          `json:"variables"`
}

func (s *Service) WorkerEnvironments(ctx context.Context, st *domain.State, p authorization.Principal, ref WorkerRef) (any, Outcome, error) {
	t, e := s.WorkerCollectionTarget(st, ref, "worker.read", p)
	if e != nil {
		return nil, Read, e
	}
	ws := s.WorkerView(st, t)
	customDomains, err := s.CustomPreviewDomains(ctx, ws, nil)
	if err != nil {
		return nil, Read, err
	}
	out := []domain.WorkerEnvironment{}
	for _, name := range workerEnvironmentNames(ws.Environments) {
		d, e := authorization.Authorize(st, p, "worker.read", authorization.Target{Kind: "worker", ID: t.ID, Organization: t.Organization, Workspace: t.Workspace, Environment: name})
		if e != nil {
			return nil, Read, e
		}
		if d.Allowed {
			env := ws.Environments[name]
			env.PreviewHosts = customDomains.Hosts(name, "")
			out = append(out, env)
		}
	}
	return collection(out)

}

func (s *Service) WorkerEnvironmentCreate(ctx context.Context, st *domain.State, p authorization.Principal, ref WorkerRef, in WorkerEnvironmentCreateInput) (any, Outcome, error) {
	if !appconfig.WorkerPreviewValid(in.Name) {
		return nil, Read, domain.Invalid("ENVIRONMENT_INVALID", "Preview name must be a slug and cannot be production")
	}
	t, e := s.WorkerTarget(st, ref, in.Name, "worker.update", p)
	if e != nil {
		return nil, Read, e
	}
	ws := s.Worker(st, t)
	if s.Config.Workers.ReservedPreviewLabel(in.Name) {
		return nil, Read, domain.Invalid("ENVIRONMENT_INVALID", "Double hyphens are reserved for flat previews")
	}
	if s.Config.Workers.WorkerNameReserved(in.Name + "-" + ws.AddressName) {
		return nil, Read, domain.Conflict("HOSTNAME_UNAVAILABLE", "Preview address is reserved")
	}
	for _, pattern := range WorkerHostPatterns(ws, s.Config.Workers) {
		if EnvHostName(pattern, in.Name) == "" {
			return nil, Read, domain.Invalid("ENVIRONMENT_INVALID", "Preview name and Worker name must fit in one DNS label")
		}
	}
	if _, exists := ws.Environments[in.Name]; exists {
		return nil, Read, domain.Conflict("ENVIRONMENT_EXISTS", "Preview environment already exists")
	}
	previews := 0
	for name := range ws.Environments {
		if name != appconfig.WorkerBaseline {
			previews++
		}
	}
	limit := s.Config.Workers.PreviewLimit
	if limit <= 0 {
		limit = 32
	}
	if previews >= limit {
		return nil, Read, domain.Conflict("ENVIRONMENT_LIMIT", "Too many preview environments")
	}
	floor := 0
	for _, h := range st.Workers.Histories[t.ID+"/"+in.Name] {
		if h.Revision > floor {
			floor = h.Revision
		}
	}
	env := domain.WorkerEnvironment{Name: in.Name, Enabled: true, ConfigRevision: 1, Revision: floor, MinHistoryRevision: floor, Variables: map[string]any{}, SecretVersions: map[string]string{}}
	if ws.PreviewBase != nil && !in.IgnoreBase {
		env.Variables = domain.CloneWorkerVariables(ws.PreviewBase.Variables)
		env.R2Bindings = domain.CloneR2Bindings(ws.PreviewBase.R2Bindings)
		env.HyperdriveBindings = cloneHyperdriveBindings(ws.PreviewBase.HyperdriveBindings)
		env.ServiceBindings = maps.Clone(ws.PreviewBase.ServiceBindings)
		env.VersionMetadata = ws.PreviewBase.VersionMetadata
		env.SecretVersions = domain.CloneStringsMap(ws.PreviewBase.SecretVersions)
		env.SecretNames = domain.WorkerSecretNames(env.SecretVersions)
	}
	s.syncWorkerEnvironmentHosts(&env, ws)
	ws.Environments[in.Name] = env
	ws.PreviewRevision++
	st.Workers.Workers[t.ID] = ws
	s.audit(st, p, "workers.environment.create", t.ID+"/"+in.Name, true)
	return env, Created, nil

}

func (s *Service) WorkerEnvironmentDelete(ctx context.Context, st *domain.State, p authorization.Principal, ref WorkerRef) (any, Outcome, error) {
	env := ref.Environment
	if env == appconfig.WorkerBaseline || !appconfig.WorkerEnvValid(env) {
		return nil, Read, domain.NotFound()
	}
	t, e := s.WorkerTarget(st, ref, env, "worker.update", p)
	if e != nil {
		return nil, Read, e
	}
	ws := s.Worker(st, t)
	if _, exists := ws.Environments[env]; !exists {
		return nil, Read, domain.NotFound()
	}
	if WorkerBusy(st, t.ID, env) {
		return nil, Read, domain.Conflict("DEPLOYMENT_BUSY", "Wait for the active version operation")
	}
	for id, configuration := range st.Workers.Configurations {
		if configuration.Worker == t.ID && configuration.Environment == env {
			delete(st.Workers.Configurations, id)
		}
	}
	for id, version := range st.Workers.Versions {
		if version.Worker == t.ID && version.Environment == env {
			delete(st.Workers.Versions, id)
		}
	}
	for id, deployment := range st.Workers.Deployments {
		if deployment.Worker == t.ID && deployment.Environment == env {
			delete(st.Workers.Deployments, id)
		}
	}
	delete(ws.Environments, env)
	ws.PreviewRevision++
	st.Workers.Workers[t.ID] = ws
	s.audit(st, p, "workers.environment.delete", t.ID+"/"+env, true)
	return nil, Deleted, nil

}

func (s *Service) WorkerEnvironmentUpdate(ctx context.Context, st *domain.State, p authorization.Principal, ref WorkerRef, t authorization.Target, env string, in WorkerEnvironmentUpdateInput) (any, Outcome, error) {
	ws := s.Worker(st, t)
	current, exists := ws.Environments[env]
	if !exists {
		return nil, Read, domain.NotFound()
	}
	if current.ConfigRevision != in.Revision {
		return nil, Read, domain.Conflict("REVISION_CONFLICT", "Environment configuration changed")
	}
	if WorkerBusy(st, t.ID, env) {
		return nil, Read, domain.Conflict("DEPLOYMENT_BUSY", "Wait for the active version operation")
	}
	if err := validateWorkerEnvironmentVariables(
		in.Variables,
		current.SecretVersions,
		"Use up to 32 non-reserved uppercase variables, at most 16 KiB",
	); err != nil {
		return nil, Read, err
	}
	if in.Enabled != nil {
		if env == appconfig.WorkerBaseline && !*in.Enabled {
			return nil, Read, domain.Invalid("ENVIRONMENT_INVALID", "The baseline environment cannot be disabled")
		}
		current.Enabled = *in.Enabled
	}
	if in.Variables != nil {
		current.Variables = in.Variables
	}
	s.syncWorkerEnvironmentHosts(&current, ws)
	if in.AssetRetentionSeconds != nil {
		if *in.AssetRetentionSeconds < 0 || *in.AssetRetentionSeconds > 90*24*60*60 {
			return nil, Read, domain.Invalid("ENVIRONMENT_INVALID", "Invalid asset retention window")
		}
		current.AssetRetentionSeconds = in.AssetRetentionSeconds
	}
	if in.ServiceBindings != nil {
		bindings, err := s.resolveServiceBindings(ctx, p, t, *in.ServiceBindings)
		if err != nil {
			return nil, Read, err
		}
		current.ServiceBindings = bindings
	}
	if err := s.applyWorkerEnvironmentBindings(ctx, st, workerAccount(t), &current, in); err != nil {
		return nil, Read, err
	}
	current.ConfigRevision++
	ws.Environments[env] = current
	st.Workers.Workers[t.ID] = ws
	return current, Read, nil
}

func validateWorkerEnvironmentVariables(variables map[string]any, secrets map[string]string, invalidMessage string) error {
	if variables == nil {
		return nil
	}
	if !appconfig.WorkerVariablesValid(variables) {
		return domain.Invalid("WORKER_VARIABLES_INVALID", invalidMessage)
	}
	for name := range variables {
		if _, exists := secrets[name]; exists {
			return domain.Conflict("WORKER_BINDING_CONFLICT", "A Secret already uses this binding name")
		}
	}
	return nil
}

func (s *Service) applyWorkerEnvironmentBindings(
	ctx context.Context,
	st *domain.State,
	organization string,
	env *domain.WorkerEnvironment,
	in WorkerEnvironmentUpdateInput,
) error {
	if in.R2Buckets != nil && !s.r2BindingStorageConfigured() {
		return domain.Unavailable("OBJECT_STORAGE_NOT_CONFIGURED", "R2 storage must be configured")
	}
	if err := s.applyBindingPatch(ctx, st, organization, env, in.R2Buckets, in.HyperdriveBindings, in.VersionMetadata); err != nil {
		return err
	}
	return ValidateWorkerBindings(*env)
}

type WorkerEnvironmentSummary struct {
	Name      string   `json:"name"`
	Domains   []string `json:"domains,omitempty"`
	Hosts     []string `json:"hosts,omitempty"`
	Enabled   bool     `json:"enabled"`
	Version   string   `json:"version_id,omitempty"`
	Confirmed string   `json:"confirmed_version_id,omitempty"`
}
