package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/storage/models"
)

func invalidAccessGrant() error {
	return domain.Problem(401, "ACCESS_GRANT_INVALID", "Login has expired or already been used")
}

func (s *Store) PutAccessHandoff(ctx context.Context, hash, binding string, h domain.AccessHandoff) error {
	row := models.AccessHandoff{
		CodeHash: hash, StateHash: binding, SessionID: h.SessionID,
		TargetHost: h.Host, WorkerID: h.WorkerID, Environment: h.Environment,
		Aud: h.Aud, PolicyVersion: h.PolicyVersion, RouteGeneration: h.RouteGeneration,
		RedirectPath: h.RedirectPath, ExpiresAt: h.ExpiresAt,
	}
	if h.Login != nil {
		raw, err := json.Marshal(h.Login)
		if err != nil {
			return err
		}
		row.LoginContext = raw
	}
	insert := s.orm.NewInsert().Model(&row).Returning("NULL")
	if h.Login == nil {
		// Bun encodes nil RawMessage as JSON null. Exchanges require SQL NULL.
		insert.Value("login_context", "NULL")
	}
	_, err := insert.Exec(ctx)
	return err
}

// Each OAuth state and CLI approval is bound to a browser cookie and may only
// be used once. The initial login page is read-only to allow provider choice.
func (s *Store) AccessLogin(ctx context.Context, hash, binding string) (domain.AccessHandoff, error) {
	var row models.AccessHandoff
	var err error
	if binding == "" {
		err = s.orm.NewSelect().Model(&row).
			Where("code_hash = ? AND state_hash = ''", hash).
			Where("expires_at > now() AND consumed_at IS NULL AND login_context IS NOT NULL").
			Scan(ctx)
	} else {
		err = s.orm.NewUpdate().Model(&row).Set("consumed_at = now()").
			Where("code_hash = ? AND state_hash = ?", hash, binding).
			Where("expires_at > now() AND consumed_at IS NULL AND login_context IS NOT NULL").
			Returning("*").Scan(ctx)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return domain.AccessHandoff{}, invalidAccessGrant()
	}
	if err != nil {
		return domain.AccessHandoff{}, err
	}
	h := domain.AccessHandoff{
		AccessTarget: domain.AccessTarget{Host: row.TargetHost, WorkerID: row.WorkerID, Environment: row.Environment,
			Aud: row.Aud, PolicyVersion: row.PolicyVersion, RouteGeneration: row.RouteGeneration},
		ExpiresAt: row.ExpiresAt, RedirectPath: row.RedirectPath,
	}
	if err := json.Unmarshal(row.LoginContext, &h.Login); err != nil || h.Login == nil {
		return domain.AccessHandoff{}, invalidAccessGrant()
	}
	return h, nil
}

// SaveAccessSession rotates the SSO cookie even for same-subject reauthentication.
// Updating an existing sid must never rebind it to another provider or subject.
func (s *Store) SaveAccessSession(ctx context.Context, session domain.AccessSession, hash, previousHash string) error {
	groups, err := json.Marshal(session.Groups)
	if err != nil {
		return err
	}
	row := models.AccessSession{
		ID: session.ID, IDHash: hash, ProviderID: session.ProviderID, Subject: session.Subject,
		Sub: session.Sub, UserID: session.UserID, Email: session.Email, EmailVerified: session.EmailVerified,
		Name: session.Name, Groups: groups, AuthenticatedAtMs: session.AuthenticatedAtMS, ExpiresAt: session.ExpiresAt,
	}
	if previousHash == "" {
		_, err = s.orm.NewInsert().Model(&row).Returning("NULL").Exec(ctx)
		return err
	}
	result, err := s.orm.NewUpdate().Model(&row).
		Column("id_hash", "user_id", "email", "email_verified", "name", "groups", "authenticated_at_ms", "expires_at").
		WherePK().Where("id_hash = ? AND provider_id = ? AND subject = ? AND sub = ?", previousHash, session.ProviderID, session.Subject, session.Sub).
		Where("revoked_at IS NULL AND expires_at > now() AND authenticated_at_ms <= ?", session.AuthenticatedAtMS).
		Exec(ctx)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n != 1 {
		return invalidAccessGrant()
	}
	return err
}

func (s *Store) RevokeAccessSession(ctx context.Context, hash string) error {
	_, err := s.orm.NewUpdate().Model((*models.AccessSession)(nil)).Set("revoked_at = now()").
		Where("id_hash = ? AND revoked_at IS NULL", hash).Exec(ctx)
	return err
}

func (s *Store) AccessSessionByHash(ctx context.Context, hash string) (domain.AccessSession, bool, error) {
	return readAccessSession(ctx, s.pool, "id_hash", hash)
}

func (s *Store) AccessSessionByID(ctx context.Context, id string) (domain.AccessSession, bool, error) {
	return readAccessSession(ctx, s.pool, "id", id)
}

func readAccessSession(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, column, value string) (domain.AccessSession, bool, error) {
	var session domain.AccessSession
	var raw []byte
	err := q.QueryRow(ctx, `SELECT id,provider_id,subject,sub,user_id,email,email_verified,name,groups,authenticated_at_ms,expires_at
        FROM krun_access_sessions WHERE `+column+`=$1 AND revoked_at IS NULL AND expires_at>now()`, value).
		Scan(&session.ID, &session.ProviderID, &session.Subject, &session.Sub, &session.UserID, &session.Email,
			&session.EmailVerified, &session.Name, &raw, &session.AuthenticatedAtMS, &session.ExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return session, false, nil
	}
	if err != nil {
		return session, false, err
	}
	err = json.Unmarshal(raw, &session.Groups)
	return session, err == nil, err
}

// Read policy, route and session at the same snapshot as the one-shot CAS.
// The callback evaluates policy locally and must not perform network I/O.
func (s *Store) RedeemAccessHandoff(ctx context.Context, hash, binding string, target domain.AccessTarget,
	check func(domain.AccessPolicy, int64, domain.AccessSession) error) (string, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	var sid, redirect string
	err = tx.QueryRow(ctx, `UPDATE krun_access_handoffs SET consumed_at=now()
        WHERE code_hash=$1 AND state_hash=$2 AND target_host=$3 AND worker_id=$4 AND environment=$5 AND aud=$6
        AND route_generation=$7 AND consumed_at IS NULL AND expires_at>now() AND login_context IS NULL
        RETURNING session_id,redirect_path`, hash, binding, target.Host, target.WorkerID, target.Environment, target.Aud, target.RouteGeneration).
		Scan(&sid, &redirect)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", invalidAccessGrant()
	}
	if err != nil {
		return "", err
	}
	session, ok, err := readAccessSession(ctx, tx, "id", sid)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", invalidAccessGrant()
	}
	policy, generation, err := accessPolicyByHost(ctx, tx, target.Host)
	if err != nil {
		return "", err
	}
	if err = check(policy, generation, session); err != nil {
		return "", err
	}
	return redirect, tx.Commit(ctx)
}
