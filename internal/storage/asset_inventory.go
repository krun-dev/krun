package storage

import (
	"context"
	"fmt"
	"strings"

	"github.com/krun-dev/krun/internal/storage/models"
	"github.com/uptrace/bun"
)

func validAssetInventoryPrefix(key string) bool {
	if key == "" || strings.Contains(key, "\\") || strings.IndexFunc(key, func(r rune) bool { return r < 32 || r == 127 }) >= 0 {
		return false
	}
	parts := strings.Split(key, "/")
	if len(parts) != 5 || parts[4] != "" {
		return false
	}
	if parts[0] != "pub" && parts[0] != "int" {
		return false
	}
	for _, seg := range parts[1:3] {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	digest := parts[3]
	if len(digest) != 64 {
		return false
	}
	for i := 0; i < len(digest); i++ {
		c := digest[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func (s *Store) RegisterAssetObjects(ctx context.Context, artifact string, keys []string) error {
	if len(keys) == 0 {
		return nil
	}
	rows := make([]models.AssetObject, 0, len(keys))
	for _, key := range keys {
		if !validAssetInventoryPrefix(key) {
			return fmt.Errorf("invalid asset inventory prefix %q for artifact %s", key, artifact)
		}
		rows = append(rows, models.AssetObject{ObjectKey: key, ArtifactID: artifact})
	}
	var returned []models.AssetObject
	err := s.orm.NewInsert().Model(&rows).
		On("CONFLICT (object_key) DO UPDATE").
		Set("artifact_id = worker_asset_objects.artifact_id").
		Returning("object_key, artifact_id").
		Scan(ctx, &returned)
	if err != nil {
		return err
	}
	for _, row := range returned {
		if row.ArtifactID != artifact {
			return fmt.Errorf("asset inventory prefix %q already owned by artifact %s (expected %s)", row.ObjectKey, row.ArtifactID, artifact)
		}
	}
	return nil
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
