package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"sort"

	"github.com/jackc/pgx/v5"
	"github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/securetoken"
	"github.com/krun-dev/krun/internal/storage/models"
)

// persistWorkers writes only changed Workers rows. Operation and build state
// transitions use conditional updates so a concurrent claimer wins cleanly and
// this writer simply skips; that is the extent of the concurrency guarantee
// (AGENTS.md section 9: builds and versions converge eventually).
func (s *Store) persistWorkers(ctx context.Context, before, after *domain.State, audits []domain.Audit) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err = guardWorkspaceWrite(ctx, tx); err != nil {
		return err
	}
	if err = s.writeWorkerBuckets(ctx, tx, before.Workers, after.Workers); err != nil {
		return err
	}
	writtenInstances, err := writeWorkersDiffWithInstances(ctx, tx, before, after)
	if err != nil {
		return err
	}
	if err = s.writeWorkerConfigurations(ctx, tx, before, after, writtenInstances); err != nil {
		return err
	}
	if err = insertAudits(ctx, tx, audits); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

type envInstanceKey struct {
	worker string
	env    string
}

func writeWorkersDiff(ctx context.Context, tx pgx.Tx, before, after *domain.State) error {
	_, err := writeWorkersDiffWithInstances(ctx, tx, before, after)
	return err
}

func writeWorkersDiffWithInstances(ctx context.Context, tx pgx.Tx, before, after *domain.State) (map[envInstanceKey]string, error) {
	bw, aw := before.Workers, after.Workers
	if bw == nil {
		bw = domain.NewWorkerState()
	}
	if aw == nil {
		aw = domain.NewWorkerState()
	}
	// Reserve idempotency keys before inserting their build/operation rows.
	// The unique key is the cross-replica arbiter; a losing request rolls this
	// transaction back before it can create a second target.
	if err := writeIdempotency(ctx, tx, bw, aw); err != nil {
		return nil, err
	}
	if err := writeWorkerSecretVersions(ctx, tx, bw, aw, after.PendingWorkerSecrets); err != nil {
		return nil, err
	}
	// Lock and pin referenced artifacts before touching krun_workers or
	// krun_worker_builds so lock acquisition order matches
	// FinishClaimedBuildWithArtifact (artifacts -> builds -> workers).
	if err := writeArtifacts(ctx, tx, bw, aw); err != nil {
		return nil, err
	}
	if err := pinVersionArtifacts(ctx, tx, bw, aw); err != nil {
		return nil, err
	}
	writtenInstances := map[envInstanceKey]string{}
	if err := writeWorkersWithInstances(ctx, tx, bw, aw, writtenInstances); err != nil {
		return nil, err
	}
	// Lock and verify the owning environment instance row FOR SHARE for every
	// newly written environment-scoped child record (versions, configurations,
	// deployments, operations, builds, and secrets) so concurrent Preview
	// delete+recreate can never accept writes from an in-flight stale instance.
	if err := guardEnvironmentInstances(ctx, tx, bw, aw, writtenInstances); err != nil {
		return nil, err
	}
	if err := writePlacements(ctx, tx, bw, aw); err != nil {
		return nil, err
	}
	if err := writeBuilds(ctx, tx, bw, aw); err != nil {
		return nil, err
	}
	if err := writeVersionsWithPin(ctx, tx, bw, aw, false); err != nil {
		return nil, err
	}
	if err := pinReferencedVersions(ctx, tx, bw, aw); err != nil {
		return nil, err
	}
	if err := writeDeployments(ctx, tx, bw, aw); err != nil {
		return nil, err
	}
	if err := writeOperations(ctx, tx, bw, aw); err != nil {
		return nil, err
	}
	if err := writeHistories(ctx, tx, bw, aw); err != nil {
		return nil, err
	}
	return writtenInstances, nil
}

func expectedEnvironmentInstance(bw, aw *domain.WorkerState, written map[envInstanceKey]string, worker, env string) string {
	if worker == "" || env == "" || env == domain.PreviewBaseName {
		return ""
	}
	if id := written[envInstanceKey{worker: worker, env: env}]; id != "" {
		return id
	}
	if bw != nil {
		if w, ok := bw.Workers[worker]; ok {
			if e, ok := w.Environments[env]; ok && e.InstanceID != "" {
				return e.InstanceID
			}
		}
	}
	if aw != nil {
		if w, ok := aw.Workers[worker]; ok {
			if e, ok := w.Environments[env]; ok && e.InstanceID != "" {
				return e.InstanceID
			}
		}
	}
	return ""
}

