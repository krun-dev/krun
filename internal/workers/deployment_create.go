package workers

import (
	context "context"
	"encoding/json"
	"sort"
	"time"

	workerartifact "github.com/krun-dev/krun/internal/artifact"
	authorization "github.com/krun-dev/krun/internal/authorization"
	appconfig "github.com/krun-dev/krun/internal/config"
	domain "github.com/krun-dev/krun/internal/domain"
	securetoken "github.com/krun-dev/krun/internal/securetoken"
)

type WorkerDeploymentCreateInput struct {
	Versions []domain.WorkerVersionWeight `json:"versions,omitempty"`
	Message  string                       `json:"message,omitempty"`
	Build    string                       `json:"build_id,omitempty"`
	Version  string                       `json:"version_id,omitempty"`
	Revision int                          `json:"expected_revision"`
	Key      string                       `json:"idempotency_key"`
}

func PublicWorkerVersion(version domain.WorkerVersion) domain.WorkerVersion {
	version.SecretNames = domain.WorkerSecretNames(version.SecretVersions)
	return version.WithoutServiceBindingGrants()
}

func WorkerBusy(st *domain.State, worker, env string) bool {
	for _, op := range st.Workers.Operations {
		// A committed operation is already durable and converging; a new
		// publish or config change supersedes it instead of blocking.
		if op.Kind != domain.WorkerVersionURLOperation && op.Worker == worker && op.Environment == env && !appconfig.WorkerTerminal(op.State) && op.State != "committed" {
			return true
		}
	}
	return false
}

