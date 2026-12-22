package storage

import (
	"context"

	"github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/storage/models"
)

// WorkerScripts projects the same Worker identities used by native resource
// routes into the Cloudflare list, with no independent name registry.
func (s *Store) WorkerScripts(ctx context.Context, org, workspace string) ([]domain.Resource, error) {
	var rows []models.Resource
	err := s.orm.NewSelect().Model(&rows).
		Column("resource_id", "locator").
		Where("org_id = ?", org).
		Where("COALESCE(workspace_id, '') = ?", workspace).
		Where("kind = 'worker'").
		Where("locator <> ''").
		Order("locator ASC").
		Limit(200).
		Scan(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]domain.Resource, 0, len(rows))
	for _, row := range rows {
		out = append(out, domain.Resource{
			ID:           row.ResourceID,
			Organization: org,
			Workspace:    workspace,
			Kind:         "worker",
			Locator:      row.Locator,
		})
	}
	return out, nil
}