func guardEnvironmentInstances(ctx context.Context, tx pgx.Tx, bw, aw *domain.WorkerState, written map[envInstanceKey]string) error {
	guards := map[envInstanceKey]string{}
	add := func(worker, env, explicit string) error {
		if worker == "" || env == "" || env == domain.PreviewBaseName {
			return nil
		}
		if w, exists := aw.Workers[worker]; !exists {
			return nil
		} else if _, envExists := w.Environments[env]; !envExists {
			// If this transaction itself deleted the environment, writeWorkers
			// already verified instance_id on the exclusive DELETE CAS.
			return nil
		}
		id := explicit
		if id == "" {
			id = expectedEnvironmentInstance(bw, aw, written, worker, env)
		}
		if id == "" {
			return nil
		}
		key := envInstanceKey{worker: worker, env: env}
		if prev, exists := guards[key]; exists && prev != id {
			return domain.Conflict("REVISION_CONFLICT", "Environment instance changed")
		}
		guards[key] = id
		return nil
	}
	for id, v := range aw.Versions {
		if _, existed := bw.Versions[id]; existed {
			continue
		}
		if err := add(v.Worker, v.Environment, v.EnvInstanceID); err != nil {
			return err
		}
	}
	for id, c := range aw.Configurations {
		if _, existed := bw.Configurations[id]; existed {
			continue
		}
		if err := add(c.Worker, c.Environment, ""); err != nil {
			return err
		}
	}
	for id, d := range aw.Deployments {
		if _, existed := bw.Deployments[id]; existed {
			continue
		}
		if err := add(d.Worker, d.Environment, ""); err != nil {
			return err
		}
	}
	for id, op := range aw.Operations {
		if _, existed := bw.Operations[id]; existed {
			continue
		}
		if err := add(op.Worker, op.Environment, ""); err != nil {
			return err
		}
	}
	for id, b := range aw.Builds {
		if _, existed := bw.Builds[id]; existed {
			continue
		}
		if err := add(b.Worker, b.Environment, ""); err != nil {
			return err
		}
	}
	for id, sv := range aw.SecretVersions {
		if _, existed := bw.SecretVersions[id]; existed {
			continue
		}
		if err := add(sv.Worker, sv.Environment, ""); err != nil {
			return err
		}
	}
	if len(guards) == 0 {
		return nil
	}
	keys := make([]envInstanceKey, 0, len(guards))
	for key := range guards {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].worker != keys[j].worker {
			return keys[i].worker < keys[j].worker
		}
		return keys[i].env < keys[j].env
	})
	for _, key := range keys {
		var ok int
		err := tx.QueryRow(ctx, `SELECT 1 FROM krun_worker_environments
			WHERE worker_id=$1 AND env_name=$2 AND instance_id=$3
			FOR SHARE`, key.worker, key.env, guards[key]).Scan(&ok)
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.Conflict("REVISION_CONFLICT", "Environment instance changed")
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func writeWorkers(ctx context.Context, tx pgx.Tx, bw, aw *domain.WorkerState) error {
	return writeWorkersWithInstances(ctx, tx, bw, aw, nil)
}

func writeWorkersWithInstances(ctx context.Context, tx pgx.Tx, bw, aw *domain.WorkerState, writtenInstances map[envInstanceKey]string) error {
	for id, svc := range aw.Workers {
		old, existed := bw.Workers[id]
		settingsChanged := !reflect.DeepEqual(old.ScriptSettings, svc.ScriptSettings)
		repositoryChanged := !existed || old.RepositoryRevision != svc.RepositoryRevision || !reflect.DeepEqual(old.Repository, svc.Repository)
		domainsChanged := existed && old.DomainsRevision != svc.DomainsRevision
		siteBarChanged := existed && old.SiteBarRevision != svc.SiteBarRevision
		profileChanged := existed && old.NetworkProfile != svc.NetworkProfile
		previewSetChanged := !existed && PreviewCount(svc.Environments) > 0 || existed && !samePreviewSet(old.Environments, svc.Environments)
		if repositoryChanged {
			var repository []byte
			if svc.Repository != nil {
				raw, err := json.Marshal(svc.Repository)
				if err != nil {
					return err
				}
				repository = raw
			}
			domains := svc.Domains
			if domains == nil {
				domains = []string{}
			}
			domainsJSON, err := json.Marshal(domains)
			if err != nil {
				return err
			}
			if !existed {
				tag, err := tx.Exec(ctx, `INSERT INTO krun_workers
					(worker_id, org_id, network_profile, repository, domains, repository_revision, domains_revision, site_bar_revision, preview_revision, workers_dev_disabled, preview_urls_disabled, site_bar_disabled,script_settings)
					VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13) ON CONFLICT (worker_id) DO NOTHING`, id, svc.Organization,
					svc.NetworkProfile, repository, domainsJSON, svc.RepositoryRevision, svc.DomainsRevision, svc.SiteBarRevision, svc.PreviewRevision, svc.WorkersDevDisabled, svc.PreviewURLsDisabled, svc.SiteBarDisabled, svc.ScriptSettings)
				if err != nil {
					return err
				}
				// A default row may be materialised by two otherwise independent
				// requests (for example, the first two builds). That insert is
				// idempotent. A non-default mutation must report a lost insert,
				// since only an existing row goes through the UPDATE checks below.
				if tag.RowsAffected() == 0 && (svc.RepositoryRevision != 0 || svc.Repository != nil || svc.DomainsRevision != 0 || svc.SiteBarRevision != 0 || svc.PreviewRevision != 0 || settingsChanged) {
					return domain.Conflict("REVISION_CONFLICT", "Worker configuration changed")
				}
			} else {
				if svc.RepositoryRevision != old.RepositoryRevision+1 {
					return domain.Conflict("REVISION_CONFLICT", "Repository configuration changed")
				}
				tag, err := tx.Exec(ctx, `UPDATE krun_workers
					SET repository=$2, repository_revision=$3, updated_at=now()
					WHERE worker_id=$1 AND repository_revision=$4`, id, repository, svc.RepositoryRevision, old.RepositoryRevision)
				if err != nil {
					return err
				}
				if tag.RowsAffected() != 1 {
					return domain.Conflict("REVISION_CONFLICT", "Repository configuration changed")
				}
			}
		}
		if existed && old.DomainsRevision != svc.DomainsRevision {
			if svc.DomainsRevision != old.DomainsRevision+1 {
				return domain.Conflict("REVISION_CONFLICT", "Domain configuration changed")
			}
			domains := svc.Domains
			if domains == nil {
				domains = []string{}
			}
			domainsJSON, err := json.Marshal(domains)
			if err != nil {
				return err
			}
			tag, err := tx.Exec(ctx, `UPDATE krun_workers
				SET domains_revision=$2, network_profile=$4, workers_dev_disabled=$5, preview_urls_disabled=$6, domains=$7, updated_at=now()
				WHERE worker_id=$1 AND domains_revision=$3`, id, svc.DomainsRevision, old.DomainsRevision, svc.NetworkProfile, svc.WorkersDevDisabled, svc.PreviewURLsDisabled, domainsJSON)
			if err != nil {
				return err
			}
			if tag.RowsAffected() != 1 {
				return domain.Conflict("REVISION_CONFLICT", "Domain configuration changed")
			}
		}
		if existed && settingsChanged {
			tag, err := tx.Exec(ctx, `UPDATE krun_workers SET script_settings=$2, updated_at=now()
 WHERE worker_id=$1 AND script_settings=$3`, id, svc.ScriptSettings, old.ScriptSettings)
			if err != nil {
				return err
			}
			if tag.RowsAffected() != 1 {
				return domain.Conflict("REVISION_CONFLICT", "Worker script settings changed")
			}
		}
		if siteBarChanged {
			if svc.SiteBarRevision != old.SiteBarRevision+1 {
				return domain.Conflict("REVISION_CONFLICT", "Site bar configuration changed")
			}
			tag, err := tx.Exec(ctx, `UPDATE krun_workers
				SET site_bar_revision=$2, site_bar_disabled=$4, updated_at=now()
				WHERE worker_id=$1 AND site_bar_revision=$3`, id, svc.SiteBarRevision, old.SiteBarRevision, svc.SiteBarDisabled)
			if err != nil {
				return err
			}
			if tag.RowsAffected() != 1 {
				return domain.Conflict("REVISION_CONFLICT", "Site bar configuration changed")
			}
		}
		if profileChanged && !domainsChanged {
			tag, err := tx.Exec(ctx, `UPDATE krun_workers SET network_profile=$2, updated_at=now()
				WHERE worker_id=$1 AND network_profile=$3`, id, svc.NetworkProfile, old.NetworkProfile)
			if err != nil {
				return err
			}
			if tag.RowsAffected() != 1 {
				return domain.Conflict("REVISION_CONFLICT", "Runtime placement changed")
			}
		}
		if existed && previewSetChanged {
			if svc.PreviewRevision != old.PreviewRevision+1 {
				return domain.Conflict("REVISION_CONFLICT", "Preview environments changed")
			}
			tag, err := tx.Exec(ctx, `UPDATE krun_workers
				SET preview_revision=$2, updated_at=now()
				WHERE worker_id=$1 AND preview_revision=$3`, id, svc.PreviewRevision, old.PreviewRevision)
			if err != nil {
				return err
			}
			if tag.RowsAffected() != 1 {
				return domain.Conflict("REVISION_CONFLICT", "Preview environments changed")
			}
		}
		for name, env := range domain.StorageWorkerEnvironments(svc) {
			oldEnv, ok := domain.StorageWorkerEnvironments(old)[name]
			if ok && sameEnvironment(oldEnv, env) {
				continue
			}
			variables, err := json.Marshal(env.Variables)
			if err != nil {
				return err
			}
			secretBindings, err := validateAndMarshalSecretBindings(ctx, tx, id, name, env.SecretVersions, "Worker environment secret version is unavailable")
			if err != nil {
				return err
			}
			r2Bindings, err := validateAndMarshalR2Bindings(ctx, tx, svc.Organization, env.R2Bindings)
			if err != nil {
				return err
			}
			instanceID := env.InstanceID
			if instanceID == "" && name != domain.PreviewBaseName {
				instanceID = securetoken.NewEnvInstanceID()
			}
			if !ok {
				if name != "production" && name != domain.PreviewBaseName {
					var locator string
					if err := tx.QueryRow(ctx, `SELECT locator FROM krun_resources WHERE resource_id=$1 AND kind='worker'`, id).Scan(&locator); err != nil {
						return err
					}
					if err := claimWorkerAddress(ctx, tx, name+"-"+locator, "preview", id+"/"+name); err != nil {
						return err
					}
				}
				tag, err := tx.Exec(ctx, `INSERT INTO krun_worker_environments
					(worker_id, env_name, instance_id, enabled, config_revision, variables, deployment_revision, min_history_revision, version_id, confirmed_version_id, version_metadata, assets_binding, hyperdrive_bindings, secret_bindings, r2_bindings, service_bindings, gradual_asset_retention_seconds)
					VALUES ($1,$2,$17,$3,$4,$5,
						GREATEST($6::integer, COALESCE((SELECT max(revision) FROM krun_worker_history WHERE worker_id=$1 AND env_name=$2), 0)),
						GREATEST($16::integer, COALESCE((SELECT max(revision) FROM krun_worker_history WHERE worker_id=$1 AND env_name=$2), 0)),
						$7,$8,$9,$10,COALESCE($11::jsonb,'{}'::jsonb),$12,$13,COALESCE(NULLIF($14::jsonb,'null'::jsonb),'{}'::jsonb),$15) ON CONFLICT (worker_id, env_name) DO NOTHING`,
					id, name, env.Enabled, env.ConfigRevision, variables, env.Revision, env.Version, env.Confirmed, env.VersionMetadata, env.AssetsBinding, env.HyperdriveBindings, secretBindings, r2Bindings, env.ServiceBindings, env.AssetRetentionSeconds, env.MinHistoryRevision, instanceID)
				if err != nil {
					return err
				}
				if tag.RowsAffected() == 0 && !defaultWorkerBaseline(name, env) {
					return domain.Conflict("REVISION_CONFLICT", "Environment configuration changed")
				}
				if writtenInstances != nil {
					if tag.RowsAffected() == 1 {
						if instanceID != "" {
							writtenInstances[envInstanceKey{worker: id, env: name}] = instanceID
						}
					} else if name != domain.PreviewBaseName {
						var existingID string
						if err := tx.QueryRow(ctx, `SELECT instance_id FROM krun_worker_environments WHERE worker_id=$1 AND env_name=$2`, id, name).Scan(&existingID); err != nil {
							return err
						}
						if existingID != "" {
							writtenInstances[envInstanceKey{worker: id, env: name}] = existingID
						}
					}
				}
			} else {
				tag, err := tx.Exec(ctx, `UPDATE krun_worker_environments
					SET instance_id=CASE WHEN instance_id='' AND env_name<>'@previews-base' THEN $20 ELSE instance_id END,
					    enabled=$3, config_revision=$4, variables=$5, deployment_revision=$6,
					    version_id=$7, confirmed_version_id=$8, version_metadata=$13, assets_binding=$14, hyperdrive_bindings=COALESCE($15::jsonb,'{}'::jsonb), secret_bindings=$16, r2_bindings=$17, service_bindings=COALESCE(NULLIF($18::jsonb,'null'::jsonb),'{}'::jsonb), gradual_asset_retention_seconds=$19, updated_at=now()
					WHERE worker_id=$1 AND env_name=$2 AND instance_id=$21 AND config_revision=$9
					  AND deployment_revision=$10 AND version_id=$11 AND confirmed_version_id=$12`,
					id, name, env.Enabled, env.ConfigRevision, variables, env.Revision, env.Version, env.Confirmed,
					oldEnv.ConfigRevision, oldEnv.Revision, oldEnv.Version, oldEnv.Confirmed, env.VersionMetadata, env.AssetsBinding, env.HyperdriveBindings, secretBindings, r2Bindings, env.ServiceBindings, env.AssetRetentionSeconds, instanceID, oldEnv.InstanceID)
				if err != nil {
					return err
				}
				if tag.RowsAffected() != 1 {
					return domain.Conflict("REVISION_CONFLICT", "Environment configuration changed")
				}
				if writtenInstances != nil {
					effectiveID := oldEnv.InstanceID
					if effectiveID == "" && name != domain.PreviewBaseName {
						effectiveID = instanceID
					}
					if effectiveID != "" {
						writtenInstances[envInstanceKey{worker: id, env: name}] = effectiveID
					}
				}
				if oldEnv.Enabled && !env.Enabled {
					if err := supersedeEnvironmentOperations(ctx, tx, id, name, "Environment disabled"); err != nil {
						return err
					}
				}
			}
		}
		for name, oldEnv := range domain.StorageWorkerEnvironments(old) {
			if _, ok := domain.StorageWorkerEnvironments(svc)[name]; !ok {
				if err := releaseWorkerAddress(ctx, tx, "preview", id+"/"+name); err != nil {
					return err
				}
				tag, err := tx.Exec(ctx, `DELETE FROM krun_worker_environments
					WHERE worker_id=$1 AND env_name=$2 AND instance_id=$7 AND config_revision=$3
					  AND deployment_revision=$4 AND version_id=$5 AND confirmed_version_id=$6`,
					id, name, oldEnv.ConfigRevision, oldEnv.Revision, oldEnv.Version, oldEnv.Confirmed, oldEnv.InstanceID)
				if err != nil {
					return err
				}
				if tag.RowsAffected() != 1 {
					return domain.Conflict("REVISION_CONFLICT", "Environment configuration changed")
				}
				if err := supersedeEnvironmentOperations(ctx, tx, id, name, "Environment deleted"); err != nil {
					return err
				}
				if _, err := tx.Exec(ctx, `DELETE FROM krun_worker_deployments WHERE worker_id=$1 AND env_name=$2`, id, name); err != nil {
					return err
				}
				if err := deleteWorkerAccess(ctx, tx, id, name); err != nil {
					return err
				}
				if err := deleteEnvironmentConfigurations(ctx, tx, id, name); err != nil {
					return err
				}
				if name != "production" && name != domain.PreviewBaseName {
					if _, err := tx.Exec(ctx, `DELETE FROM krun_worker_versions WHERE worker_id=$1 AND env_name=$2`, id, name); err != nil {
						return err
					}
				}
			}
		}
	}
	for id := range bw.Workers {
		if _, ok := aw.Workers[id]; ok {
			continue
		}
		if _, err := tx.Exec(ctx, `UPDATE krun_worker_address_claims SET expires_at=now()+interval '31 days'
			WHERE owner_kind='preview' AND left(owner_id,length($1)+1)=$1||'/' AND expires_at IS NULL`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM krun_worker_environments WHERE worker_id=$1`, id); err != nil {
			return err
		}
		if err := deleteWorkerAccess(ctx, tx, id, ""); err != nil {
			return err
		}
		if err := supersedeEnvironmentOperations(ctx, tx, id, "", "Worker deleted"); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM krun_workers WHERE worker_id=$1`, id); err != nil {
			return err
		}
	}
	return nil
}

func writePlacements(ctx context.Context, tx pgx.Tx, bw, aw *domain.WorkerState) error {
	// Remove superseded primaries before inserting their replacements so the
	// partial unique index remains the arbiter for one live primary.
	for key, placement := range bw.Placements {
		if _, ok := aw.Placements[key]; ok {
			continue
		}
		tag, err := tx.Exec(ctx, `DELETE FROM krun_worker_placements
			WHERE worker_id=$1 AND pool_id=$2 AND revision=$3`, placement.Worker, placement.Pool, placement.Revision)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return domain.Conflict("REVISION_CONFLICT", "Runtime placement changed")
		}
	}
	for key, placement := range aw.Placements {
		old, existed := bw.Placements[key]
		if existed && sameWorkerPlacement(old, placement) {
			continue
		}
		if !existed {
			_, err := tx.Exec(ctx, `INSERT INTO krun_worker_placements
				(worker_id, pool_id, org_id, network_profile, role, state, revision, created_at, updated_at)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`, placement.Worker, placement.Pool,
				placement.Organization, placement.NetworkProfile, placement.Role, placement.State,
				placement.Revision, placement.Created, placement.Updated)
			if err != nil {
				return err
			}
			continue
		}
		tag, err := tx.Exec(ctx, `UPDATE krun_worker_placements
			SET org_id=$3, network_profile=$4, role=$5, state=$6, revision=$7, updated_at=$8
			WHERE worker_id=$1 AND pool_id=$2 AND revision=$9`, placement.Worker, placement.Pool,
			placement.Organization, placement.NetworkProfile, placement.Role, placement.State,
			placement.Revision, placement.Updated, old.Revision)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return domain.Conflict("REVISION_CONFLICT", "Runtime placement changed")
		}
	}
	return nil
}

