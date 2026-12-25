package storage

import (
	"context"
	"database/sql"
	"errors"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/securetoken"
	"github.com/krun-dev/krun/internal/storage/models"
)

func (s *Store) InsertWorkerAssetSession(ctx context.Context, session domain.WorkerAssetSession) error {
	tx, err := s.beginORMTransaction(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err = guardWorkspaceWrite(ctx, tx); err != nil {
		return err
	}
	row := models.AssetSession{
		SessionID:      session.ID,
		OrgID:          session.Organization,
		WorkerID:       session.Worker,
		UploadHash:     session.UploadHash,
		CompletionHash: session.CompletionHash,
		CreatedAt:      session.Created,
		ExpiresAt:      session.Expires,
	}
	if securetoken.IsID(session.Organization, "ws") {
		var revision int
		if err = tx.QueryRow(ctx, `SELECT ownership_revision FROM krun_workspaces WHERE workspace_id=$1 FOR SHARE`, session.Organization).Scan(&revision); err != nil {
			return err
		}
		row.UploadHash = assetOwnershipDigest(row.UploadHash, revision)
		row.CompletionHash = assetOwnershipDigest(row.CompletionHash, revision)
	}
	if _, err = tx.orm.NewInsert().Model(&row).Returning("NULL").Exec(ctx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Store) WorkerAssetSession(ctx context.Context, org, hash string, completion bool) (domain.WorkerAssetSession, error) {
	column := "upload_hash"
	if completion {
		column = "completion_hash"
	}
	invalidToken := func() error {
		return domain.Problem(401, "ASSET_UPLOAD_EXPIRED", "Asset upload token is invalid or expired")
	}
	if securetoken.IsID(org, "ws") {
		var revision int
		err := s.pool.QueryRow(ctx, `SELECT ownership_revision FROM krun_workspaces WHERE workspace_id=$1`, org).Scan(&revision)
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.WorkerAssetSession{}, invalidToken()
		}
		if err != nil {
			return domain.WorkerAssetSession{}, err
		}
		hash = assetOwnershipDigest(hash, revision)
	}
	var row models.AssetSession
	err := s.orm.NewSelect().Model(&row).Where("org_id = ?", org).Where(column+" = ?", hash).Where("expires_at > now()").Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.WorkerAssetSession{}, invalidToken()
	}
	if err != nil {
		return domain.WorkerAssetSession{}, err
	}
	return domain.WorkerAssetSession{
		ID:             row.SessionID,
		Organization:   row.OrgID,
		Worker:         row.WorkerID,
		UploadHash:     row.UploadHash,
		CompletionHash: row.CompletionHash,
		Created:        row.CreatedAt,
		Expires:        row.ExpiresAt,
	}, nil
}

func assetOwnershipDigest(hash string, ownershipRevision int) string {
	return securetoken.Digest("workspace-asset\x00" + strconv.Itoa(ownershipRevision) + "\x00" + hash)
}
