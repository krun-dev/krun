package workers

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	kubernetes "github.com/krun-dev/krun/internal/adapters/kubernetes"
	runtimeclient "github.com/krun-dev/krun/internal/adapters/runtimeclient"
	appconfig "github.com/krun-dev/krun/internal/config"
	domain "github.com/krun-dev/krun/internal/domain"
	storage "github.com/krun-dev/krun/internal/storage"
)

func (w *Controller) Management(ctx context.Context, pool appconfig.WorkerRuntimePool, pod kubernetes.WorkerPod, baseOverride, path string, payload any) (map[string]any, int, error) {
	return runtimeclient.Call(ctx, w.Http, pool, pod.IP, baseOverride, path, payload)
}

func WorkerMemberIDs(pods []kubernetes.WorkerPod) string {
	ids := []string{}
	for _, p := range pods {
		ids = append(ids, p.UID)
	}
	sort.Strings(ids)
	return strings.Join(ids, ",")
}

func (w *Controller) ProcessOperation(ctx context.Context, op domain.WorkerOperation, state domain.WorkerState, routesReady bool) error {
	if op.State == "committed" {
		scheduled, err := w.Service.Store.ScheduleCommittedOperation(ctx, op.ID)
		if err != nil || !scheduled {
			return err
		}
		return w.observeResourceOperation(ctx, op, state, routesReady)
	}

	claim, owned, err := w.Service.Store.ClaimOperation(ctx, op.ID, w.Replica)
	if err != nil || !owned {
		return err
	}
	workCtx, guard := guardLease(ctx, func(ctx context.Context) (bool, error) {
		return w.Service.Store.RenewOperationClaim(ctx, claim)
	}, "operation lease lost")
	committed, err := w.validateOperation(workCtx, op, state, routesReady, claim)
	lost := guard.stop()
	if err != nil {
		return err
	}
	if !committed {
		return lost
	}
	return w.observeResourceOperation(ctx, op, state, routesReady)
}

type runtimeCapability struct {
	protocolKey   string
	required      float64
	requireRole   string
	waitingReason string
}

func readyMatchesCapability(ready map[string]any, poolID, podUID string, cap runtimeCapability) bool {
	if ready == nil || ready["pool"] != poolID || ready["pod_uid"] != podUID {
		return false
	}
	if cap.requireRole != "" && ready["role"] != cap.requireRole {
		return false
	}
	return ready[cap.protocolKey] == cap.required
}

func (w *Controller) checkServingCapabilities(
	ctx context.Context,
	pool appconfig.WorkerRuntimePool,
	pods []kubernetes.WorkerPod,
	cache map[string]map[string]any,
	caps ...runtimeCapability,
) (string, bool) {
	if len(caps) == 0 {
		return "", true
	}
	for _, pod := range pods {
		serving, cached := cache[pod.UID]
		if !cached {
			var status int
			var err error
			serving, status, err = w.Management(ctx, pool, pod, "", "/ready", nil)
			if err != nil || status != 200 {
				return caps[0].waitingReason, false
			}
			cache[pod.UID] = serving
		}
		for _, cap := range caps {
			if !readyMatchesCapability(serving, pool.ID, pod.UID, cap) {
				return cap.waitingReason, false
			}
		}
	}
	return "", true
}