func sameWorkerPlacement(a, b domain.WorkerPlacement) bool {
	return a.Worker == b.Worker && a.Organization == b.Organization &&
		a.NetworkProfile == b.NetworkProfile && a.Pool == b.Pool && a.Role == b.Role &&
		a.State == b.State && a.Revision == b.Revision && a.Created.Equal(b.Created) && a.Updated.Equal(b.Updated)
}

// The baseline row is lazily materialised. Two independent first requests may
// race to insert this exact value; the loser can safely continue because it did
// not intend to change environment configuration.
func defaultWorkerBaseline(name string, env domain.WorkerEnvironment) bool {
	return name == workerBaseline && env.Name == workerBaseline && env.Enabled &&
		env.ConfigRevision == 1 && env.Revision == 0 && env.Version == "" && env.Confirmed == "" &&
		len(env.Variables) == 0 && len(env.SecretVersions) == 0 && len(env.R2Bindings) == 0 && len(env.HyperdriveBindings) == 0 && len(env.ServiceBindings) == 0 && env.VersionMetadata == "" && env.AssetsBinding == ""
}

func PreviewCount(environments map[string]domain.WorkerEnvironment) int {
	count := 0
	for name := range environments {
		if name != workerBaseline {
			count++
		}
	}
	return count
}

