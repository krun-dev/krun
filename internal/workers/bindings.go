package workers

import (
	"context"
	"strings"

	workerartifact "github.com/krun-dev/krun/internal/artifact"
	"github.com/krun-dev/krun/internal/authorization"
	appconfig "github.com/krun-dev/krun/internal/config"
	"github.com/krun-dev/krun/internal/domain"
)

// StageBindings changes desired configuration; callers explicitly snapshot and
// deploy afterward. A nil secret deletes it, while omitted secrets are retained.
type BindingsInput struct {
	ServiceBindings     *map[string]domain.WorkerServiceBinding
	KeepServiceBindings bool
	R2Buckets           *map[string]string
	KeepR2Buckets       bool
	HyperdriveBindings  *map[string]string
	KeepHyperdrive      bool
	VersionMetadata     *string
	KeepVersionMetadata bool
	AssetsBinding       *string
	KeepAssetsBinding   bool
	Variables           map[string]any
	Secrets             map[string]*string
	RemoveBindings      []string
	ReplaceVariables    bool
	ReplaceByName       bool
	KeepPlainVariables  bool
	KeepJSONVariables   bool
	KeepSecrets         bool
	Inherit             []string
}

func (s *Service) StageBindings(ctx context.Context, st *domain.State, p authorization.Principal, ref WorkerRef, in BindingsInput) error {
	env := ref.Environment
	action := "worker.publish"
	authEnv := env
	if env == domain.PreviewBaseName {
		action = "worker.update"
		authEnv = "global"
	}
	target, err := s.WorkerTarget(st, ref, authEnv, action, p)
	if err != nil {
		return err
	}
	worker := s.Worker(st, target)
	current, ok := worker.Environments[env]
	if env == domain.PreviewBaseName {
		current = domain.WorkerEnvironment{Name: env, Enabled: true, Variables: map[string]any{}, SecretVersions: map[string]string{}}
		if worker.PreviewBase != nil {
			current = *worker.PreviewBase
		}
		ok = true
	}
	if !ok || !ref.MatchesEnvironment(current) {
		return domain.NotFound()
	}
	if WorkerBusy(st, target.ID, env) {
		return domain.Conflict("DEPLOYMENT_BUSY", "Wait for the active deployment")
	}
	for _, name := range in.Inherit {
		if binding, exists := current.ServiceBindings[name]; exists {
			if in.ServiceBindings == nil {
				bindings := map[string]domain.WorkerServiceBinding{}
				in.ServiceBindings = &bindings
			}
			(*in.ServiceBindings)[name] = binding
			continue
		}
		if id, exists := current.HyperdriveBindings[name]; exists {
			if in.HyperdriveBindings == nil {
				bindings := map[string]string{}
				in.HyperdriveBindings = &bindings
			}
			(*in.HyperdriveBindings)[name] = id
			continue
		}
		if binding, exists := current.R2Bindings[name]; exists {
			if in.R2Buckets == nil {
				values := map[string]string{}
				in.R2Buckets = &values
			}
			(*in.R2Buckets)[name] = binding.BucketName
			continue
		}
		if name == current.VersionMetadata {
			value := name
			in.VersionMetadata = &value
			continue
		}
		if name == current.AssetsBinding {
			value := name
			in.AssetsBinding = &value
			continue
		}
		if _, secret := current.SecretVersions[name]; !secret {
			if _, plain := current.Variables[name]; !plain {
				return domain.Invalid("WORKER_BINDINGS_INVALID", "Inherited binding does not exist")
			}
		}
	}
	vars := domain.CloneWorkerVariables(current.Variables)
	if in.ReplaceVariables {
		for name, value := range vars {
			_, plain := value.(string)
			if plain && !in.KeepPlainVariables || !plain && !in.KeepJSONVariables {
				delete(vars, name)
			}
		}
	}
	for _, name := range in.Inherit {
		if value, ok := current.Variables[name]; ok {
			vars[name] = value
		}
	}
	secrets := domain.CloneStringsMap(current.SecretVersions)
	if !in.KeepSecrets {
		secrets = map[string]string{}
	}
	removed := make(map[string]bool, len(in.RemoveBindings))
	for _, name := range in.RemoveBindings {
		removed[name] = true
	}
	if in.ReplaceByName {
		// Merge-patch semantics (Preview PATCH): setting a binding name replaces
		// any previous binding with that name regardless of type, while omitted
		// names remain untouched.
		for name := range in.Variables {
			removed[name] = true
		}
		for name := range in.Secrets {
			removed[name] = true
		}
		if in.R2Buckets != nil {
			for name := range *in.R2Buckets {
				removed[name] = true
			}
		}
		if in.HyperdriveBindings != nil {
			for name := range *in.HyperdriveBindings {
				removed[name] = true
			}
		}
		if in.ServiceBindings != nil {
			for name := range *in.ServiceBindings {
				removed[name] = true
			}
		}
		if in.VersionMetadata != nil && *in.VersionMetadata != "" {
			removed[*in.VersionMetadata] = true
		}
		if in.AssetsBinding != nil && *in.AssetsBinding != "" {
			removed[*in.AssetsBinding] = true
		}
	}
	for name := range removed {
		delete(vars, name)
		delete(secrets, name)
	}
	for name, value := range in.Variables {
		vars[name] = value
		delete(secrets, name)
	}
	if !appconfig.WorkerVariablesValid(vars) {
		return domain.Invalid("WORKER_BINDINGS_INVALID", "Invalid variable names or size")
	}
	for name, value := range in.Secrets {
		if !workerSecretInputValid(name, value) {
			return domain.Invalid("WORKER_SECRET_INVALID", "Invalid secret name or size")
		}
		if value == nil {
			delete(secrets, name)
			delete(vars, name)
			continue
		}
		delete(vars, name)
		id, err := s.stageWorkerSecret(st, target, env, name, p.User.ID, *value)
		if err != nil {
			return err
		}
		secrets[name] = id
	}
	if len(secrets) > WorkerSecretMaxCount {
		return domain.Invalid("WORKER_SECRET_INVALID", "At most 100 secrets per environment")
	}
	for name := range secrets {
		if strings.HasPrefix(name, "KRUN_") {
			return domain.Invalid("WORKER_BINDINGS_INVALID", "Reserved binding")
		}
	}
	current.Variables = vars
	current.SecretVersions = secrets
	if len(removed) > 0 {
		if in.R2Buckets == nil && len(current.R2Bindings) > 0 {
			r2 := domain.CloneR2Bindings(current.R2Bindings)
			for name := range removed {
				delete(r2, name)
			}
			current.R2Bindings = r2
		}
		if in.HyperdriveBindings == nil && len(current.HyperdriveBindings) > 0 {
			hyperdrive := domain.CloneHyperdriveBindings(current.HyperdriveBindings)
			for name := range removed {
				delete(hyperdrive, name)
			}
			current.HyperdriveBindings = domain.CloneHyperdriveBindings(hyperdrive)
		}
		if in.ServiceBindings == nil && len(current.ServiceBindings) > 0 {
			services := domain.CloneServiceBindings(current.ServiceBindings)
			for name := range removed {
				delete(services, name)
			}
			current.ServiceBindings = services
		}
		if in.VersionMetadata == nil && removed[current.VersionMetadata] {
			current.VersionMetadata = ""
		}
		if in.AssetsBinding == nil && removed[current.AssetsBinding] {
			current.AssetsBinding = ""
		}
	}
	if in.R2Buckets != nil && len(*in.R2Buckets) > 0 && !s.r2BindingStorageConfigured() {
		return domain.Unavailable("OBJECT_STORAGE_NOT_CONFIGURED", "R2 storage and its cursor key must be configured")
	}
	if in.KeepVersionMetadata && in.VersionMetadata != nil && *in.VersionMetadata == "" && current.VersionMetadata != "" && !removed[current.VersionMetadata] {
		value := current.VersionMetadata
		in.VersionMetadata = &value
	}
	priorR2 := current.R2Bindings
	priorHyperdrive := current.HyperdriveBindings
	if err := s.applyBindingPatch(ctx, st, workerAccount(target), &current, in.R2Buckets, in.HyperdriveBindings, in.VersionMetadata); err != nil {
		return err
	}
	if in.R2Buckets != nil && in.KeepR2Buckets {
		merged := domain.CloneR2Bindings(current.R2Bindings)
		for name, binding := range priorR2 {
			if _, exists := merged[name]; !exists && !removed[name] {
				if merged == nil {
					merged = map[string]domain.WorkerR2Binding{}
				}
				merged[name] = binding
			}
		}
		current.R2Bindings = merged
	}
	if in.HyperdriveBindings != nil && in.KeepHyperdrive {
		merged := domain.CloneHyperdriveBindings(current.HyperdriveBindings)
		for name, id := range priorHyperdrive {
			if _, exists := merged[name]; !exists && !removed[name] {
				if merged == nil {
					merged = map[string]string{}
				}
				merged[name] = id
			}
		}
		current.HyperdriveBindings = merged
	}
	if in.ServiceBindings != nil {
		resolved, err := s.resolveServiceBindings(ctx, p, target, *in.ServiceBindings)
		if err != nil {
			return err
		}
		if in.KeepServiceBindings {
			for name, binding := range domain.CloneServiceBindings(current.ServiceBindings) {
				if _, ok := resolved[name]; !ok && !removed[name] {
					if resolved == nil {
						resolved = map[string]domain.WorkerServiceBinding{}
					}
					resolved[name] = binding
				}
			}
			if len(resolved) > 16 {
				return domain.Invalid("WORKER_BINDINGS_INVALID", "Too many service bindings")
			}
		}
		current.ServiceBindings = resolved
	}
	if in.AssetsBinding != nil {
		if !in.KeepAssetsBinding || *in.AssetsBinding != "" || removed[current.AssetsBinding] {
			current.AssetsBinding = *in.AssetsBinding
		}
	}
	if err := ValidateWorkerBindings(current); err != nil {
		return err
	}
	current.SecretNames = domain.WorkerSecretNames(secrets)
	current.ConfigRevision++
	if env == domain.PreviewBaseName {
		worker.PreviewBase = &current
	} else {
		worker.Environments[env] = current
	}
	st.Workers.Workers[target.ID] = worker
	s.audit(st, p, "workers.bindings.change", target.ID+"/"+env, true)
	return nil
}

