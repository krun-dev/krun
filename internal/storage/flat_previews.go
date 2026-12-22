package storage

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/krun-dev/krun/internal/domain"
)

// Include retired hosts and held labels: neither may be reassigned while old
// clients and cached routes can still reach the previous address.
const flatPreviewCandidates = `
 SELECT candidates.host,candidates.label
 FROM unnest($2::text[],$3::text[]) AS candidates(host,label)
 WHERE NOT EXISTS (SELECT 1 FROM krun_worker_hostnames h WHERE h.host=candidates.host)
 AND NOT EXISTS (SELECT 1 FROM worker_runtime_bindings b WHERE b.host=candidates.host AND b.worker_id<>$1)
 AND NOT EXISTS (SELECT 1 FROM krun_worker_address_claims a WHERE a.label=candidates.label
  AND (a.expires_at IS NULL OR a.expires_at>now()) AND (a.owner_kind<>'flat-preview' OR a.owner_id<>$1))`

func (s *Store) UnavailableFlatPreviews(ctx context.Context, worker string, candidates map[string]string) (map[string]bool, error) {
	hosts, labels := make([]string, 0, len(candidates)), make([]string, 0, len(candidates))
	blocked := make(map[string]bool, len(candidates))
	for h, l := range candidates {
		hosts = append(hosts, h)
		labels = append(labels, l)
		blocked[h] = true
	}
	rows, err := s.pool.Query(ctx, flatPreviewCandidates, worker, hosts, labels)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var host, label string
		if err := rows.Scan(&host, &label); err != nil {
			return nil, err
		}
		delete(blocked, host)
	}
	return blocked, rows.Err()
}

// Reserve inside the binding transaction. An existing address always wins,
// including a concurrent claim between the API response and publication.
func reserveFlatPreviews(ctx context.Context, tx pgx.Tx, worker string, bindings []domain.RuntimeRouteBinding) (map[string]bool, error) {
	var hosts, labels []string
	for _, r := range bindings {
		if r.FlatPreviewClaim != "" && r.Worker == worker {
			hosts = append(hosts, r.Host)
			labels = append(labels, r.FlatPreviewClaim)
		}
	}
	granted := map[string]bool{}
	if len(hosts) > 0 {
		rows, err := tx.Query(ctx, `WITH candidates AS (`+flatPreviewCandidates+`), reserved AS (
 INSERT INTO krun_worker_address_claims(label,owner_kind,owner_id)
 SELECT DISTINCT label,'flat-preview',$1 FROM candidates ORDER BY label
 ON CONFLICT(label) DO UPDATE SET owner_kind=excluded.owner_kind,owner_id=excluded.owner_id,expires_at=NULL
 WHERE (krun_worker_address_claims.owner_kind='flat-preview' AND krun_worker_address_claims.owner_id=$1)
 OR krun_worker_address_claims.expires_at<=now()
 RETURNING label)
 SELECT host FROM candidates JOIN reserved USING(label)`, worker, hosts, labels)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var host string
			if err := rows.Scan(&host); err != nil {
				return nil, err
			}
			granted[host] = true
		}
		if err = rows.Err(); err != nil {
			return nil, err
		}
	}
	_, err := tx.Exec(ctx, `UPDATE krun_worker_address_claims SET expires_at=now()+interval '31 days'
 WHERE owner_kind='flat-preview' AND owner_id=$1 AND expires_at IS NULL
 AND NOT (label=ANY(COALESCE($2::text[],ARRAY[]::text[])))`, worker, labels)
	return granted, err
}