func samePreviewSet(a, b map[string]domain.WorkerEnvironment) bool {
	if PreviewCount(a) != PreviewCount(b) {
		return false
	}
	for name := range a {
		if name == workerBaseline {
			continue
		}
		if _, ok := b[name]; !ok {
			return false
		}
	}
	return true
}

func sameEnvironment(a, b domain.WorkerEnvironment) bool {
	if !reflect.DeepEqual(a.AssetRetentionSeconds, b.AssetRetentionSeconds) {
		return false
	}
	if !reflect.DeepEqual(a.R2Bindings, b.R2Bindings) || !maps.Equal(a.HyperdriveBindings, b.HyperdriveBindings) || !sameServiceBindings(a.ServiceBindings, b.ServiceBindings) {
		return false
	}
	return a.VersionMetadata == b.VersionMetadata && a.AssetsBinding == b.AssetsBinding && a.Name == b.Name && a.InstanceID == b.InstanceID && a.Enabled == b.Enabled && a.ConfigRevision == b.ConfigRevision &&
		a.Revision == b.Revision && a.Version == b.Version && a.Confirmed == b.Confirmed &&
		reflect.DeepEqual(a.Variables, b.Variables) && reflect.DeepEqual(a.SecretVersions, b.SecretVersions)
}

// WorkerEnvironmentName resolves a Preview identifier (either its non-reusable
// prv_-prefixed instance_id or its legacy environment name) to the canonical
// env_name. Because valid Preview names forbid underscores, the two namespaces
// are strictly disjoint and a deleted instance_id can never be revived by
// creating a Preview with the same name.
func (s *Store) WorkerEnvironmentName(ctx context.Context, workerID, ref string) (string, bool, error) {
	if workerID == "" || ref == "" {
		return "", false, nil
	}
	query := `SELECT env_name FROM krun_worker_environments
		WHERE worker_id=$1 AND env_name NOT IN ('production', '@previews-base')
		  AND env_name=$2`
	if securetoken.IsEnvInstanceID(ref) {
		query = `SELECT env_name FROM krun_worker_environments
			WHERE worker_id=$1 AND env_name NOT IN ('production', '@previews-base')
			  AND instance_id=$2`
	}
	var envName string
	err := s.pool.QueryRow(ctx, query, workerID, ref).Scan(&envName)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return envName, true, nil
}