func (s *Service) WorkerDeploymentCreate(ctx context.Context, st *domain.State, p authorization.Principal, ref WorkerRef, t authorization.Target, env string, kind string, in WorkerDeploymentCreateInput) (any, Outcome, error) {
	if in.Key == "" || len(in.Key) > 128 || in.Revision < 0 {
		return nil, Read, domain.Invalid("WORKER_VERSION_INVALID", "expected_revision and idempotency_key required")
	}
	ws := s.Worker(st, t)
	current, exists := ws.Environments[env]
	if !exists || !ref.MatchesEnvironment(current) {
		return nil, Read, domain.NotFound()
	}
	key := WorkerIdempotencyKey(t, p, kind, EnvironmentIdempotencyScope(current), in.Key)
	id, e := WorkerIdempotent(st, key, in)
	if e != nil {
		return nil, Read, e
	}
	if id != "" {
		return publicWorkerOperation(t, st.Workers.Operations[id]), Read, nil
	}
	if !current.Enabled {
		return nil, Read, domain.Conflict("ENVIRONMENT_DISABLED", "Target environment is disabled")
	}
	if current.Revision != in.Revision {
		return nil, Read, domain.Conflict("REVISION_CONFLICT", "Environment version changed")
	}
	if WorkerBusy(st, t.ID, env) {
		return nil, Read, domain.Conflict("DEPLOYMENT_BUSY", "Wait for the active version operation")
	}
	input := in
	var version domain.WorkerVersion
	var release domain.WorkerGradualRelease
	if len(in.Message) > 1000 {
		return nil, Read, domain.Invalid("UNSUPPORTED_METADATA", "Deployment message exceeds 1000 bytes")
	}
	if len(in.Versions) > 0 {
		if (kind != "publish" && (kind != "rollback" || len(in.Versions) != 1)) || in.Version != "" || in.Build != "" || len(in.Versions) > 2 {
			return nil, Read, domain.Invalid("WORKER_VERSION_INVALID", "Invalid release targets")
		}
		stable, candidate, weight := in.Versions[0].Version, "", 0
		if len(in.Versions) == 2 {
			candidate = in.Versions[1].Version
			weight = in.Versions[1].Weight
			if stable == candidate || candidate == "" || weight < 0 || weight > domain.WorkerFullWeight ||
				weight > 0 && weight < 10 || in.Versions[0].Weight > 0 && in.Versions[0].Weight < 10 ||
				in.Versions[0].Weight != domain.WorkerFullWeight-weight {
				return nil, Read, domain.Invalid("WORKER_VERSION_INVALID", "Invalid release targets")
			}
			// Keep the orientation of the current pair so equivalent requests
			// from other clients preserve the same set of bucket assignments.
			if current.Candidate == stable || current.Version == candidate {
				stable, candidate = candidate, stable
				weight = domain.WorkerFullWeight - weight
			}
			target, found := st.Workers.Versions[candidate]
			if !found || target.Worker != t.ID || target.Organization != workerAccount(t) || target.Environment != env {
				return nil, Read, domain.NotFound()
			}
		} else if in.Versions[0].Weight != domain.WorkerFullWeight {
			return nil, Read, domain.Invalid("WORKER_VERSION_INVALID", "A single version must receive all traffic")
		}
		in.Version = stable
		release = domain.WorkerGradualRelease{Candidate: candidate, CandidateWeight: weight}
	}
	if kind == "publish" && in.Version != "" && in.Build == "" {
		var exists bool
		version, exists = st.Workers.Versions[in.Version]
		if !exists || version.Worker != t.ID || version.Organization != workerAccount(t) || version.Environment != env {
			return nil, Read, domain.NotFound()
		}
	} else if kind == "publish" {
		if in.Build == "" || in.Version != "" {
			return nil, Read, domain.Invalid("WORKER_VERSION_INVALID", "Publish requires build_id only")
		}
		b, ok := st.Workers.Builds[in.Build]
		if !ok || b.Worker != t.ID || b.Organization != workerAccount(t) {
			return nil, Read, domain.NotFound()
		}
		if b.State != "succeeded" {
			return nil, Read, domain.Conflict("BUILD_NOT_READY", "Build must have a finalized artifact")
		}
		a, ok := st.Workers.Artifacts[b.Artifact]
		if !ok || a.State != "finalized" {
			return nil, Read, domain.Conflict("ARTIFACT_UNAVAILABLE", "Artifact unavailable")
		}
		version = versionSnapshot(workerAccount(t), t.ID, env, a, current)
		version.Configuration = inheritedConfiguration(st, current)
		raw, _ := json.Marshal(version)
		digest := workerartifact.BytesDigest(raw)
		version.ID = "rel-" + digest
		version.Created = time.Now().UTC()
		version.CreatedBy = p.User.ID
		version.CreatedByName = p.User.Name
		if old, ok := st.Workers.Versions[version.ID]; ok {
			version = old
		}
		st.Workers.Versions[version.ID] = version
	} else {
		if in.Version == "" || in.Build != "" {
			return nil, Read, domain.Invalid("WORKER_VERSION_INVALID", "Rollback requires version_id only")
		}
		d, ok := st.Workers.Versions[in.Version]
		if !ok || d.Worker != t.ID || d.Organization != workerAccount(t) || d.Environment != env {
			return nil, Read, domain.NotFound()
		}
		historical := false
		for _, h := range st.Workers.Histories[t.ID+"/"+env] {
			if h.Revision > current.MinHistoryRevision && h.Version == d.ID {
				historical = true
			}
		}
		for _, deployment := range st.Workers.Deployments {
			if deployment.Worker == t.ID && deployment.Environment == env && deployment.Committed != nil &&
				(deployment.Version == d.ID && deployment.CandidateWeight < domain.WorkerFullWeight ||
					deployment.Candidate == d.ID && deployment.CandidateWeight > 0) {
				historical = true
			}
		}
		if !historical {
			return nil, Read, domain.Conflict("ROLLBACK_NOT_PUBLISHED", "Rollback target must be a successfully published version")
		}
		version = d
	}
	return publicWorkerOperation(t, queueWorkerDeployment(st, p, domain.WorkerOperation{
		WorkerGradualRelease: release,
		Kind:                 kind,
		Organization:         workerAccount(t),
		Worker:               t.ID,
		Environment:          env,
		Build:                in.Build,
		Version:              version.ID,
		ExpectedRevision:     current.Revision,
		ConfigRevision:       current.ConfigRevision,
	}, key, input, in.Message)), Queued, nil
}

func publicWorkerOperation(t authorization.Target, op domain.WorkerOperation) domain.WorkerOperation {
	if t.Organization != "" {
		op.Organization = t.Organization
	}
	if t.Workspace != "" {
		op.Workspace = t.Workspace
	}
	return op
}

