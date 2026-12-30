package storage

import (
	"context"
	"maps"
	"slices"

	"github.com/jackc/pgx/v5"
	"github.com/krun-dev/krun/internal/domain"
)

// Count, rows and labels share a read-only snapshot so a concurrent publish
// cannot move items within a single response.
// The caller supplies only environments the actor may read. Filtering has
// to precede both the count and the window functions used to group builds.
type BuildHistoryQuery struct {
	Account, Worker              string
	Environments                 []string
	Environment, Artifact, State string
	Size, Offset                 int
}

type BuildHistoryPage struct {
	Items          []domain.WorkerBuild `json:"items"`
	Total          int                  `json:"total_count"`
	VersionCount   int                  `json:"version_count"`
	ArtifactCounts map[string]int       `json:"artifact_counts,omitempty"`
	VersionIDs     map[string][]string  `json:"version_ids,omitempty"`
}

const visibleBuilds = ` FROM krun_worker_builds
 WHERE org_id=$1 AND worker_id=$2 AND env_name=ANY($3)
 AND ($4='' OR artifact_id=$4) AND ($5='' OR state=$5)`

func (s *Store) BuildHistoryPage(ctx context.Context, q BuildHistoryQuery) (BuildHistoryPage, error) {
	out := BuildHistoryPage{Items: []domain.WorkerBuild{}, ArtifactCounts: map[string]int{}, VersionIDs: map[string][]string{}}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return out, err
	}
	defer tx.Rollback(ctx)

	args := []any{q.Account, q.Worker, q.Environments, q.Artifact, q.State}
	batch := &pgx.Batch{}
	batch.Queue("SELECT count(*)"+visibleBuilds, args...).QueryRow(func(row pgx.Row) error {
		return row.Scan(&out.Total)
	})
	// Only the delivery table groups identical successful artifacts. Order the
	// groups by their newest build, then page individual rows within that order.
	const order = ` ORDER BY created_at DESC,build_id COLLATE "C"`
	statement := "SELECT " + workerBuildColumns + visibleBuilds + order + " LIMIT $6 OFFSET $7"
	if q.Environment != "" {
		// Keep the window and sort narrow. Fetch repository and other payload
		// columns by primary key only for the page that will be returned.
		const groupedOrder = ` ORDER BY group_time DESC,group_id,created_at DESC,build_id COLLATE "C"`
		statement = `SELECT ` + workerBuildColumns + `,group_size FROM krun_worker_builds JOIN (
          SELECT build_id,count(*) OVER artifact AS group_size,
                 first_value(created_at) OVER artifact AS group_time,
                 first_value(build_id COLLATE "C") OVER artifact AS group_id` + visibleBuilds + `
          WINDOW artifact AS (
            PARTITION BY CASE WHEN state='succeeded' AND artifact_id<>'' THEN 'a:'||artifact_id ELSE 'b:'||build_id END` +
			order + ` ROWS BETWEEN UNBOUNDED PRECEDING AND UNBOUNDED FOLLOWING)` +
			groupedOrder + ` LIMIT $6 OFFSET $7
       ) visible USING(build_id)` + groupedOrder
	}
	batch.Queue(statement, append(args, q.Size, q.Offset)...).Query(func(rows pgx.Rows) error {
		for rows.Next() {
			var count int
			var extra []any
			if q.Environment != "" {
				extra = []any{&count}
			}
			build, err := scanWorkerBuild(rows, extra...)
			if err != nil {
				return err
			}
			out.Items = append(out.Items, build)
			if count > 0 && build.State == "succeeded" && build.Artifact != "" {
				out.ArtifactCounts[build.Artifact] = count
			}
		}
		return rows.Err()
	})
	if err := tx.SendBatch(ctx, batch).Close(); err != nil || q.Environment == "" {
		return out, err
	}
	// The header counts all deployed versions. Return identifiers only for
	// artifacts on this page, never old versions' variables or bindings.
	artifacts := slices.Collect(maps.Keys(out.ArtifactCounts))
	err = tx.QueryRow(ctx, `WITH deployed AS (
        SELECT v.artifact_id,v.version_id,max(h.revision) AS last_revision
        FROM krun_worker_environments e
        JOIN krun_worker_versions v USING(worker_id,env_name)
        LEFT JOIN krun_worker_history h ON h.worker_id=e.worker_id AND h.env_name=e.env_name
             AND h.version_id=v.version_id AND h.revision>e.min_history_revision
        WHERE v.org_id=$1 AND v.worker_id=$2 AND v.env_name=$4 AND e.enabled
          AND (h.revision IS NOT NULL OR v.version_id IN (e.version_id,e.confirmed_version_id,e.candidate_version_id))
          AND EXISTS (SELECT 1 FROM krun_worker_builds b WHERE b.worker_id=$2 AND b.org_id=$1
               AND b.env_name=ANY($3) AND b.state='succeeded' AND b.artifact_id=v.artifact_id AND b.artifact_id<>''
               AND ($6='' OR b.artifact_id=$6) AND ($7='' OR b.state=$7))
        GROUP BY v.artifact_id,v.version_id
    ), labels AS (
        SELECT artifact_id,array_agg(version_id ORDER BY last_revision DESC,version_id) AS ids
        FROM deployed WHERE artifact_id=ANY($5) GROUP BY artifact_id
    )
    SELECT (SELECT count(*) FROM deployed),coalesce(jsonb_object_agg(artifact_id,ids),'{}') FROM labels`,
		q.Account, q.Worker, q.Environments, q.Environment, artifacts, q.Artifact, q.State).Scan(&out.VersionCount, &out.VersionIDs)
	return out, err
}