func writeBuilds(ctx context.Context, tx pgx.Tx, bw, aw *domain.WorkerState) error {
	for id, b := range aw.Builds {
		old, existed := bw.Builds[id]
		if existed && sameBuild(old, b) {
			continue
		}
		var repository, assets []byte
		flags, err := json.Marshal(b.CompatibilityFlags)
		if err != nil {
			return err
		}
		if b.Repository != nil {
			raw, err := json.Marshal(b.Repository)
			if err != nil {
				return err
			}
			repository = raw
		}
		if b.Assets != nil {
			raw, err := json.Marshal(b.Assets)
			if err != nil {
				return err
			}
			assets = raw
		}
		if !existed {
			if !workerBuildTerminal(b.State) {
				if err := checkCapacity(ctx, tx, b.Organization, "active_builds", 1); err != nil {
					return err
				}
				tag, err := tx.Exec(ctx, `UPDATE krun_workers
					SET active_build_count=active_build_count+1, updated_at=now()
					WHERE worker_id=$1 AND active_build_count < $2`, b.Worker, WorkerActiveBuildLimit)
				if err != nil {
					return err
				}
				if tag.RowsAffected() != 1 {
					return domain.Conflict("BUILD_LIMIT", "At most 100 builds may be active per worker")
				}
			}
			if private, ok := aw.BuildPrivate[id]; ok && private.SourceKey != "" {
				if err := reserveWorkerSourceUpload(ctx, tx, private.SourceKey, b.Organization, id); err != nil {
					return err
				}
			}
			if _, err := tx.Exec(ctx, `INSERT INTO krun_worker_builds (build_id, org_id, worker_id, env_name, state, entrypoint, source_digest, profile, compatibility_date, compatibility_flags, job, artifact_id, error, repository, assets, created_at, finished_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17)`, id, b.Organization, b.Worker, b.Environment, b.State, b.Entrypoint, b.SourceDigest, b.Profile, b.CompatibilityDate, flags, b.Job, b.Artifact, b.Error, repository, assets, b.Created, b.Finished); err != nil {
				return err
			}
		} else {
			tag, err := tx.Exec(ctx, `UPDATE krun_worker_builds
				SET org_id=$2, worker_id=$3, env_name=$4, state=$5, entrypoint=$6,
				    source_digest=$7, profile=$8, compatibility_date=$9, compatibility_flags=$10,
				    job=$11, artifact_id=$12, error=$13, repository=$14, assets=$15,
				    created_at=$16, finished_at=$17
				WHERE build_id=$1 AND state=$18 AND claimed_by=$19
				  AND claimed_at IS NOT DISTINCT FROM $20`, id, b.Organization, b.Worker,
				b.Environment, b.State, b.Entrypoint, b.SourceDigest, b.Profile,
				b.CompatibilityDate, flags, b.Job, b.Artifact, b.Error, repository, assets, b.Created, b.Finished,
				old.State, old.ClaimedBy, old.ClaimedAt)
			if err != nil {
				return err
			}
			if tag.RowsAffected() != 1 {
				return errors.New("build changed while persisting snapshot")
			}
		}
	}
	for id := range bw.Builds {
		if _, ok := aw.Builds[id]; ok {
			continue
		}
		var deletedState, deletedWorker string
		old := bw.Builds[id]
		err := tx.QueryRow(ctx, `DELETE FROM krun_worker_builds
			WHERE build_id=$1 AND state=$2 AND claimed_by=$3
			  AND claimed_at IS NOT DISTINCT FROM $4
			RETURNING state, worker_id`, id, old.State, old.ClaimedBy, old.ClaimedAt).Scan(&deletedState, &deletedWorker)
		if errors.Is(err, pgx.ErrNoRows) {
			return errors.New("build changed while deleting snapshot")
		}
		if err != nil {
			return err
		}
		if !workerBuildTerminal(deletedState) {
			if _, err := tx.Exec(ctx, `UPDATE krun_workers
				SET active_build_count=GREATEST(active_build_count-1,0), updated_at=now()
				WHERE worker_id=$1`, deletedWorker); err != nil {
				return err
			}
		}
	}
	for id, p := range aw.BuildPrivate {
		old, existed := bw.BuildPrivate[id]
		if existed && sameBuildPrivate(old, p) {
			continue
		}
		var files []byte
		if p.Files != nil {
			raw, err := json.Marshal(p.Files)
			if err != nil {
				return err
			}
			files = raw
		}
		_, buildExisted := bw.Builds[id]
		if buildExisted && (!existed || old.SourceKey == "") && p.SourceKey != "" {
			build, ok := aw.Builds[id]
			if !ok {
				return errors.New("build source has no build metadata")
			}
			if err := registerGeneratedBuildSourceTx(ctx, tx, id, build.Organization, p.SourceKey); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `INSERT INTO krun_worker_build_private (build_id, actor_user_id, actor_key_id, actor_auth_version, source_key, config_path, files, log_key)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8)
			ON CONFLICT (build_id) DO UPDATE SET actor_user_id=excluded.actor_user_id,
			actor_key_id=excluded.actor_key_id, actor_auth_version=excluded.actor_auth_version,
			source_key=excluded.source_key, config_path=excluded.config_path,
			files=excluded.files, log_key=excluded.log_key`, id, p.Actor.User, p.Actor.Key, p.Actor.AuthVersion, p.SourceKey, p.ConfigPath, files, p.LogKey); err != nil {
			return err
		}
	}
	for id := range bw.BuildPrivate {
		if _, ok := aw.BuildPrivate[id]; !ok {
			if _, err := tx.Exec(ctx, `DELETE FROM krun_worker_build_private WHERE build_id=$1`, id); err != nil {
				return err
			}
		}
	}
	return nil
}

const WorkerActiveBuildLimit = 100

func workerBuildTerminal(state string) bool {
	return state == "succeeded" || state == "failed"
}

func sameBuild(a, b domain.WorkerBuild) bool {
	if !reflect.DeepEqual(a.Repository, b.Repository) || !reflect.DeepEqual(a.Assets, b.Assets) {
		return false
	}
	if a.Finished == nil || b.Finished == nil {
		if (a.Finished == nil) != (b.Finished == nil) {
			return false
		}
	} else if !a.Finished.Equal(*b.Finished) {
		return false
	}
	return a.ID == b.ID && a.Organization == b.Organization && a.Worker == b.Worker &&
		a.Environment == b.Environment && a.State == b.State && a.Entrypoint == b.Entrypoint &&
		a.SourceDigest == b.SourceDigest && a.Profile == b.Profile &&
		a.CompatibilityDate == b.CompatibilityDate && sameStrings(a.CompatibilityFlags, b.CompatibilityFlags) && a.Job == b.Job &&
		a.Artifact == b.Artifact && a.Error == b.Error && a.Created.Equal(b.Created)
}

func sameBuildPrivate(a, b domain.WorkerBuildPrivate) bool {
	return a.Actor == b.Actor && a.SourceKey == b.SourceKey && a.ConfigPath == b.ConfigPath && reflect.DeepEqual(a.Files, b.Files) && a.LogKey == b.LogKey
}

