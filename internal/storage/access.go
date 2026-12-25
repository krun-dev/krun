package storage

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/securetoken"
	"github.com/krun-dev/krun/internal/storage/models"
)

type accessReader interface {
	runtimeQueryer
	QueryRow(context.Context, string, ...any) pgx.Row
}

func readAccessPolicy(ctx context.Context, q accessReader, worker, env string) (domain.AccessPolicy, error) {
	p := domain.AccessPolicy{WorkerID: worker, Environment: env, ServiceTokens: []domain.AccessServiceToken{}}
	err := q.QueryRow(ctx, `SELECT aud,mode,providers,session_duration,allow_rules,exclude_rules,bypass_paths,
 identity_delivery,identity_fields,policy_version,revoked_before_ms,reauth_after_ms
 FROM krun_access_policies WHERE worker_id=$1 AND env_name=$2`, worker, env).Scan(
		&p.Aud, &p.Mode, &p.Providers, &p.SessionDuration, &p.Allow, &p.Exclude, &p.BypassPaths,
		&p.IdentityDelivery, &p.IdentityFields, &p.PolicyVersion, &p.RevokedBeforeMS, &p.ReauthAfterMS)
	if errors.Is(err, pgx.ErrNoRows) {
		p.AccessSettings = domain.AccessSettings{
			Mode: "public", PolicyVersion: 1,
			Providers: []string{}, Allow: []domain.AccessRule{}, Exclude: []domain.AccessRule{},
			BypassPaths: []string{}, IdentityFields: []string{},
		}
		return p, nil
	}
	if err != nil {
		return p, err
	}
	rows, err := q.Query(ctx, `SELECT client_id,name,secret_hash,expires_at,revoked_at
 FROM krun_access_service_tokens WHERE worker_id=$1 AND env_name=$2 AND expires_at > now()
 ORDER BY revoked_at DESC NULLS FIRST,expires_at DESC,client_id LIMIT 200`, worker, env)
	if err != nil {
		return p, err
	}
	defer rows.Close()
	for rows.Next() {
		var t domain.AccessServiceToken
		if err = rows.Scan(&t.ClientID, &t.Name, &t.SecretHash, &t.ExpiresAt, &t.RevokedAt); err != nil {
			return p, err
		}
		p.ServiceTokens = append(p.ServiceTokens, t)
	}
	return p, rows.Err()
}

// Resolve the host and its generation from the same snapshot as the policy.
// Multiple path rules are valid only when they share one environment.
func accessPolicyByHost(ctx context.Context, q accessReader, host string) (domain.AccessPolicy, int64, error) {
	var worker, env, pool string
	var generation int64
	err := q.QueryRow(ctx, `SELECT b.worker_id,b.env_name,b.pool,COALESCE(g.generation,1)
 FROM worker_runtime_bindings b
 JOIN krun_worker_environments e ON (e.worker_id,e.env_name)=(b.worker_id,b.env_name)
 LEFT JOIN worker_runtime_generations g ON g.kind='route' AND g.resource_id=b.pool||'/'||b.host
 WHERE b.host=$1 AND b.enabled AND e.enabled AND (b.expires_at IS NULL OR b.expires_at>now())
 AND NOT EXISTS(SELECT 1 FROM worker_runtime_bindings other WHERE other.host=b.host
 AND (other.worker_id,other.env_name,other.pool)<>(b.worker_id,b.env_name,b.pool)) LIMIT 1`, host).Scan(&worker, &env, &pool, &generation)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.AccessPolicy{}, 0, domain.NotFound()
	}
	if err != nil {
		return domain.AccessPolicy{}, 0, err
	}
	p, err := readAccessPolicy(ctx, q, worker, env)
	p.RuntimePool = pool
	if err == nil && p.Mode == "public" {
		return p, 0, domain.Forbidden()
	}
	return p, generation, err
}

func (s *Store) AccessPolicyByHost(ctx context.Context, host string) (domain.AccessPolicy, int64, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return domain.AccessPolicy{}, 0, err
	}
	defer tx.Rollback(ctx)
	p, g, err := accessPolicyByHost(ctx, tx, host)
	if err != nil {
		return p, 0, err
	}
	return p, g, tx.Commit(ctx)
}

type AccessDomains struct {
	Primary []string
	Fixed   []string
}

func (d AccessDomains) All() []string {
	seen := make(map[string]struct{}, len(d.Primary)+len(d.Fixed))
	out := make([]string, 0, len(d.Primary)+len(d.Fixed))
	for _, host := range d.Primary {
		if _, ok := seen[host]; ok {
			continue
		}
		seen[host] = struct{}{}
		out = append(out, host)
	}
	for _, host := range d.Fixed {
		if _, ok := seen[host]; ok {
			continue
		}
		seen[host] = struct{}{}
		out = append(out, host)
	}
	return out
}

