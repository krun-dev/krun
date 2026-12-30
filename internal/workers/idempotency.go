package workers

import (
	"encoding/json"

	workerartifact "github.com/krun-dev/krun/internal/artifact"
	authorization "github.com/krun-dev/krun/internal/authorization"
	appconfig "github.com/krun-dev/krun/internal/config"
	domain "github.com/krun-dev/krun/internal/domain"
)

func WorkerIdempotent(st *domain.State, key string, in any) (string, error) {
	if key == "" {
		return "", domain.Invalid("IDEMPOTENCY_REQUIRED", "An idempotency_key is required")
	}
	raw, _ := json.Marshal(in)
	record, ok := st.Workers.Idempotency[key]
	if !ok {
		return "", nil
	}
	if record.Digest != workerartifact.BytesDigest(raw) {
		return "", domain.Conflict("IDEMPOTENCY_CONFLICT", "Idempotency key used for another request")
	}
	return record.ID, nil
}

// EnvironmentIdempotencyScope returns the durable idempotency key segment for
// an environment. Production and @previews-base are permanent singletons whose
// persisted idempotency keys use their fixed names, preserving cross-version
// retry compatibility across rolling upgrades. Preview environments can be
// deleted and recreated under the same name, so they scope idempotency by
// their non-reusable instance_id.
func EnvironmentIdempotencyScope(env domain.WorkerEnvironment) string {
	if env.Name == appconfig.WorkerBaseline || env.Name == domain.PreviewBaseName || env.InstanceID == "" {
		return env.Name
	}
	return env.InstanceID
}

func WorkerIdempotencyKey(t authorization.Target, p authorization.Principal, kind, env, key string) string {
	return workerAccount(t) + "/" + t.ID + "/" + p.User.ID + "/" + kind + "/" + env + "/" + key
}

func WorkerRemember(st *domain.State, key string, in any, id string) {
	raw, _ := json.Marshal(in)
	st.Workers.Idempotency[key] = domain.WorkerIdempotency{Digest: workerartifact.BytesDigest(raw), ID: id}
}