// WorkerBuildOwner resolves a build to its Worker within the requested account.
func (s *Store) WorkerBuildOwner(ctx context.Context, org, build string) (string, error) {
	var worker string
	err := s.pool.QueryRow(ctx, `SELECT worker_id FROM krun_worker_builds WHERE build_id=$1 AND org_id=$2`, build, org).Scan(&worker)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", domain.NotFound()
	}
	return worker, err
}

func (s *Store) WorkerBuildLogKey(ctx context.Context, build string) (string, error) {
	var key string
	err := s.pool.QueryRow(ctx, `SELECT log_key FROM krun_worker_build_private WHERE build_id=$1`, build).Scan(&key)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return key, err
}

// workerBuildPrivate fetches one potentially large source row and its log object key. List and
// metadata endpoints deliberately never materialize this table.
func (s *Store) WorkerBuildPrivate(ctx context.Context, id string) (domain.WorkerBuildPrivate, bool, error) {
	var row models.BuildPrivate
	err := s.orm.NewSelect().Model(&row).Where("build_id = ?", id).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.WorkerBuildPrivate{}, false, nil
	}
	if err != nil {
		return domain.WorkerBuildPrivate{}, false, err
	}

	private := domain.WorkerBuildPrivate{
		Actor: domain.WorkerActor{
			User:        row.ActorUserID,
			Key:         row.ActorKeyID,
			AuthVersion: row.ActorAuthVersion,
		},
		SourceKey:  row.SourceKey,
		ConfigPath: row.ConfigPath,
		LogKey:     row.LogKey,
	}
	if len(row.Files) > 0 {
		if err = json.Unmarshal(row.Files, &private.Files); err != nil {
			return domain.WorkerBuildPrivate{}, false, err
		}
	}
	return private, true, nil
}

