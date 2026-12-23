package storage

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/krun-dev/krun/internal/domain"
)

// AccessRuntimeStore adds only the public verification material to runtime
// resources. The signing key never enters storage or the configuration stream.
type AccessRuntimeStore struct {
	*Store
	Issuer string
	JWKS   json.RawMessage
}

func (s AccessRuntimeStore) RuntimeResources(ctx context.Context, pool string, refs []domain.ResourceRef) (string, []domain.RuntimeResource, error) {
	return s.Store.runtimeResources(ctx, pool, refs, &s)
}

type accessProjection struct {
	WorkerID         string          `json:"worker_id"`
	Environment      string          `json:"environment"`
	Mode             string          `json:"mode"`
	Aud              string          `json:"aud"`
	PolicyVersion    int64           `json:"policy_version"`
	RevokedBeforeMS  int64           `json:"revoked_before_ms"`
	BypassPaths      []string        `json:"bypass_paths"`
	IdentityDelivery string          `json:"identity_delivery"`
	IdentityFields   []string        `json:"identity_fields"`
	ServiceTokens    json.RawMessage `json:"service_tokens"`
	Issuer           string          `json:"issuer"`
	JWKS             json.RawMessage `json:"jwks"`
}

// Start from the placement, not the policy table. Absence of a policy on
// an existing environment is an explicit public dependency that can be revoked.
func (s AccessRuntimeStore) project(ctx context.Context, tx pgx.Tx, pool string, ids []string, put func(domain.ResourceRef, any, ...domain.ResourceRef) error) error {
	workers := make([]string, 0, len(ids))
	envs := make([]string, 0, len(ids))
	for _, id := range ids {
		w, env, ok := strings.Cut(id, "/")
		if !ok || w == "" || env == "" {
			return domain.Invalid("CONFIG_RESOURCE_INVALID", "Invalid access identifier")
		}
		workers = append(workers, w)
		envs = append(envs, env)
	}
	rows, err := tx.Query(ctx, `SELECT e.worker_id,e.env_name,COALESCE(a.mode,'public'),COALESCE(a.aud,''),
 COALESCE(a.policy_version,1),COALESCE(a.revoked_before_ms,0),COALESCE(a.bypass_paths,'{}'),
 COALESCE(a.identity_delivery,'none'),COALESCE(a.identity_fields,'{}'),
 COALESCE((SELECT jsonb_agg(jsonb_build_object('client_id',t.client_id,'secret_hash',t.secret_hash,'expires_at',t.expires_at) ORDER BY t.client_id)
 FROM krun_access_service_tokens t WHERE t.worker_id=a.worker_id AND t.env_name=a.env_name
 AND a.mode<>'public' AND t.revoked_at IS NULL AND t.expires_at > now()),'[]'::jsonb)
 FROM krun_worker_environments e
 JOIN unnest($1::text[],$2::text[]) requested(worker_id,env_name) USING(worker_id,env_name)
 LEFT JOIN krun_access_policies a USING(worker_id,env_name)
 WHERE EXISTS (SELECT 1 FROM krun_worker_placements p JOIN krun_workers w ON w.worker_id=p.worker_id
 AND w.org_id=p.org_id AND w.network_profile=p.network_profile
 WHERE p.worker_id=e.worker_id AND p.pool_id=$3 AND p.state IN ('preparing','ready','active'))`, workers, envs, pool)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		p := accessProjection{Issuer: s.Issuer, JWKS: s.JWKS}
		if err = rows.Scan(&p.WorkerID, &p.Environment, &p.Mode, &p.Aud,
			&p.PolicyVersion, &p.RevokedBeforeMS, &p.BypassPaths,
			&p.IdentityDelivery, &p.IdentityFields, &p.ServiceTokens); err != nil {
			return err
		}
		ref := domain.ResourceRef{Kind: "access_policy", ID: p.WorkerID + "/" + p.Environment}
		if err = put(ref, p); err != nil {
			return err
		}
	}
	return rows.Err()
}