func (s *Store) AccessPolicyDetail(ctx context.Context, worker, env string) (domain.AccessPolicy, AccessDomains, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return domain.AccessPolicy{}, AccessDomains{}, err
	}
	defer tx.Rollback(ctx)
	p, err := readAccessPolicy(ctx, tx, worker, env)
	if err != nil {
		return p, AccessDomains{}, err
	}
	var primary, fixed []string
	err = tx.QueryRow(ctx, `SELECT
 ARRAY(SELECT DISTINCT host FROM worker_runtime_bindings WHERE worker_id=$1 AND env_name=$2
 AND fixed_version_id='' AND (expires_at IS NULL OR expires_at>now()) ORDER BY host),
 ARRAY(SELECT DISTINCT host FROM worker_runtime_bindings WHERE worker_id=$1 AND env_name=$2
 AND fixed_version_id<>'' AND (expires_at IS NULL OR expires_at>now()) ORDER BY host)
 FROM krun_worker_environments WHERE worker_id=$1 AND env_name=$2`, worker, env).Scan(&primary, &fixed)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, AccessDomains{}, domain.NotFound()
	}
	if err != nil {
		return p, AccessDomains{}, err
	}
	if primary == nil {
		primary = []string{}
	}
	if fixed == nil {
		fixed = []string{}
	}
	domains := AccessDomains{Primary: primary, Fixed: fixed}
	return p, domains, tx.Commit(ctx)
}

func (s *Store) AccessPolicy(ctx context.Context, worker, env string) (domain.AccessPolicy, []string, error) {
	p, domains, err := s.AccessPolicyDetail(ctx, worker, env)
	if err != nil {
		return p, nil, err
	}
	return p, domains.All(), nil
}

// Every write takes the same environment lock, including token rotation. Policy,
// service credentials and runtime invalidation commit together.
type AccessChange struct {
	Action   string
	Settings domain.AccessSettings
	Token    domain.AccessServiceToken
}

