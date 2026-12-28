package storage

import (
	"context"
	"encoding/json"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/krun-dev/krun/internal/domain"
)

// Each report projects only fields suitable for a platform operator. Never
// return full build records, origin URLs, credentials or arbitrary error text.
const workspaceJoin = ` LEFT JOIN krun_workspaces w ON w.workspace_id=x.org_id
 JOIN krun_organizations o ON o.org_id=coalesce(w.org_id,x.org_id) `
const ownership = `o.org_id AS organization_id,o.name AS organization_name,w.workspace_id,w.name AS workspace_name`

const activitySQL = `SELECT x.id,x.kind,x.state,x.created_at,x.worker_id,r.name AS worker,x.env_name,x.finished_at,
 round(extract(epoch FROM coalesce(x.started_at,x.finished_at,now())-x.created_at)) AS wait_seconds,
 round(extract(epoch FROM coalesce(x.finished_at,now())-x.started_at)) AS seconds,` + ownership + `
 FROM (
 SELECT build_id AS id,'build' AS kind,state,created_at,worker_id,env_name,org_id,started_at,finished_at FROM krun_worker_builds
 UNION ALL SELECT operation_id,kind,state,created_at,worker_id,env_name,org_id,started_at,finished_at FROM krun_worker_operations
 ) x LEFT JOIN krun_resources r ON r.resource_id=x.worker_id ` + workspaceJoin

const usageSQL = `WITH accounts AS (
 SELECT org_id,workspace_id AS account FROM krun_workspaces UNION ALL SELECT org_id,org_id FROM krun_organizations
), builds AS (
 SELECT a.org_id,count(*) FILTER(WHERE b.state NOT IN ('succeeded','failed')) AS active_builds,
 count(*) FILTER(WHERE b.created_at >= $1::timestamptz AND b.created_at < $1::timestamptz+interval '1 month') AS builds,
 sum(extract(epoch FROM b.finished_at-b.started_at)) FILTER(WHERE b.created_at >= $1::timestamptz AND b.created_at < $1::timestamptz+interval '1 month') AS seconds
 FROM krun_worker_builds b JOIN accounts a ON a.account=b.org_id GROUP BY a.org_id
), artifacts AS (
 SELECT a.org_id,sum(size_bytes) AS bytes FROM krun_worker_artifacts b JOIN accounts a ON a.account=b.org_id GROUP BY a.org_id
), buckets AS (
 SELECT a.org_id,count(*) AS buckets FROM krun_worker_buckets b JOIN accounts a ON a.account=b.org_id GROUP BY a.org_id
)
SELECT o.org_id AS id,o.name,o.full_name,o.short_name,o.created_at,
 (SELECT count(*) FROM krun_members m WHERE m.org_id=o.org_id) AS members,
 (SELECT count(*) FROM krun_workspaces w WHERE w.org_id=o.org_id) AS workspaces,
 (SELECT count(*) FROM krun_resources r WHERE r.org_id=o.org_id AND kind='worker') AS workers,
 coalesce(b.buckets,0) AS buckets,coalesce(a.bytes,0) AS artifact_bytes,
 coalesce(d.active_builds,0) AS active_builds,coalesce(d.builds,0) AS builds,round(coalesce(d.seconds,0)) AS seconds,
 coalesce(l.workers,0) AS worker_limit,coalesce(l.buckets,0) AS bucket_limit,
 coalesce(l.active_builds,0) AS build_limit,coalesce(l.artifact_bytes,0) AS byte_limit,coalesce(l.revision,0) AS revision
 FROM krun_organizations o LEFT JOIN krun_platform_limits l USING(org_id)
 LEFT JOIN builds d USING(org_id) LEFT JOIN artifacts a USING(org_id) LEFT JOIN buckets b USING(org_id)`

const riskSQL = `SELECT k.key_id AS id,k.name,k.created_at,k.owner_user_id,k.workspace_id,coalesce(w.org_id,k.org_id) AS organization_id,k.expires_at,
 concat_ws(', ',CASE WHEN k.expires_at IS NULL THEN 'permanent' WHEN k.expires_at<=now()+interval '7 days' THEN 'expiring' END,
 CASE WHEN k.policy @> '{"statements":[{"actions":["*"]}]}' OR k.policy @> '{"statements":[{"resource":{"all_in_system":true}}]}' THEN 'broad' END) AS risk
 FROM krun_api_keys k LEFT JOIN krun_workspaces w USING(workspace_id)
 WHERE NOT k.revoked AND (k.expires_at IS NULL OR k.expires_at>now())`