func queueWorkerDeployment(st *domain.State, p authorization.Principal, op domain.WorkerOperation, key string, input any, messages ...string) domain.WorkerOperation {
	op.ID = securetoken.NewID("op")
	op.State = "queued"
	op.Steps = []domain.WorkerStep{
		{Name: "artifact", State: "pending"},
		{Name: "candidate", State: "pending"},
		{Name: "commit", State: "pending"},
		{Name: "synchronize", State: "pending"},
	}
	op.Created = time.Now().UTC()
	st.Workers.Operations[op.ID] = op
	if op.Kind != domain.WorkerVersionURLOperation {
		RememberDeployment(st, op, messages...)
	}
	st.Workers.OperationPrivate[op.ID] = domain.WorkerOperationPrivate{Actor: WorkerActor(p)}
	if key != "" {
		WorkerRemember(st, key, input, op.ID)
	}
	return op
}

func (s *Service) WorkerOperationGet(ctx context.Context, st *domain.State, p authorization.Principal, ref WorkerRef) (any, Outcome, error) {
	op, ok := st.Workers.Operations[ref.Item]
	if !ok || op.Worker != ref.Worker || op.Organization != ref.RuntimeNamespace() {
		return nil, Read, domain.NotFound()
	}
	t, e := s.WorkerTarget(st, ref, op.Environment, "worker.read", p)
	return publicWorkerOperation(t, op), Read, e

}

func (s *Service) WorkerVersionHistory(ctx context.Context, st *domain.State, p authorization.Principal, ref WorkerRef, options ...VersionPageOptions) (any, Outcome, error) {
	env := ref.Environment
	if !appconfig.WorkerEnvValid(env) {
		return nil, Read, domain.NotFound()
	}
	t, e := s.WorkerTarget(st, ref, env, "worker.version.read", p)
	if e != nil {
		return nil, Read, e
	}
	current, ok := s.WorkerView(st, t).Environments[env]
	if !ok {
		return nil, Read, domain.NotFound()
	}
	items := environmentHistory(st.Workers.Histories[t.ID+"/"+env], current.MinHistoryRevision)
	if len(options) > 0 {
		sort.Slice(items, func(i, j int) bool {
			if items[i].Time.Equal(items[j].Time) {
				return items[i].Operation < items[j].Operation
			}
			return items[i].Time.After(items[j].Time)
		})
	}
	return versionPage(items, options, func(h domain.WorkerHistory) (time.Time, string, string) {
		return h.Time, h.Operation, h.Version + " " + h.Operation + " " + h.Kind
	})

}

func (s *Service) WorkerOperationList(ctx context.Context, st *domain.State, p authorization.Principal, ref WorkerRef) (any, Outcome, error) {
	t, e := s.WorkerCollectionTarget(st, ref, "worker.version.read", p)
	if e != nil {
		return nil, Read, e
	}
	out := []domain.WorkerOperation{}
	for _, op := range st.Workers.Operations {
		if op.Worker != t.ID || op.Organization != workerAccount(t) {
			continue
		}
		target := t
		target.Environment = op.Environment
		d, e := authorization.Authorize(st, p, "worker.version.read", target)
		if e != nil {
			return nil, Read, e
		}
		if d.Allowed {
			out = append(out, publicWorkerOperation(t, op))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created.After(out[j].Created) })
	if len(out) > 100 {
		out = out[:100]
	}
	return collection(out)

}

func (s *Service) WorkerVersionGet(ctx context.Context, st *domain.State, p authorization.Principal, ref WorkerRef) (any, Outcome, error) {
	d, ok := st.Workers.Versions[ref.Item]
	if !ok || d.Worker != ref.Worker || d.Organization != ref.RuntimeNamespace() {
		return nil, Read, domain.NotFound()
	}
	target, e := s.WorkerTarget(st, ref, d.Environment, "worker.version.read", p)
	if e != nil {
		return nil, Read, e
	}
	env, envExists := s.WorkerView(st, target).Environments[d.Environment]
	if !envExists || !ref.MatchesEnvironment(env) {
		return nil, Read, domain.NotFound()
	}
	return PublicWorkerVersion(d), Read, nil

}
