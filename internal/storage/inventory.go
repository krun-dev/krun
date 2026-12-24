package storage

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/krun-dev/krun/internal/domain"
)

// CreationCursor identifies the last row in creation time DESC, ID ASC order.
// For a legacy ID-only cursor, the query looks up the timestamp in its own scope.
type CreationCursor struct {
	Created *time.Time
	ID      string
}

type InventoryResource struct {
	Created          time.Time `json:"created_at"`
	ID               string    `json:"id"`
	Name             string    `json:"name"`
	Organization     string    `json:"organization_id"`
	OrganizationName string    `json:"organization_name"`
	Workspace        string    `json:"workspace_id,omitempty"`
	WorkspaceName    string    `json:"workspace_name,omitempty"`
	Version          string    `json:"version,omitempty"`
	Pool             string    `json:"pool,omitempty"`
	Bindings         string    `json:"bindings,omitempty"`
	Enabled          *bool     `json:"enabled,omitempty"`
}

type InventoryKey struct {
	domain.APIKey
	OrganizationName string `json:"organization_name,omitempty"`
}

const workerInventory = `
	SELECT r.resource_id AS id, r.created_at, r.name, r.org_id, o.name AS organization_name, e.enabled,e.confirmed_version_id AS version,
 (SELECT string_agg(DISTINCT p.pool_id,', ') FROM krun_worker_placements p WHERE p.worker_id=r.resource_id AND p.role='primary') AS pool,
 (SELECT string_agg(DISTINCT h.host,', ') FROM krun_worker_hostname_routes h WHERE h.worker_id=r.resource_id AND h.enabled) AS bindings, o.short_name, r.locator,
	       coalesce(w.workspace_id, '') AS workspace_id, coalesce(w.name, '') AS workspace_name
	FROM krun_resources r
	JOIN krun_organizations o ON o.org_id = r.org_id
	LEFT JOIN krun_workspaces w ON w.workspace_id = r.workspace_id
	LEFT JOIN krun_worker_environments e ON e.worker_id=r.resource_id AND e.env_name='production'
 WHERE r.kind = 'worker'
`

const bucketInventory = `
	SELECT b.bucket_id AS id, b.created_at, b.name, o.org_id, o.name AS organization_name, b.enabled, '' AS version,'' AS pool,
 (SELECT string_agg(DISTINCT e.worker_id,', ') FROM krun_worker_environments e WHERE EXISTS(
 SELECT 1 FROM jsonb_each_text(e.r2_bindings) bnd WHERE bnd.value=b.bucket_id)) AS bindings, o.short_name, '' AS locator,
	       coalesce(w.workspace_id, '') AS workspace_id, coalesce(w.name, '') AS workspace_name
	FROM krun_worker_buckets b
	LEFT JOIN krun_workspaces w ON w.workspace_id = b.org_id
	JOIN krun_organizations o ON o.org_id = coalesce(w.org_id, b.org_id)
`

func (s *Store) ListWorkerInventory(ctx context.Context, after CreationCursor, search string, limit int) ([]InventoryResource, error) {
	return s.listResourceInventory(ctx, workerInventory, after, search, limit)
}

func (s *Store) ListBucketInventory(ctx context.Context, after CreationCursor, search string, limit int) ([]InventoryResource, error) {
	return s.listResourceInventory(ctx, bucketInventory, after, search, limit)
}

func (s *Store) listResourceInventory(ctx context.Context, projection string, after CreationCursor, search string, limit int) ([]InventoryResource, error) {
	rows, err := s.pool.Query(ctx, `
		WITH inventory AS NOT MATERIALIZED (`+projection+`),
		cursor AS (SELECT coalesce($4::timestamptz, (SELECT created_at FROM inventory WHERE id=$1)) AS stamp)
		SELECT id, created_at, name, org_id, organization_name, workspace_id, workspace_name,
		       enabled, coalesce(version,''), coalesce(pool,''), coalesce(bindings,'')
		FROM inventory CROSS JOIN cursor
		WHERE ($1 = '' OR created_at < stamp OR (created_at = stamp AND id COLLATE "C" > $1))
		  AND ($2 = '' OR strpos(lower(concat_ws(' ', id, name, org_id, organization_name, workspace_name, workspace_id, short_name, locator,bindings,pool,version)), lower($2)) > 0)
		ORDER BY created_at DESC, id COLLATE "C"
		LIMIT $3
	`, after.ID, search, limit, after.Created)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (InventoryResource, error) {
		var item InventoryResource
		err := row.Scan(
			&item.ID, &item.Created, &item.Name, &item.Organization, &item.OrganizationName,
			&item.Workspace, &item.WorkspaceName, &item.Enabled, &item.Version, &item.Pool, &item.Bindings,
		)
		return item, err
	})
}

// ListKeyInventory projects API key metadata without reading authentication hashes.
func (s *Store) ListKeyInventory(ctx context.Context, after CreationCursor, search, status string, limit int) ([]InventoryKey, error) {
	rows, err := s.pool.Query(ctx, `
		WITH cursor AS (SELECT coalesce($5::timestamptz, (SELECT created_at FROM krun_api_keys WHERE key_id=$1)) AS stamp)
		SELECT k.key_id, k.created_at, k.owner_user_id, coalesce(w.org_id, k.org_id), k.workspace_id, k.scope_kind, k.name, k.prefix, k.policy,
		       k.expires_at, k.revoked, k.revision, coalesce(o.name, '')
		FROM krun_api_keys k
		LEFT JOIN krun_workspaces w ON k.scope_kind = 'workspace' AND w.workspace_id = k.workspace_id
		LEFT JOIN krun_organizations o ON o.org_id = coalesce(w.org_id, k.org_id)
		CROSS JOIN cursor
		WHERE ($1 = '' OR k.created_at < stamp OR (k.created_at = stamp AND k.key_id COLLATE "C" > $1))
		  AND ($2 = '' OR strpos(lower(concat_ws(' ', k.key_id, k.name, k.prefix, k.owner_user_id,
		      coalesce(w.org_id, k.org_id), o.name, o.short_name, k.workspace_id, w.name)), lower($2)) > 0)
		  AND ($3 = 'all'
		    OR ($3 = 'revoked' AND k.revoked)
		    OR ($3 = 'expired' AND NOT k.revoked AND k.expires_at <= now())
		    OR ($3 = 'active' AND NOT k.revoked AND (k.expires_at IS NULL OR k.expires_at > now())))
		ORDER BY k.created_at DESC, k.key_id COLLATE "C"
		LIMIT $4
	`, after.ID, search, status, limit, after.Created)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (InventoryKey, error) {
		var key InventoryKey
		err := row.Scan(
			&key.ID, &key.Created, &key.Owner, &key.Organization, &key.Workspace, &key.ScopeKind, &key.Name, &key.Prefix,
			&key.Policy, &key.Expires, &key.Revoked, &key.Revision, &key.OrganizationName,
		)
		return key, err
	})
}