var platformReports = map[string]string{
	"usage":    usageSQL,
	"activity": activitySQL,
	"risks":    `SELECT * FROM (` + riskSQL + `) keys WHERE risk<>''`,
	"spaces": `SELECT w.workspace_id AS id,w.name,o.org_id AS organization_id,o.name AS organization_name,
 (SELECT count(*) FROM krun_resources r WHERE r.workspace_id=w.workspace_id AND r.kind='worker') AS workers,
 (SELECT count(*) FROM krun_worker_buckets b WHERE b.org_id=w.workspace_id) AS buckets,
 (SELECT count(*) FROM krun_workspace_members m WHERE m.workspace_id=w.workspace_id) AS members,
 (SELECT string_agg(u.name,', ' ORDER BY u.name) FROM krun_workspace_members m JOIN krun_users u USING(user_id) WHERE m.workspace_id=w.workspace_id AND role='workspace_admin') AS admins
 FROM krun_workspaces w JOIN krun_organizations o USING(org_id)`,
	"transfers": `SELECT transfer_id AS id,workspace_id,source_org_id,target_org_id,source_approver,target_approver,status,expires_at FROM krun_workspace_transfers`,
	"domains": `SELECT x.host AS id,x.domain_type,x.suffix_id,x.gateway_managed,t.path,t.match_type,t.enabled,t.worker_id,r.name AS worker,
 e.confirmed_version_id AS version,p.pool_id,x.revision,` + ownership + ` FROM krun_worker_hostnames x
 LEFT JOIN krun_worker_hostname_routes t USING(host)
 LEFT JOIN krun_resources r ON r.resource_id=t.worker_id
 LEFT JOIN krun_worker_environments e ON e.worker_id=t.worker_id AND e.env_name='production'
 LEFT JOIN krun_worker_placements p ON p.worker_id=t.worker_id AND p.role='primary' ` + workspaceJoin + ` WHERE NOT x.retired`,
	"hyperdrive": `SELECT x.config_id AS id,x.name,x.created_at,'***:'||x.port AS endpoint,
 (SELECT string_agg(DISTINCT e.worker_id,', ') FROM krun_worker_environments e
 WHERE EXISTS(SELECT FROM jsonb_each_text(e.hyperdrive_bindings) b WHERE b.value=x.config_id)) AS bindings,` + ownership + `
 FROM krun_worker_hyperdrive_configs x ` + workspaceJoin,
	"instances": `SELECT s.pod_uid AS id,s.pool,s.updated_at,CASE WHEN s.rejected THEN 'rejected'
 WHEN NOT(s.connected AND s.fresh AND s.inventory_complete AND s.updated_at>now()-interval '15 seconds') THEN 'unknown'
 ELSE 'connected' END AS state,
 count(a.resource_id) FILTER(WHERE a.incarnation=g.incarnation AND a.generation>=g.generation) AS applied,
 count(a.resource_id) FILTER(WHERE a.incarnation<>g.incarnation OR a.generation<g.generation) AS lagging
 FROM worker_runtime_sessions s LEFT JOIN worker_runtime_resource_acks a
 ON a.pod_uid=s.pod_uid AND a.session_id=s.session_id AND a.config_epoch=s.config_epoch AND a.pool=s.pool AND a.kind='deployment'
 LEFT JOIN worker_runtime_generations g ON g.resource_id=a.resource_id AND g.kind=a.kind AND g.deleted_at IS NULL GROUP BY s.pod_uid`,
	"cleanup": `SELECT worker_id AS id,org_id AS account,attempts,created_at,next_attempt_at,completed_at,
 CASE WHEN completed_at IS NOT NULL THEN 'completed' WHEN attempts>0 THEN 'retry' ELSE 'pending' END AS state FROM krun_worker_cleanup`,
	"people": `SELECT u.user_id AS id,u.name,u.email,u.status,u.source,coalesce(nullif(u.external_id,''),u.subject) AS external_id,
 (SELECT string_agg(o.name,', ' ORDER BY o.name) FROM krun_members m JOIN krun_organizations o USING(org_id) WHERE m.user_id=u.user_id) AS organizations,
 (SELECT string_agg(w.name||' · '||m.role,', ' ORDER BY w.name) FROM krun_workspace_members m JOIN krun_workspaces w USING(workspace_id) WHERE m.user_id=u.user_id) AS workspaces,
 (SELECT string_agg((CASE WHEN a.role='member' THEN 'resource_editor' ELSE a.role END)||' @ '||a.scope_id,', ' ORDER BY a.scope_id) FROM krun_assignments a WHERE
 (a.subject_kind='user' AND a.subject_id=u.user_id) OR (a.subject_kind='group' AND a.subject_id IN (SELECT group_id FROM krun_group_members WHERE user_id=u.user_id))) AS roles,
 (SELECT count(*) FROM krun_api_keys k WHERE k.owner_user_id=u.user_id AND NOT revoked AND (expires_at IS NULL OR expires_at>now())) AS keys
 FROM krun_users u`,
	"search": `SELECT resource_id AS id,name,kind,org_id AS organization_id,workspace_id,created_at FROM krun_resources WHERE kind='worker'
 UNION ALL SELECT bucket_id,x.name,'bucket',o.org_id,w.workspace_id,x.created_at FROM krun_worker_buckets x ` + workspaceJoin + `
 UNION ALL SELECT config_id,x.name,'hyperdrive',o.org_id,w.workspace_id,x.created_at FROM krun_worker_hyperdrive_configs x ` + workspaceJoin + `
 UNION ALL SELECT host,host,'domain',o.org_id,w.workspace_id,NULL FROM krun_worker_hostnames x ` + workspaceJoin + ` WHERE NOT retired
 UNION ALL SELECT workspace_id,name,'workspace',org_id,workspace_id,NULL FROM krun_workspaces
 UNION ALL SELECT org_id,name||' · '||short_name,'organization',org_id,NULL,created_at FROM krun_organizations
 UNION ALL SELECT user_id,name||' · '||email,'user',NULL,NULL,NULL FROM krun_users
 UNION ALL SELECT key_id,name||' · '||prefix,'key',org_id,workspace_id,created_at FROM krun_api_keys`,
}

