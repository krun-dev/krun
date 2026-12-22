package storage

import (
	"context"
	"database/sql"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/storage/models"
	"github.com/uptrace/bun"
)

type workspaceFenceKey struct{}

type workspaceFence struct {
	id, parent string
	revision   int
}

func (s *Store) writeWorkspaceMetadata(ctx context.Context, write func(bun.IDB) error) error {
	if _, ok := ctx.Value(workspaceFenceKey{}).(workspaceFence); !ok {
		return write(s.orm)
	}
	tx, err := s.beginORMTransaction(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := guardWorkspaceWrite(ctx, tx); err != nil {
		return err
	}
	if err := write(tx.orm); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// WorkspaceWriteContext captures the ownership seen by a management request.
// The Workers transaction validates it immediately before writing durable state.
func (s *Store) WorkspaceWriteContext(ctx context.Context, workspace, parent string) (context.Context, error) {
	if workspace == "" {
		return ctx, nil
	}
	if prior, ok := ctx.Value(workspaceFenceKey{}).(workspaceFence); ok {
		if prior.id != workspace || prior.parent != parent {
			return ctx, domain.NotFound()
		}
		return ctx, nil
	}
	fence := workspaceFence{id: workspace, parent: parent}
	err := s.orm.NewSelect().Model((*models.Workspace)(nil)).
		Column("ownership_revision").
		Where("workspace_id = ?", workspace).
		Where("org_id = ?", parent).
		Scan(ctx, &fence.revision)
	if errors.Is(err, sql.ErrNoRows) {
		return ctx, domain.NotFound()
	}
	if err != nil {
		return ctx, err
	}
	return context.WithValue(ctx, workspaceFenceKey{}, fence), nil
}

type workspaceRowReader interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func guardWorkspaceWrite(ctx context.Context, tx workspaceRowReader) error {
	fence, ok := ctx.Value(workspaceFenceKey{}).(workspaceFence)
	if !ok {
		return nil
	}
	var stillOwned bool
	err := tx.QueryRow(ctx, `SELECT true FROM krun_workspaces
		WHERE workspace_id=$1 AND org_id=$2 AND ownership_revision=$3 FOR SHARE`, fence.id, fence.parent, fence.revision).Scan(&stillOwned)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Conflict("WORKSPACE_OWNERSHIP_CHANGED", "Workspace ownership changed during the request")
	}
	return err
}
