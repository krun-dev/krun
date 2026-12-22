package storage

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/krun-dev/krun/internal/domain"
)

type PlatformLimits struct {
	Workers       int   `json:"workers"`
	Buckets       int   `json:"buckets"`
	ActiveBuilds  int   `json:"active_builds"`
	ArtifactBytes int64 `json:"artifact_bytes"`
	Revision      int   `json:"revision"`
}

// A zero limit leaves that dimension unbounded. Never evict existing resources.
func (s *Store) SetPlatformLimits(ctx context.Context, org string, l PlatformLimits) (PlatformLimits, error) {
	if l.Workers < 0 || l.Buckets < 0 || l.ActiveBuilds < 0 || l.ArtifactBytes < 0 || l.Revision < 0 ||
		l.Workers > 1e9 || l.Buckets > 1e9 || l.ActiveBuilds > 1e9 || l.ArtifactBytes > 9007199254740991 {
		return l, domain.Invalid("INVALID_REQUEST", "Invalid limit")
	}
	err := s.pool.QueryRow(ctx, `
 WITH changed AS (
 UPDATE krun_platform_limits SET workers=$2,buckets=$3,active_builds=$4,artifact_bytes=$5,revision=revision+1
 WHERE org_id=$1 AND revision=$6 RETURNING revision
 ), created AS (
 INSERT INTO krun_platform_limits(org_id,workers,buckets,active_builds,artifact_bytes)
 SELECT org_id,$2,$3,$4,$5 FROM krun_organizations WHERE org_id=$1 AND $6=0
 ON CONFLICT DO NOTHING RETURNING revision
 ) SELECT revision FROM changed UNION ALL SELECT revision FROM created`,
		org, l.Workers, l.Buckets, l.ActiveBuilds, l.ArtifactBytes, l.Revision).Scan(&l.Revision)
	if errors.Is(err, pgx.ErrNoRows) {
		return l, domain.Conflict("REVISION_CONFLICT", "Organization or limits changed")
	}
	return l, err
}

type quotaTx interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

// Serialize admissions only for organizations with a configured limit. Count in
// a second statement so READ COMMITTED observes the preceding writer's commit.
func checkCapacity(ctx context.Context, tx quotaTx, account, dimension string, delta int64) error {
	if delta < 0 {
		return nil
	}
	var org string
	var limit, used int64
	var usage string
	switch dimension {
	case "workers":
		usage = "SELECT count(*) FROM krun_resources WHERE kind='worker' AND org_id=$1"
	case "buckets":
		usage = "SELECT count(*) FROM krun_worker_buckets"
	case "active_builds":
		usage = "SELECT count(*) FROM krun_worker_builds"
	case "artifact_bytes":
		usage = "SELECT coalesce(sum(size_bytes),0) FROM krun_worker_artifacts"
	default:
		return errors.New("unknown quota dimension")
	}
	if dimension != "workers" {
		usage += " WHERE (org_id=$1 OR org_id IN (SELECT workspace_id FROM krun_workspaces WHERE org_id=$1))"
		if dimension == "active_builds" {
			usage += " AND state NOT IN ('succeeded','failed')"
		}
	}
	err := tx.QueryRow(ctx, `UPDATE krun_platform_limits SET revision=revision
 WHERE org_id=coalesce((SELECT org_id FROM krun_workspaces WHERE workspace_id=$1),$1) AND `+dimension+`>0 RETURNING org_id,`+dimension, account).Scan(&org, &limit)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if err = tx.QueryRow(ctx, usage, org).Scan(&used); err != nil {
		return err
	}
	if delta > limit-used {
		return domain.Problem(409, "ORGANIZATION_LIMIT", "Organization limit reached: "+dimension)
	}
	return nil
}
