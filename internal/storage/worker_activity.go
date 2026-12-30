package storage

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/krun-dev/krun/internal/domain"
)

// loadWorkerActivity reads only environment names for authorization and the
// worker's unfinished builds and operations. Terminal history and release
// metadata belong to the full overview.
func (s *Store) loadWorkerActivity(ctx context.Context, st *domain.State, org, worker string) error {
	batch := &pgx.Batch{}
	batch.Queue(`SELECT env_name FROM krun_worker_environments WHERE worker_id=$1 AND env_name<>$2`, worker, domain.PreviewBaseName)
	batch.Queue(`SELECT `+workerBuildColumns+` FROM krun_worker_builds
		WHERE org_id=$1 AND worker_id=$2 AND state NOT IN ('succeeded','failed')`, org, worker)
	batch.Queue(`SELECT `+workerOperationColumns+` FROM krun_worker_operations
		WHERE org_id=$1 AND worker_id=$2 AND state NOT IN ('succeeded','failed','available','superseded')`, org, worker)
	results := s.pool.SendBatch(ctx, batch)
	defer results.Close()

	rows, err := results.Query()
	if err != nil {
		return err
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	envs := make(map[string]domain.WorkerEnvironment, len(names))
	for _, name := range names {
		envs[name] = domain.WorkerEnvironment{Name: name}
	}
	st.Workers.Workers[worker] = domain.Worker{Worker: worker, Organization: org, Environments: envs}

	if err := readWorkerBuilds(results, st); err != nil {
		return err
	}
	return readWorkerOperations(results, st)
}

// loadWorkerSiteBar reads only the target Worker's site-bar fields without
// loading builds, versions, deployments, operations, or history tables.
func (s *Store) loadWorkerSiteBar(ctx context.Context, st *domain.State, org, worker string) error {
	var (
		id, orgID, profile, locator                       string
		repository, domainsRaw                            []byte
		repositoryRev, domainsRev, siteBarRev, previewRev int
		workersDevDisabled, siteBarDisabled               bool
		previewURLsDisabled                               bool
	)
	err := s.pool.QueryRow(ctx, `SELECT worker_id, org_id, network_profile, repository, domains, repository_revision, domains_revision, site_bar_revision, preview_revision, workers_dev_disabled, site_bar_disabled, preview_urls_disabled, COALESCE((SELECT r.locator FROM krun_resources r WHERE r.resource_id=krun_workers.worker_id AND r.kind='worker'), '')
		FROM krun_workers WHERE worker_id=$1 AND org_id=$2`, worker, org).Scan(
		&id, &orgID, &profile, &repository, &domainsRaw,
		&repositoryRev, &domainsRev, &siteBarRev, &previewRev,
		&workersDevDisabled, &siteBarDisabled, &previewURLsDisabled, &locator,
	)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil
		}
		return err
	}
	st.Workers.Workers[id] = domain.Worker{
		Worker: id, Organization: orgID, AddressName: locator, NetworkProfile: profile,
		RepositoryRevision: repositoryRev, DomainsRevision: domainsRev,
		SiteBarRevision: siteBarRev, PreviewRevision: previewRev,
		WorkersDevDisabled: workersDevDisabled, SiteBarDisabled: siteBarDisabled,
		PreviewURLsDisabled: previewURLsDisabled,
		Domains:             []string{}, Environments: map[string]domain.WorkerEnvironment{},
	}
	return nil
}

// The console polls this projection. The unqualified overview remains the
// complete snapshot used by CLI build groups and other snapshot consumers.
func queueWorkerOverview(batch *pgx.Batch, readers *[]batchReader, scope ReadScope) {
	account := domain.WorkerNamespace(scope.Organization, scope.Workspace)
	batch.Queue(`SELECT `+workerBuildColumns+` FROM krun_worker_builds
        WHERE org_id=$1 AND worker_id=$2 AND (state NOT IN ('succeeded','failed') OR build_id=$3)`, account, scope.Worker, scope.WatchBuild)
	batch.Queue(`SELECT `+workerVersionColumns+` FROM krun_worker_versions v
        WHERE v.org_id=$1 AND v.worker_id=$2 AND EXISTS (
          SELECT 1 FROM krun_worker_environments e WHERE e.worker_id=v.worker_id AND e.env_name=v.env_name
            AND v.version_id IN (e.version_id, e.confirmed_version_id, e.candidate_version_id))`, account, scope.Worker)
	batch.Queue(`SELECT DISTINCT ON (h.env_name) h.worker_id,h.env_name,h.revision,h.version_id,h.operation_id,h.kind,h.created_at
        FROM krun_worker_history h JOIN krun_worker_environments e USING(worker_id,env_name)
        WHERE h.worker_id=$1 AND h.revision>e.min_history_revision
        ORDER BY h.env_name,h.created_at DESC,h.revision DESC`, scope.Worker)
	// Keep unfinished operations even when another environment is very busy.
	batch.Queue(`SELECT `+workerOperationColumns+` FROM krun_worker_operations
        WHERE org_id=$1 AND worker_id=$2 AND kind<>$3 AND
            (state NOT IN ('succeeded','failed','available','superseded') OR operation_id IN (
                SELECT operation_id FROM krun_worker_operations WHERE org_id=$1 AND worker_id=$2 AND kind<>$3
                ORDER BY created_at DESC,operation_id LIMIT 100))`, account, scope.Worker, domain.WorkerVersionURLOperation)
	*readers = append(*readers, readWorkerBuilds, readWorkerVersions, readWorkerHistory, readWorkerOperations)
}
