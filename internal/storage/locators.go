package storage

import (
	"context"
	"database/sql"
	"errors"

	"github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/storage/models"
	"github.com/uptrace/bun"
)

func insertLocator(ctx context.Context, message string, query *bun.InsertQuery) error {
	result, err := query.Exec(ctx)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return domain.Conflict("LOCATOR_CONFLICT", message)
	}
	return nil
}

func (s *Store) OrganizationID(ctx context.Context, ref string) (string, error) {
	var id string
	err := s.orm.NewSelect().Model((*models.Organization)(nil)).
		Column("org_id").
		Where("org_id = ? OR (short_name = ? AND short_name <> '')", ref, ref).
		OrderExpr("(org_id = ?) DESC", ref).
		Limit(1).
		Scan(ctx, &id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", domain.NotFound()
	}
	return id, err
}

// ResourceID resolves within the parent scope. Cloudflare accepts script names
// only; native clients can also use the explicit internal ID.
func (s *Store) ResourceID(ctx context.Context, org, kind, ref string, allowID bool) (string, error) {
	return s.ScopedResourceID(ctx, org, "", kind, ref, allowID)
}

func (s *Store) ScopedResourceID(ctx context.Context, org, workspace, kind, ref string, allowID bool) (string, error) {
	var id string
	err := s.orm.NewSelect().Model((*models.Resource)(nil)).
		Column("resource_id").
		Where("org_id = ?", org).
		Where("kind = ?", kind).
		Where("COALESCE(workspace_id, '') = ?", workspace).
		Where("(locator = ? AND locator <> '') OR (? AND resource_id = ?)", ref, allowID, ref).
		OrderExpr("(resource_id = ?) DESC", ref).
		Limit(1).
		Scan(ctx, &id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", domain.NotFound()
	}
	return id, err
}

func (s *Store) WorkspaceOrganization(ctx context.Context, id string) (string, error) {
	var org string
	err := s.orm.NewSelect().Model((*models.Workspace)(nil)).
		Column("org_id").
		Where("workspace_id = ?", id).
		Scan(ctx, &org)
	if errors.Is(err, sql.ErrNoRows) {
		return "", domain.NotFound()
	}
	return org, err
}

func (s *Store) WorkerAccountID(ctx context.Context, id string) (string, error) {
	var account string
	err := s.orm.NewSelect().Model((*models.Resource)(nil)).
		ColumnExpr("COALESCE(workspace_id, org_id)").
		Where("resource_id = ?", id).
		Where("kind = 'worker'").
		Scan(ctx, &account)
	if errors.Is(err, sql.ErrNoRows) {
		return "", domain.NotFound()
	}
	return account, err
}

func (s *Store) WorkerOrganization(ctx context.Context, id string) (string, error) {
	var org string
	err := s.orm.NewSelect().Model((*models.Resource)(nil)).
		Column("org_id").
		Where("resource_id = ?", id).
		Where("kind = 'worker'").
		Scan(ctx, &org)
	if errors.Is(err, sql.ErrNoRows) {
		return "", domain.NotFound()
	}
	return org, err
}