func (s *Store) ChangeAccess(ctx context.Context, worker, env string, change AccessChange) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var present bool
	err = tx.QueryRow(ctx, `SELECT true FROM krun_worker_environments WHERE worker_id=$1 AND env_name=$2 FOR UPDATE`, worker, env).Scan(&present)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.NotFound()
	}
	if err != nil {
		return err
	}
	p, err := readAccessPolicy(ctx, tx, worker, env)
	if err != nil {
		return err
	}
	if change.Action != "update" && (p.Aud == "" || p.Mode == "public" && change.Action != "token.revoke") {
		return domain.Conflict("ACCESS_DISABLED", "Enable access on this environment first")
	}
	switch change.Action {
	case "update":
		if change.Settings.PolicyVersion != p.PolicyVersion {
			return domain.Conflict("ACCESS_VERSION_CONFLICT", fmt.Sprintf("Reload the current policy before saving (current policy_version is %d; submit the current version, not an incremented one)", p.PolicyVersion))
		}
		if change.Settings.Mode != "public" {
			if err = checkAccessHosts(ctx, tx, worker, env); err != nil {
				return err
			}
		}
		p.AccessSettings = change.Settings
		if p.Aud == "" {
			p.Aud = securetoken.Digest(securetoken.Random())
		}
	case "revoke", "reauthenticate":
		p.RevokedBeforeMS = max(time.Now().UnixMilli(), p.RevokedBeforeMS)
		if change.Action == "reauthenticate" {
			p.ReauthAfterMS = p.RevokedBeforeMS
		}
	case "token.create":
		t := change.Token
		active := 0
		for _, token := range p.ServiceTokens {
			if token.RevokedAt == nil {
				active++
			}
		}
		if active >= 100 {
			return domain.Conflict("ACCESS_TOKEN_LIMIT", "Service token limit reached")
		}
		_, err = tx.Exec(ctx, `INSERT INTO krun_access_service_tokens(worker_id,env_name,client_id,name,secret_hash,expires_at)
  VALUES($1,$2,$3,$4,$5,$6)`, worker, env, t.ClientID, t.Name, t.SecretHash, t.ExpiresAt)
	case "token.revoke":
		tag, e := tx.Exec(ctx, `UPDATE krun_access_service_tokens SET revoked_at=now() WHERE worker_id=$1 AND env_name=$2 AND client_id=$3 AND revoked_at IS NULL`, worker, env, change.Token.ClientID)
		if e != nil {
			return e
		}
		if tag.RowsAffected() != 1 {
			return domain.NotFound()
		}
	default:
		return domain.Invalid("ACCESS_ACTION_INVALID", "Invalid access action")
	}
	// Service token changes refresh the runtime snapshot without invalidating
	// browser and CLI sessions or conflicting with a pending policy edit.
	if change.Action != "token.create" && change.Action != "token.revoke" {
		p.PolicyVersion++
		_, err = tx.Exec(ctx, `INSERT INTO krun_access_policies(worker_id,env_name,aud,mode,providers,session_duration,allow_rules,exclude_rules,bypass_paths,
 identity_delivery,identity_fields,policy_version,revoked_before_ms,reauth_after_ms)
 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)
 ON CONFLICT(worker_id,env_name) DO UPDATE SET mode=excluded.mode,providers=excluded.providers,
 session_duration=excluded.session_duration,allow_rules=excluded.allow_rules,exclude_rules=excluded.exclude_rules,
 bypass_paths=excluded.bypass_paths,identity_delivery=excluded.identity_delivery,identity_fields=excluded.identity_fields,
 policy_version=excluded.policy_version,revoked_before_ms=excluded.revoked_before_ms,reauth_after_ms=excluded.reauth_after_ms,updated_at=now()`,
			worker, env, p.Aud, p.Mode, p.Providers, p.SessionDuration,
			p.Allow, p.Exclude, p.BypassPaths, p.IdentityDelivery, p.IdentityFields,
			p.PolicyVersion, p.RevokedBeforeMS, p.ReauthAfterMS)
	}
	if err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `SELECT krun_runtime_touch('access_policy',$1)`, worker+"/"+env); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func checkAccessHosts(ctx context.Context, tx pgx.Tx, worker, env string) error {
	var shared bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM worker_runtime_bindings b JOIN worker_runtime_bindings other USING(host)
 WHERE b.worker_id=$1 AND b.env_name=$2 AND (other.worker_id,other.env_name)<>(b.worker_id,b.env_name))
 OR ($2='production' AND EXISTS(
 SELECT 1 FROM krun_worker_hostname_routes r WHERE r.worker_id=$1 AND
 (EXISTS (SELECT 1 FROM krun_worker_hostname_routes other WHERE other.host=r.host AND other.worker_id<>r.worker_id)
 OR NOT EXISTS(SELECT 1 FROM krun_worker_hostname_routes root WHERE root.host=r.host AND root.worker_id=r.worker_id AND root.match_type='prefix' AND root.path='/' AND root.enabled))))`, worker, env).Scan(&shared)
	if err != nil {
		return err
	}
	if shared {
		return domain.Conflict("ACCESS_SHARED_HOST", "A protected hostname requires one environment and an enabled root prefix")
	}
	return nil
}

func deleteWorkerAccess(ctx context.Context, tx pgx.Tx, worker, env string) error {
	_, err := tx.Exec(ctx, `WITH removed AS (DELETE FROM krun_access_policies WHERE worker_id=$1 AND ($2='' OR env_name=$2) RETURNING env_name)
 SELECT krun_runtime_touch('access_policy',$1||'/'||env_name,true) FROM removed`, worker, env)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `DELETE FROM krun_access_service_tokens WHERE worker_id=$1 AND ($2='' OR env_name=$2)`, worker, env)
	return err
}

func (s *Store) StaticAccessAllowed(ctx context.Context, organization, worker string) (bool, error) {
	var allowed bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM krun_workers w WHERE w.worker_id=$1 AND w.org_id=$2 AND NOT EXISTS
 (SELECT 1 FROM krun_access_policies a WHERE a.worker_id=w.worker_id AND a.mode<>'public'))`, worker, organization).Scan(&allowed)
	return allowed, err
}

// Lock the same environment rows as ChangeAccess so two concurrent edits
// cannot attach an unrelated origin while enabling a protected hostname.
func checkManagedAccess(ctx context.Context, tx pgx.Tx, item domain.ManagedHostname) error {
	ids := map[string]bool{}
	root := false
	for _, route := range item.Routes {
		if route.Match == "prefix" && route.Path == "/" && route.Enabled {
			root = true
		}
		ids[route.Worker] = true
	}
	if len(ids) == 0 || (len(ids) == 1 && root) {
		return nil
	}
	workers := make([]string, 0, len(ids))
	for w := range ids {
		if w != "" {
			workers = append(workers, w)
		}
	}
	if _, err := tx.Exec(ctx, `SELECT worker_id FROM krun_worker_environments WHERE worker_id=ANY($1) AND env_name='production' ORDER BY worker_id FOR SHARE`, workers); err != nil {
		return err
	}
	var protected bool
	err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM krun_access_policies WHERE worker_id=ANY($1) AND env_name='production' AND mode<>'public')`, workers).Scan(&protected)
	if err != nil {
		return err
	}
	if protected {
		return domain.Conflict("ACCESS_SHARED_HOST", "A protected hostname requires one environment and an enabled root prefix")
	}
	return nil
}

// Refuse a configuration rollback that would silently remove the ingress gate.
func (s *Store) HasProtectedEnvironments(ctx context.Context) (bool, error) {
	return s.orm.NewSelect().Model((*models.AccessPolicy)(nil)).Where("mode <> ?", "public").Exists(ctx)
}
