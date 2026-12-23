package storage

import (
	"context"
	"errors"

	"github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/storage/models"
)

func (s *Store) OpenRuntimeSession(ctx context.Context, pool, pod, epoch, session string) error {
	return s.OpenRuntimeSessionWithAccess(ctx, pool, pod, epoch, session, false)
}

func (s *Store) OpenRuntimeSessionWithAccess(ctx context.Context, pool, pod, epoch, session string, negotiated bool) error {
	if pod == "" || len(pod) > 128 {
		return domain.Invalid("SESSION_INVALID", "Invalid runtime session identity")
	}
	row := models.RuntimeSession{
		PodUID:         pod,
		Pool:           pool,
		ConfigEpoch:    epoch,
		SessionID:      session,
		AccessProtocol: negotiated,
	}
	_, err := s.orm.NewInsert().Model(&row).
		Column("pod_uid", "pool", "config_epoch", "session_id", "access_protocol").
		On("CONFLICT (pod_uid) DO UPDATE").
		Set("pool = EXCLUDED.pool").
		Set("config_epoch = EXCLUDED.config_epoch").
		Set("session_id = EXCLUDED.session_id").
		Set("access_protocol = EXCLUDED.access_protocol").
		Set("inventory_complete = FALSE").
		Set("connected = TRUE").
		Set("fresh = FALSE").
		Set("rejected = FALSE").
		Set("updated_at = now()").
		Returning("NULL").
		Exec(ctx)
	return err
}

func (s *Store) TouchRuntimeSession(ctx context.Context, pod, session string, complete, fresh bool) error {
	result, err := s.orm.NewUpdate().Model((*models.RuntimeSession)(nil)).
		Set("inventory_complete = ?", complete).
		Set("fresh = ?", fresh).
		Set("updated_at = now()").
		Where("pod_uid = ?", pod).
		Where("session_id = ?", session).
		Where("connected").
		Exec(ctx)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err == nil && count != 1 {
		return errors.New("runtime session was replaced or expired")
	}
	return err
}

func (s *Store) CloseRuntimeSession(ctx context.Context, pod, session string, rejected bool) error {
	_, err := s.orm.NewUpdate().Model((*models.RuntimeSession)(nil)).
		Set("connected = FALSE").
		Set("fresh = FALSE").
		Set("rejected = ?", rejected).
		Set("updated_at = now()").
		Where("pod_uid = ?", pod).
		Where("session_id = ?", session).
		Exec(ctx)
	return err
}

// RuntimePropagation counts a trusted membership snapshot supplied by the
// Kubernetes adapter. Missing sessions are unknown, never silently excluded.
func (s *Store) RuntimePropagation(ctx context.Context, pool, worker, environment string, pods []string, confirmed bool) (domain.RuntimePropagation, error) {
	return s.runtimePropagation(ctx, "deployment", pool, worker, environment, pods, confirmed)
}

func (s *Store) AccessPropagation(ctx context.Context, pool, worker, environment string, pods []string, confirmed bool) (domain.RuntimePropagation, error) {
	return s.runtimePropagation(ctx, "access_policy", pool, worker, environment, pods, confirmed)
}

func (s *Store) runtimePropagation(ctx context.Context, kind, pool, worker, environment string, pods []string, confirmed bool) (domain.RuntimePropagation, error) {
	out := domain.RuntimePropagation{MembershipConfirmed: confirmed, State: "unknown", Total: len(pods)}
	if err := s.pool.QueryRow(ctx, `SELECT m.value,COALESCE(g.generation,1),COALESCE(g.incarnation,md5($3::text||':'||e.worker_id||'/'||e.env_name))
		FROM krun_worker_environments e JOIN krun_meta m ON m.key='worker_config_epoch'
		LEFT JOIN worker_runtime_generations g ON g.kind=$3 AND g.resource_id=e.worker_id||'/'||e.env_name
		WHERE e.worker_id=$1 AND e.env_name=$2`, worker, environment, kind).Scan(&out.Epoch, &out.Generation, &out.Incarnation); err != nil {
		return out, err
	}
	if !confirmed {
		var discovered []string
		err := s.orm.NewSelect().Model((*models.RuntimeSession)(nil)).
			Column("pod_uid").
			Where("pool = ?", pool).
			Where("updated_at > now() - interval '1 minute'").
			Order("pod_uid ASC").
			Scan(ctx, &discovered)
		if err != nil {
			return out, err
		}
		pods = append(pods, discovered...)
		out.Total = len(pods)
	}
	rows, err := s.pool.Query(ctx, `SELECT s.pod_uid,s.connected,s.fresh,s.inventory_complete AND ($5<>'access_policy' OR s.access_protocol),s.rejected,
		s.config_epoch=s2.epoch,s.updated_at>now()-interval '15 seconds',a.incarnation,a.generation
		FROM unnest($1::text[]) wanted(pod) LEFT JOIN worker_runtime_sessions s ON s.pod_uid=wanted.pod AND s.pool=$2
		CROSS JOIN (SELECT $3::text AS epoch) s2 LEFT JOIN worker_runtime_resource_acks a ON a.pod_uid=s.pod_uid AND a.session_id=s.session_id
		AND a.config_epoch=s.config_epoch AND a.pool=s.pool AND a.kind=$5 AND a.resource_id=$4`, pods, pool, out.Epoch, worker+"/"+environment, kind)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var pod, incarnation *string
		var connected, fresh, complete, rejected, sameEpoch, recent *bool
		var generation *int64
		if err = rows.Scan(&pod, &connected, &fresh, &complete, &rejected, &sameEpoch, &recent, &incarnation, &generation); err != nil {
			return out, err
		}
		if rejected != nil && *rejected {
			out.Rejected++
			continue
		}
		if pod == nil || connected == nil || !*connected || fresh == nil || !*fresh || complete == nil || !*complete || sameEpoch == nil || !*sameEpoch || recent == nil || !*recent {
			out.Unknown++
			continue
		}
		if generation == nil {
			out.Unsubscribed++
			continue
		}
		if incarnation != nil && *incarnation == out.Incarnation && (*generation == out.Generation || kind == "deployment" && *generation > out.Generation) {
			out.Applied++
		} else {
			out.Lagging++
		}
	}
	if err = rows.Err(); err != nil {
		return out, err
	}
	if confirmed && out.Total > 0 && out.Unknown == 0 && out.Rejected == 0 {
		if out.Lagging == 0 {
			out.State = "current"
		} else {
			out.State = "pending"
		}
	}
	return out, nil
}

func (s *Store) PruneRuntimeResourceAcks(ctx context.Context, pod, session string, refs []domain.ResourceRef) error {
	keys := make([]string, 0, len(refs))
	for _, ref := range refs {
		keys = append(keys, ref.Key())
	}
	_, err := s.pool.Exec(ctx, `DELETE FROM worker_runtime_resource_acks WHERE pod_uid=$1 AND session_id=$2 AND NOT(kind||':'||resource_id=ANY($3::text[]))`, pod, session, keys)
	return err
}
