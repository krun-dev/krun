package storage

import (
	"context"

	"github.com/jackc/pgx/v5"
)

type UserSearch struct {
	Text, Organization, Workspace string
	Sources                       []string
	AllowExternal                 bool
}

type UserMatch struct {
	ID         string `json:"user_id"`
	Name       string `json:"name"`
	Source     string `json:"source_id"`
	ExternalID string `json:"external_id,omitempty"`
}

// Keep the candidate list bounded. Outside an organization, an inviter
// must already know an exact account identifier or a verified email.
// Never return an OIDC subject, email or authentication metadata.
func (s *Store) SearchUsers(ctx context.Context, q UserSearch) ([]UserMatch, error) {
	const query = `WITH candidates AS (
 SELECT u.user_id,u.name,u.source,u.external_id,
  (u.user_id=$1 OR lower(u.external_id)=lower($1) OR
   (u.email_verified AND lower(u.email)=lower($1))) AS exact_match,
  ($2='' OR EXISTS (SELECT 1 FROM krun_members m WHERE m.org_id=$2 AND m.user_id=u.user_id)
   OR EXISTS (SELECT 1 FROM krun_directory_grants g WHERE g.kind='organization'
     AND g.target_id=$2 AND g.user_id=u.user_id AND g.expires_at>now()
     AND g.role IN ('department_member','department_workspace_creator'))) AS in_scope
 FROM krun_users u
 WHERE u.status='active' AND u.source=ANY($4::text[])
 AND NOT EXISTS (SELECT 1 FROM krun_access_blocks b WHERE b.user_id=u.user_id
   AND ((b.kind='organization' AND b.target_id=$2) OR (b.kind='workspace' AND b.target_id=$3)))
)
SELECT user_id,name,source,external_id FROM candidates
WHERE (in_scope AND (exact_match OR strpos(lower(name),lower($1))>0
 OR strpos(lower(external_id),lower($1))>0 OR strpos(user_id,$1)=1))
 OR ($5 AND exact_match)
ORDER BY (user_id=$1) DESC,exact_match DESC,in_scope DESC,lower(name),user_id
LIMIT 10`
	rows, err := s.pool.Query(ctx, query, q.Text, q.Organization, q.Workspace, q.Sources, q.AllowExternal)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[UserMatch])
}