func (w *Controller) validateOperation(ctx context.Context, op domain.WorkerOperation, state domain.WorkerState, routesReady bool, claim storage.OperationClaim) (bool, error) {
	fail := func(message string) (bool, error) {
		return false, w.Service.Store.FailClaimedOperation(ctx, claim, message)
	}
	note := func(message string) (bool, error) {
		return false, w.Service.Store.NoteClaimedOperation(ctx, claim, message)
	}
	if time.Since(claim.StartedAt) > 180*time.Second {
		return fail("Candidate preparation deadline exceeded")
	}
	placement, placed := domain.ActiveWorkerPlacement(&state, op.Worker)
	pool, ok := w.Config.RuntimePool(placement.Pool)
	if !placed || !ok {
		return fail("Runtime pool unavailable")
	}
	actor := state.OperationPrivate[op.ID].Actor
	action := appconfig.WorkerOperationAction(op.Kind)
	auth, e := w.AuthorizeActor(ctx, actor, op.Worker, op.Environment, action)
	if e != nil {
		return false, e
	}
	if auth != nil {
		return fail("Version permission revoked")
	}
	pods, e := w.Kube.RuntimeMembers(ctx, pool.ID, pool.RuntimeService)
	if e != nil {
		return false, e
	}
	if len(pods) == 0 {
		return note("Waiting for serving runtime members")
	}
	if !routesReady {
		return note("Waiting for Gateway and HTTPRoute confirmation")
	}
	validationPool := pool
	members := pods
	base := ""
	role := "runtime"
	if w.Config.ValidatorPool != "" {
		var found bool
		validationPool, found = w.Config.RuntimePool(w.Config.ValidatorPool)
		if !found {
			return fail("Validation pool unavailable")
		}
		members, e = w.Kube.ValidatorMembers(ctx, validationPool.ID, validationPool.ValidatorService)
		if e != nil {
			return false, e
		}
		base = validationPool.ValidatorManagementBase
		role = "validator"
	}
	if len(members) == 0 {
		return note("Waiting for validation members")
	}
	candidate := members[0]

	// Older serving images also expose /validate, but do not isolate its
	// loader and bindings. Check capability before executing any candidate.
	ready, status, err := w.Management(ctx, validationPool, candidate, base, "/ready", nil)
	readyMatches := ready["validation_protocol"] == float64(1) &&
		ready["role"] == role &&
		ready["pool"] == validationPool.ID
	readyUIDMatches := base != "" || ready["pod_uid"] == candidate.UID
	if err != nil || status != 200 || !readyMatches || !readyUIDMatches {
		return note("Waiting for a runtime image supporting isolated validation")
	}
	servingReady := map[string]map[string]any{}
	if role == "runtime" && base == "" {
		servingReady[candidate.UID] = ready
	}
	if op.Candidate != "" {
		if reason, ok := w.checkServingCapabilities(ctx, pool, pods, servingReady, runtimeCapability{
			protocolKey:   "gradual_release_protocol",
			required:      1,
			waitingReason: "Waiting for serving members to support gradual releases",
		}); !ok {
			return note(reason)
		}
	}
	needsServingCheck := op.Candidate != ""
	targets := []string{op.Version}
	if op.Candidate != "" {
		targets = append(targets, op.Candidate)
	}
	for _, target := range targets {
		version, ok := state.Versions[target]
		if !ok || version.Worker != op.Worker || version.Organization != op.Organization || version.Environment != op.Environment {
			return fail("Version unavailable")
		}
		artifact, ok := state.Artifacts[version.Artifact]
		if !ok {
			return fail("Artifact unavailable")
		}
		code, err := w.ArtifactCode(ctx, artifact)
		if err != nil {
			return fail("Artifact validation failed: " + err.Error())
		}
		if err := checkVersionBindings(code, version); err != nil {
			return fail(err.Error())
		}
		if len(version.HyperdriveBindings) != 0 {
			needsServingCheck = true
			if pool.PublicEgress != "direct" && pool.PrivateEgress != "direct" {
				return fail("Hyperdrive is unavailable in the serving pool")
			}
			if ready["hyperdrive_protocol"] != float64(2) {
				return note("Waiting for a runtime image supporting Hyperdrive")
			}
			if reason, ok := w.checkServingCapabilities(ctx, pool, pods, servingReady, runtimeCapability{
				protocolKey:   "hyperdrive_protocol",
				required:      2,
				requireRole:   "runtime",
				waitingReason: "Waiting for all serving members to support Hyperdrive",
			}); !ok {
				return note(reason)
			}
			if w.Service.validateHyperdriveBindings(ctx, version.Organization, version.HyperdriveBindings) != nil {
				return fail("Hyperdrive configuration is unavailable")
			}
		}
		secrets, err := w.validationSecrets(ctx, version, pool.ID)
		if err != nil {
			return note("Candidate secrets unavailable")
		}

		grant, e := w.ArtifactReadGrant(ctx, artifact)
		if e != nil {
			return note("Artifact credentials unavailable")
		}
		payload := map[string]any{
			"version": version,
			"secrets": secrets,
			"artifact": map[string]any{
				"storage":        runtimeclient.ReadGrantPayload(grant),
				"object_key":     "bundle.tar.gz",
				"size":           artifact.Size,
				"archive_sha256": artifact.ArchiveDigest,
			},
		}
		result, status, e := w.Management(ctx, validationPool, candidate, base, "/validate", payload)
		if e != nil {
			return note("Runtime validation temporarily unavailable")
		}
		if status != 200 {
			if result["code"] == "DEPENDENCY_UNAVAILABLE" {
				slog.Warn(
					"worker validation dependency unavailable",
					"worker_id", op.Worker,
					"version_id", version.ID,
					"member", candidate.Name,
					"error_source", result["error_source"],
					"error_code", result["error_code"],
				)
				return note("Candidate dependency unavailable")
			}
			slog.Warn(
				"worker candidate validation failed",
				"worker_id", op.Worker,
				"version_id", version.ID,
				"member", candidate.Name,
				"code", result["code"],
				"error_source", result["error_source"],
				"error_code", result["error_code"],
			)
			return fail("Candidate validation failed on member " + candidate.Name)
		}

		uidMatches := result["pod_uid"] == candidate.UID
		if base != "" {
			uidMatches = true
		}
		if !uidMatches || result["version_id"] != version.ID || result["archive_sha256"] != version.ArchiveDigest {
			return fail(fmt.Sprintf("Candidate identity mismatch (pod %s uid %s vs %s, version %s vs %s, archive %s vs %s)", candidate.Name, candidate.UID, result["pod_uid"], version.ID, result["version_id"], version.ArchiveDigest, result["archive_sha256"]))
		}
	}
	var after []kubernetes.WorkerPod
	if w.Config.ValidatorPool == "" {
		after, e = w.Kube.RuntimeMembers(ctx, pool.ID, pool.RuntimeService)
	} else {
		after, e = w.Kube.ValidatorMembers(ctx, validationPool.ID, validationPool.ValidatorService)
	}
	if e != nil {
		return false, e
	}
	if WorkerMemberIDs(after) != WorkerMemberIDs(members) {
		return note("Validation membership changed; validating again")
	}
	if role == "validator" && needsServingCheck {
		serving, err := w.Kube.RuntimeMembers(ctx, pool.ID, pool.RuntimeService)
		if err != nil {
			return false, err
		}
		if WorkerMemberIDs(serving) != WorkerMemberIDs(pods) {
			return note("Serving membership changed; validating again")
		}
	}

	auth, e = w.AuthorizeActor(ctx, actor, op.Worker, op.Environment, action)
	if e != nil {
		return false, e
	}
	if auth != nil {
		return fail("Version permission revoked")
	}
	if op.Kind == domain.WorkerVersionURLOperation {
		return w.Service.Store.CommitVersionURL(ctx, claim)
	}
	retention := time.Duration(w.Config.GradualAssetRetentionSeconds) * time.Second
	if retention == 0 {
		retention = 24 * time.Hour
	}
	return w.Service.Store.CommitOperation(ctx, claim, retention)
}
func (w *Controller) validationSecrets(ctx context.Context, version domain.WorkerVersion, pool string) (map[string]any, error) {
	values := map[string]string{}
	if version.SecretDigest != "" {
		digest, encrypted, err := w.Service.Store.EncryptedVersionSecrets(ctx, version.ID, pool)
		if err != nil {
			return nil, err
		}
		if digest != version.SecretDigest {
			return nil, fmt.Errorf("candidate secret binding mismatch")
		}
		values, err = DecryptWorkerSecrets(w.Config, digest, encrypted)
		if err != nil {
			return nil, err
		}
	}
	return map[string]any{
		"version_id":    version.ID,
		"secret_digest": version.SecretDigest,
		"values":        values,
	}, nil
}