type PlatformQuery struct {
	Report, Search, Status, Category string
	From                             *time.Time
	Month                            time.Time
	Limit, Offset                    int
}
type PlatformPage struct {
	Items []json.RawMessage `json:"items"`
	Next  string            `json:"next_after,omitempty"`
}

func (s *Store) PlatformReport(ctx context.Context, q PlatformQuery) (PlatformPage, error) {
	var page PlatformPage
	sql, ok := platformReports[q.Report]
	if !ok {
		return page, domain.NotFound()
	}
	order := "v.id"
	switch q.Report {
	case "activity", "cleanup", "hyperdrive", "risks", "usage":
		order = "v.created_at DESC,v.id"
	case "domains":
		order = "v.id,v.path,v.match_type"
	case "search":
		order = "v.created_at DESC NULLS LAST,v.id,v.kind"
	}
	rows, err := s.pool.Query(ctx, `SELECT to_jsonb(v) FROM (`+sql+`) v
 WHERE $1::timestamptz IS NOT NULL AND ($4='' OR EXISTS (SELECT 1 FROM jsonb_each_text(to_jsonb(v)) fields WHERE strpos(lower(fields.value),lower($4))>0))
 AND ($6::timestamptz IS NULL OR (to_jsonb(v)->>'created_at')::timestamptz >= $6)
 AND ($7='' OR ($7='build' AND to_jsonb(v)->>'kind'='build') OR ($7='release' AND to_jsonb(v)->>'kind'<>'build'))
 AND ($5='' OR coalesce(to_jsonb(v)->>'state',to_jsonb(v)->>'status')=$5)
 ORDER BY `+order+` LIMIT $2 OFFSET $3`, q.Month, q.Limit+1, q.Offset, q.Search, q.Status, q.From, q.Category)
	if err != nil {
		return page, err
	}
	page.Items, err = pgx.CollectRows(rows, pgx.RowTo[json.RawMessage])
	if len(page.Items) > q.Limit {
		page.Items = page.Items[:q.Limit]
		page.Next = strconv.Itoa(q.Offset + q.Limit)
	}
	return page, err
}

func (s *Store) PlatformOverview(ctx context.Context) (json.RawMessage, error) {
	var result json.RawMessage
	err := s.pool.QueryRow(ctx, `SELECT json_build_object(
 'orgs',(SELECT count(*) FROM krun_organizations),
 'users',(SELECT count(*) FROM krun_users),
 'spaces',(SELECT count(*) FROM krun_workspaces),
 'workers',(SELECT count(*) FROM krun_resources WHERE kind='worker'),
 'buckets',(SELECT count(*) FROM krun_worker_buckets),
 'domains',(SELECT count(*) FROM krun_worker_hostnames WHERE NOT retired),
 'hyperdrive',(SELECT count(*) FROM krun_worker_hyperdrive_configs),
 'risks',(SELECT count(*) FROM (`+riskSQL+`) k WHERE risk<>''),
 'queued',(SELECT count(*) FROM krun_worker_builds WHERE state='queued'),
 'failed',(SELECT count(*) FROM krun_worker_builds WHERE state='failed' AND created_at>=now()-interval '24 hours'),
 'retries',(SELECT count(*) FROM krun_worker_cleanup WHERE completed_at IS NULL AND attempts>0),
 'denied',(SELECT count(*) FROM krun_audits WHERE NOT allowed AND time>=now()-interval '24 hours'),
 'builds',(SELECT count(*) FROM krun_worker_builds WHERE created_at>=now()-interval '24 hours'),
 'releases',(SELECT count(*) FROM krun_worker_operations WHERE created_at>=now()-interval '24 hours'),
 'available',(SELECT count(*) FROM krun_worker_operations WHERE state='available' AND created_at>=now()-interval '24 hours')
 )`).Scan(&result)
	return result, err
}
