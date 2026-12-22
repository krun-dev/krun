package storage

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/storage/models"
)

// flushAudits writes a request-local batch atomically. IAM mutations call the
// same insertion helper from their business transaction instead.
func (s *Store) flushAudits(ctx context.Context, entries []domain.Audit) error {
	if len(entries) == 0 {
		return nil
	}
	tx, err := s.beginORMTransaction(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err = insertAudits(ctx, tx, entries); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func insertAudits(ctx context.Context, tx interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}, entries []domain.Audit) error {
	if len(entries) == 0 {
		return nil
	}
	if transaction, ok := tx.(ormTransaction); ok {
		rows := make([]models.Audit, 0, len(entries))
		for _, entry := range entries {
			rows = append(rows, models.Audit{ID: entry.ID, Time: entry.Time, Actor: entry.Actor, Credential: entry.Credential, KeyID: entry.KeyID, Action: entry.Action, Resource: entry.Resource, OrganizationID: entry.Organization, Allowed: entry.Allowed, RequestID: entry.RequestID, Revision: entry.Revision})
		}
		_, err := transaction.orm.NewInsert().Model(&rows).On("CONFLICT (id) DO NOTHING").Returning("NULL").Exec(ctx)
		return err
	}
	for _, a := range entries {
		if _, err := tx.Exec(ctx, `INSERT INTO krun_audits (id, time, actor, credential, key_id, action, resource, organization_id, allowed, request_id, revision) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11) ON CONFLICT (id) DO NOTHING`, a.ID, a.Time, a.Actor, a.Credential, a.KeyID, a.Action, a.Resource, a.Organization, a.Allowed, a.RequestID, a.Revision); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) AppendAudits(ctx context.Context, entries []domain.Audit) error {
	if len(entries) == 0 {
		return nil
	}
	return s.flushAudits(ctx, entries)
}

func deniedAudits(entries []domain.Audit) []domain.Audit {
	denied := make([]domain.Audit, 0, len(entries))
	for _, entry := range entries {
		if !entry.Allowed {
			denied = append(denied, entry)
		}
	}
	return denied
}

// ReadAudits returns entries newer than cutoff, newest first, optionally
// scoped to an organization.
func (s *Store) ReadAudits(ctx context.Context, cutoff time.Time, organization string, limit int) ([]domain.Audit, error) {
	return s.ReadAuditSnapshot(ctx, cutoff, now(), organization, limit)
}

// ReadAuditSnapshot applies the time window before limiting the result so newer
// records cannot displace rows from a previous snapshot.
func (s *Store) ReadAuditSnapshot(ctx context.Context, cutoff, asOf time.Time, organization string, limit int) ([]domain.Audit, error) {
	return s.FilterAudits(AuditFilter{}).ReadAuditSnapshot(ctx, cutoff, asOf, organization, limit)
}

type AuditFilter struct {
	Actor, Resource, Action, Organization, RequestID, Decision string
	From, To                                                   time.Time
	Sensitive                                                  bool
}
type auditReader struct {
	store  *Store
	filter AuditFilter
}

func (s *Store) FilterAudits(filter AuditFilter) auditReader { return auditReader{s, filter} }

func (reader auditReader) ReadAuditSnapshot(ctx context.Context, cutoff, asOf time.Time, organization string, limit int) ([]domain.Audit, error) {
	f := reader.filter
	if f.From.After(cutoff) {
		cutoff = f.From
	}
	if !f.To.IsZero() && f.To.Before(asOf) {
		asOf = f.To
	}
	var rows []models.Audit
	query := reader.store.orm.NewSelect().Model(&rows).
		Where("time BETWEEN ? AND ?", cutoff, asOf).
		OrderExpr("time DESC, id DESC").
		Limit(int64(limit))
	if organization != "" {
		query = query.Where("organization_id = ?", organization)
	}
	if f.Actor != "" {
		query = query.Where("actor = ?", f.Actor)
	}
	if f.Organization != "" {
		query = query.Where("organization_id = ?", f.Organization)
	}
	if f.Action != "" {
		query = query.Where("action = ?", f.Action)
	}
	if f.Resource != "" {
		query = query.Where("resource = ?", f.Resource)
	}
	if f.RequestID != "" {
		query = query.Where("request_id = ?", f.RequestID)
	}
	if f.Decision != "" {
		query = query.Where("allowed = ?", f.Decision == "allow")
	}
	if f.Sensitive {
		query = query.Where("action IN ('system.role.grant','system.role.revoke','system.user.update','apiKey.revoke','organization.limits.update','workspace.transfer.execute','directory.mapping.bind','iam.grant','iam.revoke')")
	}
	if err := query.Scan(ctx); err != nil {
		return nil, err
	}
	out := make([]domain.Audit, 0, len(rows))
	for _, r := range rows {
		out = append(out, domain.Audit{
			ID:           r.ID,
			Time:         r.Time,
			Actor:        r.Actor,
			Credential:   r.Credential,
			KeyID:        r.KeyID,
			Action:       r.Action,
			Resource:     r.Resource,
			Organization: r.OrganizationID,
			Allowed:      r.Allowed,
			RequestID:    r.RequestID,
			Revision:     r.Revision,
		})
	}
	return out, nil
}

// deleteAuditsBefore drops entries older than the retention window.
func (s *Store) DeleteAuditsBefore(ctx context.Context, cutoff time.Time) error {
	_, err := s.orm.NewDelete().Model((*models.Audit)(nil)).Where("time < ?", cutoff).Exec(ctx)
	return err
}
