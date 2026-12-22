package storage

import (
	"context"

	"github.com/krun-dev/krun/internal/storage/models"
	"github.com/uptrace/bun"
)

func (s *Store) RegisterAssetObjects(ctx context.Context, artifact string, keys []string) error {
	if len(keys) == 0 {
		return nil
	}
	rows := make([]models.AssetObject, 0, len(keys))
	for _, key := range keys {
		rows = append(rows, models.AssetObject{ObjectKey: key, ArtifactID: artifact})
	}
	_, err := s.orm.NewInsert().Model(&rows).
		On("CONFLICT (object_key) DO NOTHING").
		Returning("NULL").
		Exec(ctx)
	return err
}

func (s *Store) ArtifactAssetObjects(ctx context.Context, artifact string, limit int) ([]string, error) {
	keys := []string{}
	err := s.orm.NewSelect().Model((*models.AssetObject)(nil)).
		Column("object_key").
		Where("artifact_id = ?", artifact).
		Order("object_key ASC").
		Limit(int64(limit)).
		Scan(ctx, &keys)
	return keys, err
}

func (s *Store) DeleteArtifactAssetObjects(ctx context.Context, artifact string, keys []string) error {
	if len(keys) == 0 {
		return nil
	}
	_, err := s.orm.NewDelete().Model((*models.AssetObject)(nil)).
		Where("artifact_id = ?", artifact).
		Where("object_key IN (?)", bun.In(keys)).
		Exec(ctx)
	return err
}

func (s *Store) ReleaseArtifactGCClaim(ctx context.Context, artifact, replica string) error {
	_, err := s.orm.NewUpdate().Model((*models.Artifact)(nil)).
		Set("gc_claimed_at = NULL").
		Where("artifact_id = ?", artifact).
		Where("state = 'deleting'").
		Where("gc_claimed_by = ?", replica).
		Exec(ctx)
	return err
}