type EnvironmentHistoryQuery struct {
	Account, Worker, Environment string
	Size, Offset                 int
	Selected                     string
}

type ReleaseEntry struct {
	domain.WorkerHistory
	Tag string `json:"tag,omitempty"`
}

type ReleasePage struct {
	Items []ReleaseEntry `json:"items"`
	Total int            `json:"total_count"`
}

func (s *Store) ReleaseHistoryPage(ctx context.Context, q EnvironmentHistoryQuery) (ReleasePage, error) {
	out := ReleasePage{Items: []ReleaseEntry{}}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return out, err
	}
	defer tx.Rollback(ctx)

	const history = ` FROM krun_worker_history h JOIN krun_worker_environments e USING(worker_id,env_name)
  WHERE h.worker_id=$1 AND h.env_name=$2 AND h.revision>e.min_history_revision`
	batch := &pgx.Batch{}
	batch.Queue("SELECT count(*)"+history, q.Worker, q.Environment).QueryRow(func(row pgx.Row) error {
		return row.Scan(&out.Total)
	})
	batch.Queue(`SELECT h.revision,h.version_id,h.operation_id,h.kind,h.created_at,
   COALESCE((SELECT v.tag FROM krun_worker_versions v WHERE v.version_id=h.version_id
      AND v.org_id=$3 AND v.worker_id=h.worker_id AND v.env_name=h.env_name),'')`+history+
		" ORDER BY h.created_at DESC,h.revision DESC LIMIT $4 OFFSET $5", q.Worker, q.Environment, q.Account, q.Size, q.Offset).Query(func(rows pgx.Rows) error {
		for rows.Next() {
			var item ReleaseEntry
			if err := rows.Scan(&item.Revision, &item.Version, &item.Operation, &item.Kind, &item.Time, &item.Tag); err != nil {
				return err
			}
			out.Items = append(out.Items, item)
		}
		return rows.Err()
	})
	err = tx.SendBatch(ctx, batch).Close()
	return out, err
}

type ConfigurationPage struct {
	Items       []domain.WorkerConfiguration `json:"items"`
	Total       int                          `json:"total_count"`
	Page        int                          `json:"page"`
	CurrentName string                       `json:"current_name,omitempty"`
	Published   []string                     `json:"published,omitempty"`
}

func (s *Store) ConfigurationHistoryPage(ctx context.Context, q EnvironmentHistoryQuery, buckets map[string]domain.WorkerBucket) (ConfigurationPage, error) {
	out := ConfigurationPage{Items: []domain.WorkerConfiguration{}}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return out, err
	}
	defer tx.Rollback(ctx)

	const configurations = ` FROM krun_worker_configurations WHERE org_id=$1 AND worker_id=$2 AND env_name=$3`
	const order = ` ORDER BY created_at DESC,configuration_id COLLATE "C"`
	// Resolve a deep link by rank, without fetching or walking earlier pages.
	if q.Selected != "" {
		var index int
		err := tx.QueryRow(ctx, `SELECT coalesce((SELECT position FROM (
     SELECT configuration_id,row_number() OVER (`+order+`)-1 AS position`+configurations+`
     ) ranked WHERE configuration_id=$4),0)`, q.Account, q.Worker, q.Environment, q.Selected).Scan(&index)
		if err != nil {
			return out, err
		}
		q.Offset = index / q.Size * q.Size
	}
	out.Page = q.Offset/q.Size + 1
	batch := &pgx.Batch{}
	batch.Queue("SELECT count(*)"+configurations, q.Account, q.Worker, q.Environment).QueryRow(func(row pgx.Row) error {
		return row.Scan(&out.Total)
	})
	batch.Queue("SELECT "+workerConfigurationColumns+configurations+order+" LIMIT $4 OFFSET $5", q.Account, q.Worker, q.Environment, q.Size, q.Offset).Query(func(rows pgx.Rows) error {
		for rows.Next() {
			c, err := scanWorkerConfiguration(rows, buckets)
			if err != nil {
				return err
			}
			out.Items = append(out.Items, c)
		}
		return rows.Err()
	})
	batch.Queue(`WITH snapshots AS (SELECT configuration_id`+configurations+order+` LIMIT $4 OFFSET $5)
    SELECT DISTINCT c.configuration_id,c.name,v.version_id=e.confirmed_version_id
     FROM krun_worker_environments e JOIN krun_worker_versions v USING(worker_id,env_name)
     JOIN krun_worker_configurations c USING(org_id,worker_id,env_name,configuration_id)
     WHERE v.org_id=$1 AND v.worker_id=$2 AND v.env_name=$3 AND
      (v.version_id=e.confirmed_version_id OR (c.configuration_id IN (SELECT configuration_id FROM snapshots) AND EXISTS (
       SELECT 1 FROM krun_worker_history h WHERE h.worker_id=e.worker_id AND h.env_name=e.env_name
           AND h.revision>e.min_history_revision AND h.version_id=v.version_id)))`, q.Account, q.Worker, q.Environment, q.Size, q.Offset).Query(func(rows pgx.Rows) error {
		for rows.Next() {
			var id, name string
			var current bool
			if err := rows.Scan(&id, &name, &current); err != nil {
				return err
			}
			if current {
				out.CurrentName = name
			} else {
				out.Published = append(out.Published, id)
			}
		}
		return rows.Err()
	})
	err = tx.SendBatch(ctx, batch).Close()
	return out, err
}