func writeArtifacts(ctx context.Context, tx pgx.Tx, bw, aw *domain.WorkerState) error {
	for id, a := range aw.Artifacts {
		if a.Size > bw.Artifacts[id].Size {
			if err := checkCapacity(ctx, tx, a.Organization, "artifact_bytes", int64(a.Size-bw.Artifacts[id].Size)); err != nil {
				return err
			}
		}
		if old, ok := bw.Artifacts[id]; ok && sameArtifact(old, a) {
			continue
		}
		flags, err := json.Marshal(a.CompatibilityFlags)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO krun_worker_artifacts (artifact_id, org_id, state, profile, archive_digest, manifest_digest, module_digest, compatibility_date, compatibility_flags, size_bytes, object_key, storage_location, bucket, created_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14) ON CONFLICT (artifact_id) DO UPDATE SET state=excluded.state, profile=excluded.profile, archive_digest=excluded.archive_digest, manifest_digest=excluded.manifest_digest, module_digest=excluded.module_digest, compatibility_date=excluded.compatibility_date, compatibility_flags=excluded.compatibility_flags, size_bytes=excluded.size_bytes, object_key=excluded.object_key, storage_location=excluded.storage_location, bucket=excluded.bucket`, id, a.Organization, a.State, a.Profile, a.ArchiveDigest, a.ManifestDigest, a.ModuleDigest, a.CompatibilityDate, flags, a.Size, a.ObjectKey, a.StorageLocation, a.Bucket, a.Created); err != nil {
			return err
		}
	}
	for id := range bw.Artifacts {
		if _, ok := aw.Artifacts[id]; !ok {
			if _, err := tx.Exec(ctx, `DELETE FROM krun_worker_artifacts WHERE artifact_id=$1`, id); err != nil {
				return err
			}
		}
	}
	return nil
}

func sameArtifact(a, b domain.WorkerArtifact) bool {
	return a.ID == b.ID && a.Organization == b.Organization && a.State == b.State &&
		a.Profile == b.Profile && a.ArchiveDigest == b.ArchiveDigest &&
		a.ManifestDigest == b.ManifestDigest && a.ModuleDigest == b.ModuleDigest &&
		a.CompatibilityDate == b.CompatibilityDate && sameStrings(a.CompatibilityFlags, b.CompatibilityFlags) &&
		a.Size == b.Size && a.ObjectKey == b.ObjectKey && a.StorageLocation == b.StorageLocation &&
		a.Bucket == b.Bucket && a.Created.Equal(b.Created) && a.UseRevision == b.UseRevision
}

func sameVersion(a, b domain.WorkerVersion) bool {
	if !reflect.DeepEqual(a.R2Bindings, b.R2Bindings) || !maps.Equal(a.HyperdriveBindings, b.HyperdriveBindings) || !sameServiceBindings(a.ServiceBindings, b.ServiceBindings) {
		return false
	}
	return a.Configuration == b.Configuration && a.CreatedBy == b.CreatedBy && a.CreatedByName == b.CreatedByName && a.VersionMetadata == b.VersionMetadata && a.AssetsBinding == b.AssetsBinding && a.Tag == b.Tag && a.Message == b.Message && a.ID == b.ID && a.Worker == b.Worker && a.Organization == b.Organization &&
		a.Environment == b.Environment && a.Artifact == b.Artifact && a.Profile == b.Profile && a.ArchiveDigest == b.ArchiveDigest &&
		a.ModuleDigest == b.ModuleDigest && a.CompatibilityDate == b.CompatibilityDate &&
		sameStrings(a.CompatibilityFlags, b.CompatibilityFlags) && a.ConfigRevision == b.ConfigRevision &&
		reflect.DeepEqual(a.Variables, b.Variables) && a.SecretDigest == b.SecretDigest &&
		reflect.DeepEqual(a.SecretVersions, b.SecretVersions) && a.Created.Equal(b.Created)
}

func pinVersionArtifacts(ctx context.Context, tx pgx.Tx, bw, aw *domain.WorkerState) error {
	type versionPin struct {
		id      string
		version domain.WorkerVersion
	}
	pins := make([]versionPin, 0)
	for id, r := range aw.Versions {
		old, existed := bw.Versions[id]
		if existed {
			if sameVersion(old, r) {
				continue
			}
			return errors.New("worker version descriptors are immutable")
		}
		pins = append(pins, versionPin{id: id, version: r})
	}
	if len(pins) == 0 {
		return nil
	}
	// Sort by artifact_id (then version_id) so multi-version writes acquire
	// artifact row locks in a deterministic order.
	sort.Slice(pins, func(i, j int) bool {
		if pins[i].version.Artifact != pins[j].version.Artifact {
			return pins[i].version.Artifact < pins[j].version.Artifact
		}
		return pins[i].id < pins[j].id
	})
	for _, p := range pins {
		r := p.version
		flags, err := json.Marshal(r.CompatibilityFlags)
		if err != nil {
			return err
		}
		// Increment use_revision on the artifact row inside this transaction so
		// ClaimGarbageArtifact's CAS races directly with version creation under
		// Read Committed MVCC.
		tag, err := tx.Exec(ctx, `UPDATE krun_worker_artifacts
			SET use_revision = use_revision + 1
			WHERE artifact_id=$1 AND state='finalized' AND org_id=$2
			  AND profile=$3 AND archive_digest=$4 AND module_digest=$5
			  AND compatibility_date=$6 AND compatibility_flags=$7`,
			r.Artifact, r.Organization, r.Profile, r.ArchiveDigest, r.ModuleDigest, r.CompatibilityDate, flags)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return domain.Conflict("ARTIFACT_UNAVAILABLE", "Artifact is no longer available")
		}
	}
	return nil
}

func writeVersions(ctx context.Context, tx pgx.Tx, bw, aw *domain.WorkerState) error {
	return writeVersionsWithPin(ctx, tx, bw, aw, true)
}

// pinReferencedVersions increments use_revision on every existing version row
// newly referenced by deployments, operations, or service bindings in this
// transaction. Acquiring row locks in deterministic version_id order forces
// RetainExpired's version GC to serialize against new references under Read
// Committed MVCC so neither side can leave a dangling reference.
func pinReferencedVersions(ctx context.Context, tx pgx.Tx, bw, aw *domain.WorkerState) error {
	type versionPinKey struct {
		versionID string
		scoped    bool
		orgID     string
		workerID  string
		envName   string
	}
	byKey := map[versionPinKey]bool{}
	addScoped := func(versionID, orgID, workerID, envName string, required bool) {
		if versionID == "" {
			return
		}
		k := versionPinKey{versionID: versionID, scoped: true, orgID: orgID, workerID: workerID, envName: envName}
		byKey[k] = byKey[k] || required
	}
	addBinding := func(versionID string) {
		if versionID == "" {
			return
		}
		byKey[versionPinKey{versionID: versionID}] = true
	}

	for id, d := range aw.Deployments {
		if _, existed := bw.Deployments[id]; existed {
			continue
		}
		addScoped(d.Version, d.Organization, d.Worker, d.Environment, true)
		addScoped(d.Candidate, d.Organization, d.Worker, d.Environment, true)
	}
	for id, op := range aw.Operations {
		if _, existed := bw.Operations[id]; existed {
			continue
		}
		// Operations accompanying a deployment already require the version via
		// the deployment pin above; standalone operations still bump
		// use_revision when the version row exists so GC cannot race them.
		addScoped(op.Version, op.Organization, op.Worker, op.Environment, false)
		addScoped(op.Candidate, op.Organization, op.Worker, op.Environment, false)
	}
	for id, svc := range aw.Workers {
		oldSvc := bw.Workers[id]
		oldEnvs := domain.StorageWorkerEnvironments(oldSvc)
		for name, env := range domain.StorageWorkerEnvironments(svc) {
			oldEnv, existed := oldEnvs[name]
			for bName, b := range env.ServiceBindings {
				if b.Version == "" {
					continue
				}
				if existed && oldEnv.ServiceBindings[bName] == b {
					continue
				}
				addBinding(b.Version)
			}
		}
	}
	for id, v := range aw.Versions {
		if _, existed := bw.Versions[id]; existed {
			continue
		}
		for _, b := range v.ServiceBindings {
			addBinding(b.Version)
		}
	}
	if len(byKey) == 0 {
		return nil
	}
	pins := make([]versionPinKey, 0, len(byKey))
	for p := range byKey {
		pins = append(pins, p)
	}
	sort.Slice(pins, func(i, j int) bool {
		if pins[i].versionID != pins[j].versionID {
			return pins[i].versionID < pins[j].versionID
		}
		if pins[i].scoped != pins[j].scoped {
			return pins[i].scoped
		}
		if pins[i].orgID != pins[j].orgID {
			return pins[i].orgID < pins[j].orgID
		}
		if pins[i].workerID != pins[j].workerID {
			return pins[i].workerID < pins[j].workerID
		}
		return pins[i].envName < pins[j].envName
	})
	for _, p := range pins {
		var (
			tag interface{ RowsAffected() int64 }
			err error
		)
		if p.scoped {
			tag, err = tx.Exec(ctx, `UPDATE krun_worker_versions
				SET use_revision = use_revision + 1
				WHERE version_id=$1 AND org_id=$2 AND worker_id=$3 AND env_name=$4`,
				p.versionID, p.orgID, p.workerID, p.envName)
		} else {
			tag, err = tx.Exec(ctx, `UPDATE krun_worker_versions
				SET use_revision = use_revision + 1
				WHERE version_id=$1`, p.versionID)
		}
		if err != nil {
			return err
		}
		if byKey[p] && tag.RowsAffected() != 1 {
			return domain.Conflict("VERSION_UNAVAILABLE", "Version is no longer available")
		}
	}
	return nil
}

func writeVersionsWithPin(ctx context.Context, tx pgx.Tx, bw, aw *domain.WorkerState, pinArtifacts bool) error {
	if pinArtifacts {
		if err := pinVersionArtifacts(ctx, tx, bw, aw); err != nil {
			return err
		}
	}
	for id, r := range aw.Versions {
		old, existed := bw.Versions[id]
		if existed {
			if sameVersion(old, r) {
				continue
			}
			return errors.New("worker version descriptors are immutable")
		}

		if r.Configuration != "" {
			tag, err := tx.Exec(ctx, `UPDATE krun_worker_configurations SET name=name WHERE configuration_id=$1 AND org_id=$2 AND worker_id=$3 AND env_name=$4`, r.Configuration, r.Organization, r.Worker, r.Environment)
			if err != nil {
				return err
			}
			if tag.RowsAffected() != 1 {
				return domain.Conflict("WORKER_CONFIGURATION_UNAVAILABLE", "Saved configuration is no longer available")
			}
		}
		variables, err := json.Marshal(r.Variables)
		if err != nil {
			return err
		}
		flags, err := json.Marshal(r.CompatibilityFlags)
		if err != nil {
			return err
		}
		secretBindings, err := validateAndMarshalSecretBindings(ctx, tx, r.Worker, r.Environment, r.SecretVersions, "Worker version secret version is unavailable")
		if err != nil {
			return err
		}
		r2Bindings, err := validateAndMarshalR2Bindings(ctx, tx, r.Organization, r.R2Bindings)
		if err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `INSERT INTO krun_worker_versions (version_id, org_id, worker_id, env_name, env_instance_id, artifact_id, profile, archive_digest, module_digest, compatibility_date, compatibility_flags, config_revision, variables, secret_digest, created_at, version_metadata, assets_binding, tag, message, created_by, created_by_name, configuration_id, hyperdrive_bindings, service_bindings, secret_bindings, r2_bindings, preview_alias, deployed_from)
				SELECT $1,$2,$3,$4,$28,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,COALESCE($22::jsonb,'{}'::jsonb),COALESCE(NULLIF($23::jsonb,'null'::jsonb),'{}'::jsonb),$24,$25,$26,$27
				WHERE EXISTS (SELECT 1 FROM krun_worker_artifacts
					WHERE artifact_id=$5 AND state='finalized' AND org_id=$2
					  AND profile=$6 AND archive_digest=$7 AND module_digest=$8
					  AND compatibility_date=$9 AND compatibility_flags=$10)
				ON CONFLICT (version_id) DO UPDATE SET version_id=excluded.version_id`, id, r.Organization, r.Worker, r.Environment, r.Artifact, r.Profile, r.ArchiveDigest, r.ModuleDigest, r.CompatibilityDate, flags, r.ConfigRevision, variables, r.SecretDigest, r.Created, r.VersionMetadata, r.AssetsBinding, r.Tag, r.Message, r.CreatedBy, r.CreatedByName, r.Configuration, r.HyperdriveBindings, r.ServiceBindings, secretBindings, r2Bindings, r.PreviewAlias, r.DeployedFrom, r.EnvInstanceID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return domain.Conflict("ARTIFACT_UNAVAILABLE", "Artifact is no longer available")
		}
	}
	for id := range bw.Versions {
		if _, ok := aw.Versions[id]; !ok {
			if _, err := tx.Exec(ctx, `DELETE FROM krun_worker_versions WHERE version_id=$1`, id); err != nil {
				return err
			}
		}
	}
	return nil
}

func sameOperation(a, b domain.WorkerOperation) bool {
	if (a.Finished == nil) != (b.Finished == nil) {
		return false
	}
	if a.Finished != nil && !a.Finished.Equal(*b.Finished) {
		return false
	}
	return a.ID == b.ID && a.Kind == b.Kind && a.Worker == b.Worker && a.Organization == b.Organization &&
		a.Environment == b.Environment && a.State == b.State && a.Build == b.Build &&
		a.Version == b.Version && a.ExpectedRevision == b.ExpectedRevision &&
		a.ConfigRevision == b.ConfigRevision &&
		a.DeploymentRevision == b.DeploymentRevision && a.Error == b.Error &&
		reflect.DeepEqual(a.Steps, b.Steps) && a.Created.Equal(b.Created)
}

func writeOperations(ctx context.Context, tx pgx.Tx, bw, aw *domain.WorkerState) error {
	for id, op := range aw.Operations {
		old, existed := bw.Operations[id]
		if existed && sameOperation(old, op) {
			continue
		}
		steps, err := json.Marshal(op.Steps)
		if err != nil {
			return err
		}
		actor := aw.OperationPrivate[id].Actor
		if !existed {
			if _, err := tx.Exec(ctx, `INSERT INTO krun_worker_operations (operation_id, kind, org_id, worker_id, env_name, state, build_id, version_id, expected_revision, config_revision, deployment_revision, error, steps, actor_user_id, actor_key_id, actor_auth_version, created_at, finished_at, candidate_version_id, candidate_weight) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20)`, id, op.Kind, op.Organization, op.Worker, op.Environment, op.State, op.Build, op.Version, op.ExpectedRevision, op.ConfigRevision, op.DeploymentRevision, op.Error, steps, actor.User, actor.Key, actor.AuthVersion, op.Created, op.Finished, op.Candidate, op.CandidateWeight); err != nil {
				return err
			}
			continue
		}
		// A state transition is a compare-and-set: if another replica already
		// moved this row, this writer drops its change instead of fighting.
		if old.State != op.State {
			if _, err := tx.Exec(ctx, `UPDATE krun_worker_operations SET state=$3, build_id=$4, version_id=$5, expected_revision=$6, config_revision=$7, deployment_revision=$8, error=$9, steps=$10, finished_at=$11 WHERE operation_id=$1 AND state=$2`, id, old.State, op.State, op.Build, op.Version, op.ExpectedRevision, op.ConfigRevision, op.DeploymentRevision, op.Error, steps, op.Finished); err != nil {
				return err
			}
			continue
		}
		if _, err := tx.Exec(ctx, `UPDATE krun_worker_operations SET build_id=$2, version_id=$3, expected_revision=$4, config_revision=$5, deployment_revision=$6, error=$7, steps=$8, finished_at=$9 WHERE operation_id=$1`, id, op.Build, op.Version, op.ExpectedRevision, op.ConfigRevision, op.DeploymentRevision, op.Error, steps, op.Finished); err != nil {
			return err
		}
	}
	for id := range bw.Operations {
		if _, ok := aw.Operations[id]; !ok {
			if _, err := tx.Exec(ctx, `DELETE FROM krun_worker_operations WHERE operation_id=$1`, id); err != nil {
				return err
			}
		}
	}
	return nil
}

func writeHistories(ctx context.Context, tx pgx.Tx, bw, aw *domain.WorkerState) error {
	for key, entries := range aw.Histories {
		worker, env := splitHistoryKey(key)
		for _, h := range entries {
			if _, err := tx.Exec(ctx, `INSERT INTO krun_worker_history (worker_id, env_name, revision, version_id, operation_id, kind, created_at) VALUES ($1,$2,$3,$4,$5,$6,$7) ON CONFLICT (worker_id, env_name, revision) DO NOTHING`, worker, env, h.Revision, h.Version, h.Operation, h.Kind, h.Time); err != nil {
				return err
			}
		}
	}
	return nil
}

// splitHistoryKey splits "worker/env", the key the in-memory map uses.
func splitHistoryKey(key string) (string, string) {
	for i := len(key) - 1; i >= 0; i-- {
		if key[i] == '/' {
			return key[:i], key[i+1:]
		}
	}
	return key, ""
}

func writeIdempotency(ctx context.Context, tx pgx.Tx, bw, aw *domain.WorkerState) error {
	for key, record := range aw.Idempotency {
		if old, ok := bw.Idempotency[key]; ok {
			if old != record {
				return domain.Conflict("IDEMPOTENCY_CONFLICT", "Idempotency key was already used for another request")
			}
			continue
		}
		tag, err := tx.Exec(ctx, `INSERT INTO krun_worker_idempotency (idem_key, digest, target_id)
			VALUES ($1,$2,$3) ON CONFLICT (idem_key) DO NOTHING`, key, record.Digest, record.ID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return domain.Conflict("IDEMPOTENCY_CONFLICT", "Idempotency key is being handled by another request; retry")
		}
	}
	for key := range bw.Idempotency {
		if _, ok := aw.Idempotency[key]; !ok {
			if _, err := tx.Exec(ctx, `DELETE FROM krun_worker_idempotency WHERE idem_key=$1`, key); err != nil {
				return err
			}
		}
	}
	return nil
}

func sameServiceBindings(a, b map[string]domain.WorkerServiceBinding) bool {
	return maps.EqualFunc(a, b, func(left, right domain.WorkerServiceBinding) bool {
		return reflect.DeepEqual(left, right)
	})
}
