package storage

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/krun-dev/krun/internal/domain"
)

// EdgeConfigProjection reads only the normalized entities required by edge
// routing. It deliberately does not load users, builds, artifacts, operations,
// history or idempotency rows. A repeatable-read transaction keeps its rows consistent.
func (s *Store) EdgeConfigState(ctx context.Context, ids []string) (*domain.State, error) {

	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	st := domain.NewState()
	st.Workers.ProjectionWorkers = ids
	hostnames, err := edgeManagedHostnames(ctx, tx, ids)
	if err != nil {
		return nil, err
	}
	st.Workers.ManagedHostnames = hostnames
	targetIDs := ids
	if ids != nil {
		targetIDs = append([]string{}, ids...)
		for _, hostname := range hostnames {
			for _, route := range hostname.Routes {
				targetIDs = append(targetIDs, route.Worker)
			}
		}
	}
	rows, err := tx.Query(ctx, `SELECT s.worker_id, s.org_id, r.org_id, s.network_profile, r.locator, COALESCE(r.workspace_id,''), s.workers_dev_disabled, s.preview_urls_disabled
		FROM krun_workers s
		JOIN krun_resources r ON r.resource_id=s.worker_id AND r.kind='worker' AND COALESCE(r.workspace_id,r.org_id)=s.org_id
		JOIN krun_organizations o ON o.org_id=r.org_id
		WHERE ($1::text[] IS NULL OR s.worker_id=ANY($1))
		ORDER BY s.worker_id`, targetIDs)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var worker, namespace, organization, profile, locator, workspace string
		var workersDevDisabled, previewURLsDisabled bool
		if err = rows.Scan(&worker, &namespace, &organization, &profile, &locator, &workspace, &workersDevDisabled, &previewURLsDisabled); err != nil {
			rows.Close()
			return nil, err
		}
		st.Organizations[organization] = domain.Organization{ID: organization}
		st.Resources[worker] = domain.Resource{ID: worker, Kind: "worker", Organization: organization, Workspace: workspace, Locator: locator}
		st.Workers.Workers[worker] = domain.Worker{Worker: worker, Organization: namespace, NetworkProfile: profile, WorkersDevDisabled: workersDevDisabled, PreviewURLsDisabled: previewURLsDisabled, Environments: map[string]domain.WorkerEnvironment{}}
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = tx.Query(ctx, `SELECT p.worker_id, p.pool_id, p.org_id, p.network_profile,
		p.role, p.state, p.revision, p.created_at, p.updated_at
		FROM krun_worker_placements p
		JOIN krun_workers s ON s.worker_id=p.worker_id AND s.org_id=p.org_id
		JOIN krun_resources r ON r.resource_id=s.worker_id AND r.kind='worker' AND COALESCE(r.workspace_id,r.org_id)=s.org_id
		JOIN krun_organizations o ON o.org_id=r.org_id
		WHERE ($1::text[] IS NULL OR s.worker_id=ANY($1))
		ORDER BY p.worker_id, p.pool_id`, targetIDs)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var placement domain.WorkerPlacement
		if err = rows.Scan(&placement.Worker, &placement.Pool, &placement.Organization, &placement.NetworkProfile,
			&placement.Role, &placement.State, &placement.Revision, &placement.Created, &placement.Updated); err != nil {
			rows.Close()
			return nil, err
		}
		st.Workers.Placements[domain.WorkerPlacementKey(placement.Worker, placement.Pool)] = placement
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = tx.Query(ctx, `SELECT d.worker_id, d.domain_id
		FROM krun_worker_domains d
		JOIN krun_workers s ON s.worker_id=d.worker_id
		JOIN krun_resources r ON r.resource_id=s.worker_id AND r.kind='worker' AND COALESCE(r.workspace_id,r.org_id)=s.org_id
		JOIN krun_organizations o ON o.org_id=r.org_id
		WHERE ($1::text[] IS NULL OR s.worker_id=ANY($1))
		ORDER BY d.worker_id, d.ordinal`, targetIDs)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var worker, domain string
		if err = rows.Scan(&worker, &domain); err != nil {
			rows.Close()
			return nil, err
		}
		item, ok := st.Workers.Workers[worker]
		if ok {
			item.Domains = append(item.Domains, domain)
			st.Workers.Workers[worker] = item
		}
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = tx.Query(ctx, `SELECT e.worker_id, e.env_name, e.enabled, e.version_id, e.candidate_version_id, e.candidate_weight
		FROM krun_worker_environments e
		JOIN krun_workers s ON s.worker_id=e.worker_id
		JOIN krun_resources r ON r.resource_id=s.worker_id AND r.kind='worker' AND COALESCE(r.workspace_id,r.org_id)=s.org_id
		JOIN krun_organizations o ON o.org_id=r.org_id
		WHERE e.env_name<>'@previews-base' AND ($1::text[] IS NULL OR s.worker_id=ANY($1))
		ORDER BY e.worker_id, e.env_name`, targetIDs)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var worker, name, version, candidate string
		var weight int
		var enabled bool
		if err = rows.Scan(&worker, &name, &enabled, &version, &candidate, &weight); err != nil {
			rows.Close()
			return nil, err
		}
		item, ok := st.Workers.Workers[worker]
		if ok {
			item.Environments[name] = domain.WorkerEnvironment{Name: name, Enabled: enabled, Version: version, WorkerGradualRelease: domain.WorkerGradualRelease{Candidate: candidate, CandidateWeight: weight}}
			st.Workers.Workers[worker] = item
		}
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = tx.Query(ctx, `SELECT rel.version_id, rel.org_id, rel.worker_id, rel.env_name,
		rel.artifact_id, rel.profile, rel.archive_digest, rel.module_digest,
		rel.compatibility_date, rel.compatibility_flags, rel.config_revision,
		rel.variables, rel.secret_digest, rel.created_at, rel.version_metadata, rel.assets_binding, rel.tag, rel.message, rel.created_by, rel.created_by_name, rel.configuration_id, rel.hyperdrive_bindings, rel.service_bindings, rel.version_url
		FROM krun_worker_versions rel
		JOIN krun_worker_environments e ON ((rel.version_url AND rel.created_at>$2 AND e.enabled) OR rel.version_id IN (e.version_id,e.candidate_version_id) OR EXISTS(SELECT 1 FROM krun_worker_retained_assets a WHERE a.worker_id=e.worker_id AND a.env_name=e.env_name AND a.version_id=rel.version_id AND a.expires_at>now()) OR EXISTS(SELECT 1 FROM krun_worker_deployments d WHERE d.candidate_version_id='' AND rel.version_id=d.version_id AND d.committed_at IS NOT NULL AND d.expires_at>now()))
			AND e.worker_id=rel.worker_id AND e.env_name=rel.env_name
		JOIN krun_workers s ON s.worker_id=e.worker_id AND s.org_id=rel.org_id
		JOIN krun_resources r ON r.resource_id=s.worker_id AND r.kind='worker' AND COALESCE(r.workspace_id,r.org_id)=s.org_id
		JOIN krun_organizations o ON o.org_id=r.org_id
		WHERE ($1::text[] IS NULL OR s.worker_id=ANY($1))
		ORDER BY rel.version_id`, targetIDs, time.Now().Add(-WorkerArtifactRetain))
	if err != nil {
		return nil, err
	}
	if err = readVersionRows(rows, st.Workers); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	rows, err = tx.Query(ctx, `SELECT deployment_id,org_id,worker_id,env_name,version_id,operation_id,created_at,expires_at,committed_at,candidate_version_id,candidate_weight,message FROM krun_worker_deployments WHERE committed_at IS NOT NULL AND expires_at>now() AND ($1::text[] IS NULL OR worker_id=ANY($1))`, targetIDs)
	if err != nil {
		return nil, err
	}
	if err = readDeploymentRows(rows, st.Workers); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	rows, err = tx.Query(ctx, `SELECT worker_id,env_name,version_id,expires_at FROM krun_worker_retained_assets
		WHERE expires_at>now() AND ($1::text[] IS NULL OR worker_id=ANY($1))
		ORDER BY worker_id,env_name,expires_at DESC,version_id`, targetIDs)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var worker, name string
		var item domain.RetainedWorkerVersion
		if err = rows.Scan(&worker, &name, &item.Version, &item.Expires); err != nil {
			rows.Close()
			return nil, err
		}
		owner := st.Workers.Workers[worker]
		if environment, ok := owner.Environments[name]; ok {
			environment.RetainedAssets = append(environment.RetainedAssets, item)
			owner.Environments[name] = environment
		}
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	if err := loadVersionStorage(ctx, tx, st.Workers.Versions); err != nil {
		return nil, err
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	return st, nil
}
