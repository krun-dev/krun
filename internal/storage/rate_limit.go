package storage

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/krun-dev/krun/internal/storage/models"
)

const rateLimitRetention = 24 * time.Hour

// RateLimitExceeded atomically increments one fixed-window bucket and reports
// whether its limit has been exceeded. Only a digest of key is persisted, so
// client IPs and login identifiers do not become durable metadata.
func (s *Store) RateLimitExceeded(ctx context.Context, scope, key string, window time.Duration, limit int) (bool, error) {
	if scope == "" || key == "" || window <= 0 || limit <= 0 {
		return false, errors.New("invalid rate limit")
	}
	row := models.RateLimit{
		Scope:       scope,
		KeyHash:     digest(key),
		WindowStart: now().UTC().Truncate(window),
		Count:       1,
	}
	var count int
	err := s.orm.NewInsert().Model(&row).
		On("CONFLICT (scope, key_hash, window_start) DO UPDATE").
		Set("count = krun_rate_limits.count + 1").
		Where("krun_rate_limits.count <= ?", limit).
		Returning("count").
		Scan(ctx, &count)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	return count > limit, err
}
