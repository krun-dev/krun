package storage

import (
	"context"
	"strings"
)

// Simple age-indexed deletes are bounded even when a long outage left a large
// backlog. Progress commits every batch and is safe to resume next tick.
func boundedRetentionDelete(query string) string {
	if !strings.HasPrefix(query, "DELETE FROM ") {
		return query
	}
	parts := strings.SplitN(strings.TrimPrefix(query, "DELETE FROM "), " WHERE ", 2)
	if len(parts) != 2 || strings.Contains(parts[0], " ") {
		return query
	}
	return "DELETE FROM " + parts[0] + " WHERE ctid IN (SELECT ctid FROM " + parts[0] + " WHERE " + parts[1] + " LIMIT 1000) AND (" + parts[1] + ")"
}

func (s *Store) retainWorkerScopes(ctx context.Context) error {
	rows, err := s.pool.Query(ctx, `SELECT worker_id,generation FROM worker_retention_scopes ORDER BY generation LIMIT 256`)
	if err != nil {
		return err
	}
	type scope struct {
		id         string
		generation int64
	}
	scopes := []scope{}
	for rows.Next() {
		var v scope
		if err = rows.Scan(&v.id, &v.generation); err != nil {
			rows.Close()
			return err
		}
		scopes = append(scopes, v)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, v := range scopes {
		more := false
		// Each window is restricted to one dirty worker, using the existing
		// (worker,environment,created_at) and (worker,created_at) indexes.
		tag, e := s.pool.Exec(ctx, `DELETE FROM krun_worker_history WHERE (worker_id,env_name,revision) IN (
   SELECT worker_id,env_name,revision FROM (SELECT worker_id,env_name,revision,row_number() OVER(PARTITION BY env_name ORDER BY created_at DESC,revision DESC) n FROM krun_worker_history WHERE worker_id=$1) ranked WHERE n>$2 LIMIT 1000)`, v.id, WorkerHistoryRetainPerEnv)
		if e != nil {
			return e
		}
		more = more || tag.RowsAffected() == 1000
		tag, e = s.pool.Exec(ctx, `WITH victims AS MATERIALIZED(SELECT build_id FROM krun_worker_builds WHERE worker_id=$1 AND NOT EXISTS (SELECT 1 FROM krun_worker_cleanup c WHERE c.worker_id=$1) AND state IN('succeeded','failed') ORDER BY created_at DESC,build_id DESC OFFSET $2 LIMIT 1000), private AS(DELETE FROM krun_worker_build_private WHERE build_id IN(SELECT build_id FROM victims)) DELETE FROM krun_worker_builds WHERE build_id IN(SELECT build_id FROM victims)`, v.id, WorkerBuildRetainPerWorker)
		if e != nil {
			return e
		}
		more = more || tag.RowsAffected() == 1000
		// Deleted workers are known from the resource deletion event. No repeated
		// full-table anti-join over every surviving worker is necessary.
		var live bool
		if e = s.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM krun_resources WHERE resource_id=$1 AND kind='worker')`, v.id).Scan(&live); e != nil {
			return e
		}
		if !live {
			if _, e = s.pool.Exec(ctx, `UPDATE krun_worker_address_claims SET expires_at=now()+interval '31 days'
				WHERE owner_kind='preview' AND left(owner_id,length($1)+1)=$1||'/' AND expires_at IS NULL`, v.id); e != nil {
				return e
			}
			queries := []string{
				`DELETE FROM krun_worker_configurations WHERE ctid IN(SELECT ctid FROM krun_worker_configurations WHERE worker_id=$1 LIMIT 1000)`,
				`WITH victims AS MATERIALIZED(SELECT build_id FROM krun_worker_builds WHERE worker_id=$1 AND NOT EXISTS (SELECT 1 FROM krun_worker_cleanup c WHERE c.worker_id=$1) LIMIT 1000), private AS(DELETE FROM krun_worker_build_private WHERE build_id IN(SELECT build_id FROM victims)) DELETE FROM krun_worker_builds WHERE build_id IN(SELECT build_id FROM victims)`,
				`DELETE FROM krun_worker_versions WHERE ctid IN(SELECT ctid FROM krun_worker_versions WHERE worker_id=$1 LIMIT 1000)`,
				`WITH removed AS (DELETE FROM krun_access_policies WHERE ctid IN(SELECT ctid FROM krun_access_policies WHERE worker_id=$1 LIMIT 1000) RETURNING env_name) SELECT krun_runtime_touch('access_policy',$1||'/'||env_name,true) FROM removed`,
				`DELETE FROM krun_access_service_tokens WHERE ctid IN(SELECT ctid FROM krun_access_service_tokens WHERE worker_id=$1 LIMIT 1000)`,
			}
			for _, query := range queries {
				tag, e = s.pool.Exec(ctx, query, v.id)
				if e != nil {
					return e
				}
				more = more || tag.RowsAffected() == 1000
			}
			for _, table := range []string{"krun_worker_deployments", "krun_worker_history", "krun_worker_operations", "krun_worker_environments", "krun_worker_placements", "krun_workers"} {
				tag, e = s.pool.Exec(ctx, `DELETE FROM `+table+` WHERE ctid IN(SELECT ctid FROM `+table+` WHERE worker_id=$1 LIMIT 1000)`, v.id)
				if e != nil {
					return e
				}
				more = more || tag.RowsAffected() == 1000
			}
		}
		if !more {
			if _, e = s.pool.Exec(ctx, `DELETE FROM worker_retention_scopes WHERE worker_id=$1 AND generation=$2`, v.id, v.generation); e != nil {
				return e
			}
		}
	}
	return nil
}

// A bounded keyset sweep catches pre-existing or externally-created orphan
// input rows. The cursor is durable; a restart resumes rather than rescans.
func (s *Store) retainOrphanInputs(ctx context.Context) error {
	const cursor = "retention_build_input_cursor"
	var after string
	err := s.pool.QueryRow(ctx, `WITH candidates AS MATERIALIZED(SELECT build_id FROM krun_worker_build_private WHERE build_id>COALESCE((SELECT value FROM krun_meta WHERE key=$1),'') ORDER BY build_id LIMIT 1000),removed AS(DELETE FROM krun_worker_build_private p WHERE build_id IN(SELECT build_id FROM candidates) AND NOT EXISTS(SELECT 1 FROM krun_worker_builds b WHERE b.build_id=p.build_id)) SELECT COALESCE(max(build_id),'') FROM candidates`, cursor).Scan(&after)
	if err != nil {
		return err
	}
	_, err = s.pool.Exec(ctx, `INSERT INTO krun_meta(key,value) VALUES($1,$2) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, cursor, after)
	return err
}
