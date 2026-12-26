package storage

import (
	"context"
	"encoding/json"

	"github.com/jackc/pgx/v5"
	"github.com/krun-dev/krun/internal/domain"
)

// loadWorkers fills the public Workers metadata in one round trip. Build
// source/log blobs and repository access tokens are intentionally fetched by
// key only at the endpoints that need them.
func (s *Store) loadWorkers(ctx context.Context, st *domain.State) error {
	if st.Workers == nil {
		st.Workers = domain.NewWorkerState()
	}
	scope, ok := ctx.Value(ReadScopeKey{}).(ReadScope)
	if ok && scope.WorkerActivityOnly {
		return s.loadWorkerActivity(ctx, st, domain.WorkerNamespace(scope.Organization, scope.Workspace), scope.Worker)
	}
	batch := &pgx.Batch{}
	readers := make([]batchReader, 0, 13)
	queueWorkerReads(ctx, batch, &readers)
	return s.runStateBatch(ctx, st, batch, readers)
}

func queueWorkerReads(ctx context.Context, batch *pgx.Batch, readers *[]batchReader) {
	add := func(table, query string, reader batchReader) {
		if queueStateRead(ctx, batch, table, query) {
			*readers = append(*readers, reader)
		}
	}
	add("krun_worker_buckets", `SELECT bucket_id, org_id, name, store_id, enabled, revision, created_at FROM krun_worker_buckets`, readWorkerBuckets)
	add("krun_workers", `SELECT worker_id, org_id, network_profile, repository, domains, repository_revision, domains_revision, site_bar_revision, preview_revision, workers_dev_disabled, site_bar_disabled, preview_urls_disabled, COALESCE((SELECT r.locator FROM krun_resources r WHERE r.resource_id=krun_workers.worker_id AND r.kind='worker'), '') FROM krun_workers`, readWorkers)
	add("krun_worker_placements", `SELECT worker_id, pool_id, org_id, network_profile, role, state, revision, created_at, updated_at FROM krun_worker_placements`, readWorkerPlacements)
	add("krun_worker_environments", `SELECT worker_id, env_name, enabled, config_revision, variables, deployment_revision, min_history_revision, version_id, confirmed_version_id, version_metadata, assets_binding, hyperdrive_bindings, secret_bindings, r2_bindings, candidate_version_id, candidate_weight, service_bindings, gradual_asset_retention_seconds FROM krun_worker_environments`, readWorkerEnvironments)
	add("krun_worker_secret_versions", `SELECT secret_version_id, org_id, worker_id, env_name, name, value_digest, key_version, created_by, created_at FROM krun_worker_secret_versions`, readWorkerSecretVersions)
	add("krun_worker_builds", `SELECT `+workerBuildColumns+` FROM krun_worker_builds`, readWorkerBuilds)
	add("krun_worker_artifacts", `SELECT `+workerArtifactColumns+` FROM krun_worker_artifacts`, readWorkerArtifacts)
	add("krun_worker_versions", `SELECT `+workerVersionColumns+` FROM krun_worker_versions`, readWorkerVersions)
	add("krun_worker_deployments", `SELECT deployment_id,org_id,worker_id,env_name,version_id,operation_id,created_at,expires_at,committed_at,candidate_version_id,candidate_weight,message FROM krun_worker_deployments`, readWorkerDeployments)
	add("krun_worker_operations", `SELECT `+workerOperationColumns+` FROM krun_worker_operations`, readWorkerOperations)
	add("krun_worker_history", `SELECT worker_id, env_name, revision, version_id, operation_id, kind, created_at FROM krun_worker_history ORDER BY created_at DESC`, readWorkerHistory)
	add("krun_worker_idempotency", `SELECT idem_key, digest, target_id FROM krun_worker_idempotency`, readWorkerIdempotency)
	add("krun_worker_configurations", `SELECT configuration_id,org_id,worker_id,env_name,name,message,variables,version_metadata,assets_binding,created_at,hyperdrive_bindings,secret_bindings,r2_bindings FROM krun_worker_configurations`, readWorkerConfigurations)
}

func readWorkers(results pgx.BatchResults, st *domain.State) error {
	ws := st.Workers
	rows, err := results.Query()
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, org, profile, locator string
		var repository, domainsRaw []byte
		var repositoryRevision, domainsRevision, siteBarRevision, previewRevision int
		var workersDevDisabled, siteBarDisabled, previewURLsDisabled bool
		if err = rows.Scan(&id, &org, &profile, &repository, &domainsRaw, &repositoryRevision, &domainsRevision, &siteBarRevision, &previewRevision, &workersDevDisabled, &siteBarDisabled, &previewURLsDisabled, &locator); err != nil {
			return err
		}
		domains := []string{}
		if len(domainsRaw) > 0 {
			if err = json.Unmarshal(domainsRaw, &domains); err != nil {
				return err
			}
			if domains == nil {
				domains = []string{}
			}
		}
		svc := domain.Worker{
			Worker: id, Organization: org, AddressName: locator, NetworkProfile: profile, RepositoryRevision: repositoryRevision,
			DomainsRevision: domainsRevision, SiteBarRevision: siteBarRevision, PreviewRevision: previewRevision,
			WorkersDevDisabled: workersDevDisabled, SiteBarDisabled: siteBarDisabled, PreviewURLsDisabled: previewURLsDisabled,
			Domains: domains, Environments: map[string]domain.WorkerEnvironment{},
		}
		if len(repository) > 0 {
			var src domain.WorkerRepositorySource
			if err = json.Unmarshal(repository, &src); err != nil {
				return err
			}
			svc.Repository = &src
		}
		ws.Workers[id] = svc
	}
	return rows.Err()
}

