package storage

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"

	"github.com/jackc/pgx/v5"
	"github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/storage/models"
)

func (s *Store) writeWorkerConfigurations(ctx context.Context, tx pgx.Tx, before, after *domain.State, writtenInstances map[envInstanceKey]string) error {
	for id, c := range after.Workers.Configurations {
		if old, exists := before.Workers.Configurations[id]; exists {
			sameTime := old.Created.Equal(c.Created)
			old.Created = c.Created
			if !sameTime || !reflect.DeepEqual(old, c) {
				return errors.New("Worker configurations are immutable")
			}
			continue
		}
		revision, guarded := after.PendingWorkerConfigurationGuards[id]
		if !guarded {
			return errors.New("Worker configuration revision guard is missing")
		}
		expectedInst := expectedEnvironmentInstance(before.Workers, after.Workers, writtenInstances, c.Worker, c.Environment)
		// Serialize just this environment against concurrent edits/deletion
		// with FOR SHARE (matching guardEnvironmentInstances to avoid
		// FOR SHARE -> UPDATE lock-upgrade deadlocks on concurrent snapshots).
		tag, err := tx.Exec(ctx, `SELECT 1 FROM krun_worker_environments WHERE worker_id=$1 AND env_name=$2 AND config_revision=$3 AND ($4='' OR instance_id=$4) FOR SHARE`, c.Worker, c.Environment, revision, expectedInst)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return domain.Conflict("REVISION_CONFLICT", "Environment configuration changed")
		}
		variables, err := json.Marshal(c.Variables)
		if err != nil {
			return err
		}
		bindings, err := json.Marshal(c.HyperdriveBindings)
		if err != nil {
			return err
		}
		secretBindings, err := validateAndMarshalSecretBindings(ctx, tx, c.Worker, c.Environment, c.SecretVersions, "Configuration secret is unavailable")
		if err != nil {
			return domain.Conflict("WORKER_SECRET_UNAVAILABLE", err.Error())
		}
		r2Bindings, err := validateAndMarshalR2Bindings(ctx, tx, c.Organization, c.R2Bindings)
		if err != nil {
			return err
		}
		row := models.Configuration{
			HyperdriveBindings: bindings,
			SecretBindings:     secretBindings,
			R2Bindings:         r2Bindings,
			ConfigurationID:    id,
			OrgID:              c.Organization,
			WorkerID:           c.Worker,
			EnvName:            c.Environment,
			Name:               c.Name,
			Message:            c.Message,
			Variables:          variables,
			VersionMetadata:    c.VersionMetadata,
			AssetsBinding:      c.AssetsBinding,
			CreatedAt:          c.Created,
		}
		if err := storageMutation(ctx, tx, s.orm.NewInsert().Model(&row).Returning("NULL"), true); err != nil {
			return err
		}
	}
	for id := range before.Workers.Configurations {
		if _, exists := after.Workers.Configurations[id]; !exists {
			if err := deleteWorkerConfiguration(ctx, tx, id); err != nil {
				return err
			}
		}
	}
	return nil
}

func deleteWorkerConfiguration(ctx context.Context, tx pgx.Tx, id string) error {
	_, err := tx.Exec(ctx, `DELETE FROM krun_worker_configurations WHERE configuration_id=$1`, id)
	return err
}

func readWorkerConfigurations(results pgx.BatchResults, st *domain.State) error {
	rows, err := results.Query()
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		c, err := scanWorkerConfiguration(rows, st.Workers.Buckets)
		if err != nil {
			return err
		}
		st.Workers.Configurations[c.ID] = c
	}
	return rows.Err()
}

const workerConfigurationColumns = "configuration_id,org_id,worker_id,env_name,name,message,variables,version_metadata,assets_binding,created_at,hyperdrive_bindings,secret_bindings,r2_bindings"

func scanWorkerConfiguration(row rowScanner, buckets map[string]domain.WorkerBucket) (domain.WorkerConfiguration, error) {
	var c domain.WorkerConfiguration
	var err error
	var variables, secretBindings, r2Bindings []byte
	if err := row.Scan(&c.ID, &c.Organization, &c.Worker, &c.Environment, &c.Name, &c.Message, &variables, &c.VersionMetadata, &c.AssetsBinding, &c.Created, &c.HyperdriveBindings, &secretBindings, &r2Bindings); err != nil {
		return c, err
	}
	if err := json.Unmarshal(variables, &c.Variables); err != nil {
		return c, err
	}
	c.SecretVersions, err = unmarshalSecretBindings(secretBindings)
	if err != nil {
		return c, err
	}
	c.SecretNames = domain.WorkerSecretNames(c.SecretVersions)
	c.R2Bindings, err = unmarshalR2Bindings(r2Bindings, buckets)
	if err != nil {
		return c, err
	}
	return c, nil
}

// Configuration history is retained for 30 days. Current/confirmed and pending
// deployments protect their configurations; deleting an environment removes
// its snapshots and bindings together. Each background pass removes <=1000.
func (s *Store) retainWorkerConfigurations(ctx context.Context) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM krun_worker_configurations WHERE configuration_id IN (
 SELECT c.configuration_id FROM krun_worker_configurations c
 WHERE c.created_at<=$1
 AND NOT EXISTS (
     SELECT 1 FROM krun_worker_versions v
     JOIN krun_worker_environments e ON v.version_id IN (e.version_id, e.candidate_version_id, e.confirmed_version_id)
     WHERE v.configuration_id=c.configuration_id
 )
 AND NOT EXISTS (
     SELECT 1 FROM krun_worker_versions v
     JOIN krun_worker_operations o ON v.version_id IN (o.version_id, o.candidate_version_id)
     WHERE v.configuration_id=c.configuration_id AND o.state NOT IN ('succeeded','failed','available','superseded')
 )
 ORDER BY c.created_at LIMIT 1000)`, now().Add(-WorkerConfigurationRetain))
	return err
}

// Delete after the environment CAS, so snapshots saved by a concurrent request
// before that CAS are removed as well, even if absent from our loaded preimage.
func deleteEnvironmentConfigurations(ctx context.Context, tx pgx.Tx, worker, environment string) error {
	_, err := tx.Exec(ctx, `DELETE FROM krun_worker_configurations WHERE worker_id=$1 AND env_name=$2`, worker, environment)
	return err
}
