package storage

import (
	"strings"
	"testing"
	"time"

	"github.com/krun-dev/krun/internal/storage/models"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
)

func TestORMGeneratedSQLShapes(t *testing.T) {
	db := bun.NewDB(nil, pgdialect.New())
	nowTime := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)

	tests := []struct {
		name     string
		sql      string
		contains []string
	}{
		{
			name: "rate limit upsert",
			sql: db.NewInsert().Model(&models.RateLimit{
				Scope:       "login",
				KeyHash:     "abc",
				WindowStart: nowTime,
				Count:       1,
			}).
				On("CONFLICT (scope, key_hash, window_start) DO UPDATE").
				Set("count = krun_rate_limits.count + 1").
				Where("krun_rate_limits.count <= ?", 10).
				Returning("count").
				String(),
			contains: []string{
				`INSERT INTO "krun_rate_limits"`,
				`ON CONFLICT (scope, key_hash, window_start) DO UPDATE`,
				`SET count = krun_rate_limits.count + 1`,
				`WHERE (krun_rate_limits.count <= 10)`,
				`RETURNING count`,
			},
		},
		{
			name: "application hostname options",
			sql: db.NewSelect().Model((*models.Hostname)(nil)).
				Column("host", "revision").
				Where("org_id = ?", "org-1").
				Where("domain_type = 'application'").
				Where("NOT retired").
				Where("suffix_id IN (?)", bun.In([]string{"s1", "s2"})).
				Order("host ASC").
				String(),
			contains: []string{
				`FROM "krun_worker_hostnames"`,
				`suffix_id IN ('s1', 's2')`,
				`ORDER BY "host" ASC`,
			},
		},
		{
			name: "api key credential lookup",
			sql: db.NewSelect().
				TableExpr("krun_api_key_credentials AS c").
				Join("JOIN krun_api_keys AS k USING (key_id)").
				ColumnExpr("k.key_id, k.revision").
				Where("c.hash = ?", "hash-1").
				Where("(c.expires_at IS NULL OR c.expires_at > now())").
				OrderExpr("c.expires_at NULLS FIRST, c.key_id").
				Limit(1).
				String(),
			contains: []string{
				`SELECT k.key_id, k.revision FROM krun_api_key_credentials AS c`,
				`JOIN krun_api_keys AS k USING (key_id)`,
				`ORDER BY c.expires_at NULLS FIRST, c.key_id LIMIT 1`,
			},
		},
		{
			name: "scoped resource id lookup",
			sql: db.NewSelect().Model((*models.Resource)(nil)).
				Column("resource_id").
				Where("org_id = ?", "org-1").
				Where("kind = ?", "worker").
				Where("COALESCE(workspace_id, '') = ?", "ws-1").
				Where("(locator = ? AND locator <> '') OR (? AND resource_id = ?)", "my-worker", true, "my-worker").
				OrderExpr("(resource_id = ?) DESC", "my-worker").
				Limit(1).
				String(),
			contains: []string{
				`FROM "krun_resources"`,
				`COALESCE(workspace_id, '') = 'ws-1'`,
				`ORDER BY (resource_id = 'my-worker') DESC LIMIT 1`,
			},
		},
		{
			name: "consume login state",
			sql: db.NewUpdate().Model((*models.AuthState)(nil)).
				Set("consumed = TRUE").
				Where("state_hash = ?", "h").
				Where("kind = 'login'").
				Where("consumed = FALSE").
				String(),
			contains: []string{
				`UPDATE "krun_auth_states"`,
				`SET consumed = TRUE`,
				`state_hash = 'h'`,
			},
		},
		{
			name: "open runtime session upsert",
			sql: db.NewInsert().Model(&models.RuntimeSession{
				PodUID:      "pod-1",
				Pool:        "default",
				ConfigEpoch: "e1",
				SessionID:   "s1",
			}).
				Column("pod_uid", "pool", "config_epoch", "session_id").
				On("CONFLICT (pod_uid) DO UPDATE").
				Set("pool = EXCLUDED.pool").
				Set("updated_at = now()").
				Returning("NULL").
				String(),
			contains: []string{
				`INSERT INTO "worker_runtime_sessions"`,
				`("pod_uid", "pool", "config_epoch", "session_id")`,
				`ON CONFLICT (pod_uid) DO UPDATE`,
			},
		},
		{
			name: "issue worker source upload",
			sql: db.NewInsert().Model(&models.SourceUpload{
				ObjectKey: "k1",
				OrgID:     "org-1",
				State:     "issued",
				CreatedAt: nowTime,
			}).
				Column("object_key", "org_id", "state", "created_at").
				On("CONFLICT (object_key) DO NOTHING").
				Returning("NULL").
				String(),
			contains: []string{
				`INSERT INTO "krun_worker_source_uploads"`,
				`("object_key", "org_id", "state", "created_at")`,
				`ON CONFLICT (object_key) DO NOTHING`,
			},
		},
		{
			name: "claim operation returning",
			sql: db.NewUpdate().Model((*models.Operation)(nil)).
				Set("state = 'validating'").
				Set("claimed_by = ?", "rep-1").
				Where("operation_id = ?", "op-1").
				Returning("claim_generation, started_at").
				String(),
			contains: []string{
				`UPDATE "krun_worker_operations"`,
				`SET state = 'validating', claimed_by = 'rep-1'`,
				`RETURNING claim_generation, started_at`,
			},
		},
		{
			name: "delete artifact asset objects",
			sql: db.NewDelete().Model((*models.AssetObject)(nil)).
				Where("artifact_id = ?", "art-1").
				Where("object_key IN (?)", bun.In([]string{"a", "b"})).
				String(),
			contains: []string{
				`DELETE FROM "worker_asset_objects"`,
				`object_key IN ('a', 'b')`,
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			for _, want := range tc.contains {
				if !strings.Contains(tc.sql, want) {
					t.Errorf("generated SQL missing %q:\n%s", want, tc.sql)
				}
			}
		})
	}
}