func (s *Service) r2BindingStorageConfigured() bool {
	workers := s.Config.Workers
	return workers != nil && workers.ObjectStorage != nil && workers.ObjectStorage.CursorKey != ""
}

func (s *Service) applyBindingPatch(
	ctx context.Context, st *domain.State, organization string, env *domain.WorkerEnvironment,
	r2Buckets, hyperdriveBindings *map[string]string, versionMetadata *string,
) error {
	if r2Buckets != nil {
		resolved, err := resolveR2Bindings(st, organization, *r2Buckets)
		if err != nil {
			return err
		}
		env.R2Bindings = resolved
	}
	if hyperdriveBindings != nil {
		if err := s.validateHyperdriveBindings(ctx, organization, *hyperdriveBindings); err != nil {
			return err
		}
		env.HyperdriveBindings = domain.CloneHyperdriveBindings(*hyperdriveBindings)
	}
	if versionMetadata != nil {
		env.VersionMetadata = *versionMetadata
	}
	return nil
}

func ValidateWorkerBindings(env domain.WorkerEnvironment) error {
	seen := map[string]bool{}
	for name := range env.Variables {
		seen[name] = true
	}
	for name := range env.SecretVersions {
		if seen[name] {
			return domain.Conflict("WORKER_BINDING_CONFLICT", "Binding names must be unique")
		}
		seen[name] = true
	}
	for _, name := range []string{env.VersionMetadata, env.AssetsBinding} {
		if name == "" {
			continue
		}
		if !workerartifact.WorkerAssetBindingName.MatchString(name) || strings.HasPrefix(name, "KRUN_") || workerartifact.WorkerReservedBindings[name] || seen[name] {
			return domain.Invalid("WORKER_BINDING_CONFLICT", "Invalid or duplicate binding name")
		}
		seen[name] = true
	}
	if len(env.R2Bindings) > 100 {
		return domain.Invalid("WORKER_BINDINGS_INVALID", "At most 100 R2 bindings")
	}
	for name, binding := range env.R2Bindings {
		if !workerartifact.WorkerAssetBindingName.MatchString(name) || strings.HasPrefix(name, "KRUN_") || workerartifact.WorkerReservedBindings[name] || seen[name] || binding.BucketID == "" || binding.BucketName == "" {
			return domain.Invalid("WORKER_BINDING_CONFLICT", "Invalid or duplicate R2 binding")
		}
		seen[name] = true
	}
	if len(env.ServiceBindings) > 16 {
		return domain.Invalid("WORKER_BINDINGS_INVALID", "Too many service bindings")
	}
	for name := range env.ServiceBindings {
		if !workerartifact.WorkerAssetBindingName.MatchString(name) || strings.HasPrefix(name, "KRUN_") || workerartifact.WorkerReservedBindings[name] || seen[name] {
			return domain.Invalid("WORKER_BINDING_CONFLICT", "Invalid or duplicate service binding")
		}
		seen[name] = true
	}
	if len(env.HyperdriveBindings) > 32 {
		return domain.Invalid("WORKER_BINDINGS_INVALID", "Too many Hyperdrive bindings")
	}
	for name, id := range env.HyperdriveBindings {
		if !workerartifact.WorkerAssetBindingName.MatchString(name) || strings.HasPrefix(name, "KRUN_") || workerartifact.WorkerReservedBindings[name] || seen[name] || len(id) != 32 {
			return domain.Invalid("WORKER_BINDING_CONFLICT", "Invalid or duplicate Hyperdrive binding")
		}
	}
	return nil
}