func readWorkerPlacements(results pgx.BatchResults, st *domain.State) error {
	rows, err := results.Query()
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var placement domain.WorkerPlacement
		if err = rows.Scan(&placement.Worker, &placement.Pool, &placement.Organization, &placement.NetworkProfile,
			&placement.Role, &placement.State, &placement.Revision, &placement.Created, &placement.Updated); err != nil {
			return err
		}
		st.Workers.Placements[domain.WorkerPlacementKey(placement.Worker, placement.Pool)] = placement
	}
	return rows.Err()
}

func readWorkerEnvironments(results pgx.BatchResults, st *domain.State) error {
	ws := st.Workers
	rows, err := results.Query()
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var worker, name string
		var env domain.WorkerEnvironment
		var variables, secretBindings, r2Bindings []byte
		if err = rows.Scan(&worker, &name, &env.Enabled, &env.ConfigRevision, &variables, &env.Revision, &env.MinHistoryRevision, &env.Version, &env.Confirmed, &env.VersionMetadata, &env.AssetsBinding, &env.HyperdriveBindings, &secretBindings, &r2Bindings, &env.Candidate, &env.CandidateWeight, &env.ServiceBindings, &env.AssetRetentionSeconds); err != nil {
			return err
		}
		env.Name = name
		env.Variables = map[string]any{}
		if len(variables) > 0 {
			if err = json.Unmarshal(variables, &env.Variables); err != nil {
				return err
			}
		}
		env.SecretVersions, err = unmarshalSecretBindings(secretBindings)
		if err != nil {
			return err
		}
		env.SecretNames = domain.WorkerSecretNames(env.SecretVersions)
		env.R2Bindings, err = unmarshalR2Bindings(r2Bindings, ws.Buckets)
		if err != nil {
			return err
		}
		svc := ws.Workers[worker]
		if svc.Environments == nil {
			svc.Environments = map[string]domain.WorkerEnvironment{}
		}
		if name == domain.PreviewBaseName {
			svc.PreviewBase = &env
		} else {
			svc.Environments[name] = env
		}
		ws.Workers[worker] = svc
	}
	return rows.Err()
}

func readWorkerSecretVersions(results pgx.BatchResults, st *domain.State) error {
	rows, err := results.Query()
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var version domain.WorkerSecretVersion
		if err = rows.Scan(&version.ID, &version.Organization, &version.Worker, &version.Environment,
			&version.Name, &version.ValueDigest, &version.KeyVersion, &version.CreatedBy, &version.Created); err != nil {
			return err
		}
		st.Workers.SecretVersions[version.ID] = version
	}
	return rows.Err()
}

func readWorkerBuilds(results pgx.BatchResults, st *domain.State) error {
	ws := st.Workers
	rows, err := results.Query()
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		build, e := scanWorkerBuild(rows)
		if e != nil {
			return e
		}
		ws.Builds[build.ID] = build
	}
	return rows.Err()
}

func readWorkerArtifacts(results pgx.BatchResults, st *domain.State) error {
	ws := st.Workers
	rows, err := results.Query()
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		artifact, e := scanWorkerArtifact(rows)
		if e != nil {
			return e
		}
		ws.Artifacts[artifact.ID] = artifact
	}
	return rows.Err()
}

func readWorkerVersions(results pgx.BatchResults, st *domain.State) error {
	ws := st.Workers
	rows, err := results.Query()
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		version, e := scanWorkerVersion(rows)
		if e != nil {
			return e
		}
		for name, binding := range version.R2Bindings {
			b := ws.Buckets[binding.BucketID]
			version.R2Bindings[name] = domain.WorkerR2Binding{StoreID: b.Store, BucketID: binding.BucketID, BucketName: b.Name}
		}
		ws.Versions[version.ID] = version
	}
	return rows.Err()
}

func readWorkerOperations(results pgx.BatchResults, st *domain.State) error {
	ws := st.Workers
	rows, err := results.Query()
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		operation, actor, e := scanWorkerOperation(rows)
		if e != nil {
			return e
		}
		ws.Operations[operation.ID] = operation
		ws.OperationPrivate[operation.ID] = domain.WorkerOperationPrivate{Actor: actor}
	}
	return rows.Err()
}

func readWorkerHistory(results pgx.BatchResults, st *domain.State) error {
	ws := st.Workers
	rows, err := results.Query()
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var worker, env string
		var h domain.WorkerHistory
		if err = rows.Scan(&worker, &env, &h.Revision, &h.Version, &h.Operation, &h.Kind, &h.Time); err != nil {
			return err
		}
		key := worker + "/" + env
		ws.Histories[key] = append(ws.Histories[key], h)
	}
	return rows.Err()
}

func readWorkerIdempotency(results pgx.BatchResults, st *domain.State) error {
	ws := st.Workers
	rows, err := results.Query()
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var key string
		var record domain.WorkerIdempotency
		if err = rows.Scan(&key, &record.Digest, &record.ID); err != nil {
			return err
		}
		ws.Idempotency[key] = record
	}
	return rows.Err()
}
