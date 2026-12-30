package storage

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/storage/models"
)

func readWorkspaces(results pgx.BatchResults, st *domain.State) error {
	rows, err := results.Query()
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var w domain.Workspace
		if err := rows.Scan(&w.ID, &w.Organization, &w.Name, &w.Revision, &w.OwnershipRevision, &w.Admission.RequireOrgMembership, &w.Admission.DisablePersonalKeys, &w.Admission.DisableMachineKeys); err != nil {
			return err
		}
		st.Workspaces[w.ID] = w
	}
	return rows.Err()
}

func readWorkspaceMembers(results pgx.BatchResults, st *domain.State) error {
	rows, err := results.Query()
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var m domain.WorkspaceMember
		if err := rows.Scan(&m.Workspace, &m.User, &m.Role); err != nil {
			return err
		}
		st.WorkspaceMembers[domain.MemberKey(m.Workspace, m.User)] = m
	}
	return rows.Err()
}

func readWorkspaceInvitations(results pgx.BatchResults, st *domain.State) error {
	rows, err := results.Query()
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var in domain.WorkspaceInvitation
		if err := rows.Scan(&in.ID, &in.Workspace, &in.User, &in.Inviter, &in.Role, &in.Expires); err != nil {
			return err
		}
		st.WorkspaceInvitations[in.ID] = in
	}
	return rows.Err()
}

// Only the failed workspace UPDATE is safe to replay after persistIAM rolls back.
// A client-supplied revision mismatch or a commit error must never trigger replay.
var errWorkspaceCAS = domain.Conflict("REVISION_CONFLICT", "Workspace changed")

// CreateWorker retries only the native catalog operation. Each attempt must
// authorize and create from the new snapshot, with no external side effects.
func (s *Store) CreateWorker(ctx context.Context, create func(*domain.State) error) error {
	const maxAttempts = 5
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := s.Update(ctx, PartitionIAM, func(st *domain.State) error {
			if fence, ok := ctx.Value(workspaceFenceKey{}).(workspaceFence); ok {
				ws, found := st.Workspaces[fence.id]
				if !found || ws.Organization != fence.parent || ws.OwnershipRevision != fence.revision {
					return domain.NotFound()
				}
			}
			return create(st)
		})
		if err != errWorkspaceCAS {
			return err
		}
	}
	return errWorkspaceCAS
}

func writeWorkspaces(ctx context.Context, tx ormTransaction, before, after *domain.State) error {
	for id, w := range after.Workspaces {
		previous, existed := before.Workspaces[id]
		if existed && previous == w {
			continue
		}
		// New grants and catalog writes use the organization policy observed by
		// authorization. Hold a shared row lock through this write only.
		org, ok := after.Organizations[w.Organization]
		if !ok {
			return domain.NotFound()
		}
		if old, ok := before.Organizations[w.Organization]; ok {
			org = old
			if next := after.Organizations[w.Organization]; next.Revision != old.Revision {
				org = next
			}
		}
		var revision int
		err := tx.QueryRow(ctx, `SELECT revision FROM krun_organizations WHERE org_id=$1 FOR SHARE`, org.ID).Scan(&revision)
		if errors.Is(err, pgx.ErrNoRows) || err == nil && revision != org.Revision {
			return domain.Conflict("REVISION_CONFLICT", "Organization policy changed")
		}
		if err != nil {
			return err
		}
		row := models.Workspace{
			WorkspaceID: id, OrgID: w.Organization, Name: w.Name,
			Revision: w.Revision, OwnershipRevision: w.OwnershipRevision,
			RequireOrgMembership: w.Admission.RequireOrgMembership, DisablePersonalKeys: w.Admission.DisablePersonalKeys, DisableMachineKeys: w.Admission.DisableMachineKeys,
		}
		if !existed {
			_, err := tx.orm.NewInsert().Model(&row).Returning("NULL").Exec(ctx)
			if err != nil {
				return err
			}
			continue
		}
		result, err := tx.orm.NewUpdate().Model(&row).
			Column("name", "org_id", "revision", "ownership_revision", "require_org_membership", "disable_personal_keys", "disable_machine_keys").
			WherePK().
			Where("revision = ? AND ownership_revision = ?", previous.Revision, previous.OwnershipRevision).
			Exec(ctx)
		if err != nil {
			return ormCASResult(result, err, "Workspace changed")
		}
		count, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if count != 1 {
			return errWorkspaceCAS
		}
	}
	for id, previous := range before.WorkspaceInvitations {
		if _, exists := after.WorkspaceInvitations[id]; exists {
			continue
		}
		row := models.WorkspaceInvitation{InvitationID: id}
		query := tx.orm.NewDelete().Model(&row).WherePK()
		key := domain.MemberKey(previous.Workspace, previous.User)
		if _, exists := after.WorkspaceMembers[key]; exists {
			query.Where("expires_at > now()")
		}
		if err := ormCAS(ctx, "Workspace invitation changed", query); err != nil {
			return err
		}
	}
	for id, in := range after.WorkspaceInvitations {
		if _, exists := before.WorkspaceInvitations[id]; exists {
			continue
		}
		row := models.WorkspaceInvitation{
			InvitationID: id, WorkspaceID: in.Workspace, UserID: in.User,
			InviterUserID: in.Inviter, Role: in.Role, ExpiresAt: in.Expires,
		}
		if err := ormCAS(ctx, "Workspace invitation changed", tx.orm.NewInsert().Model(&row).
			On("CONFLICT DO NOTHING").Returning("NULL")); err != nil {
			return err
		}
	}
	for key, m := range after.WorkspaceMembers {
		if _, exists := before.WorkspaceMembers[key]; exists {
			continue
		}
		row := models.WorkspaceMember{WorkspaceID: m.Workspace, UserID: m.User, Role: m.Role}
		if err := ormCAS(ctx, "Workspace member changed", tx.orm.NewInsert().Model(&row).
			On("CONFLICT DO NOTHING").Returning("NULL")); err != nil {
			return err
		}
	}
	for key, m := range before.WorkspaceMembers {
		if _, exists := after.WorkspaceMembers[key]; exists {
			continue
		}
		row := models.WorkspaceMember{WorkspaceID: m.Workspace, UserID: m.User}
		if err := ormCAS(ctx, "Workspace member changed", tx.orm.NewDelete().Model(&row).WherePK()); err != nil {
			return err
		}
	}
	return nil
}
