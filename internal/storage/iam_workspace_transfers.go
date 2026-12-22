package storage

import (
	"context"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/storage/models"
)

func (s *Store) WorkspaceRuntimeBlockers(ctx context.Context, id string) ([]string, error) {
	return workspaceRuntimeBlockers(ctx, s.pool, id)
}

func workspaceRuntimeBlockers(ctx context.Context, db workspaceRowReader, id string) ([]string, error) {
	var builds, releases, repository bool
	// Once committed, a release only has to converge on the serving pools.
	// Its immutable version and runtime namespace survive an ownership change.
	err := db.QueryRow(ctx, `WITH workers AS (
		SELECT resource_id FROM krun_resources WHERE workspace_id=$1 AND kind='worker'
	)
	SELECT EXISTS(SELECT 1 FROM krun_worker_builds WHERE worker_id IN (SELECT resource_id FROM workers) AND state IN ('queued','fetching','building')),
		EXISTS(SELECT 1 FROM krun_worker_operations WHERE worker_id IN (SELECT resource_id FROM workers) AND state IN ('queued','validating','committing')),
		EXISTS(SELECT 1 FROM krun_workers WHERE worker_id IN (SELECT resource_id FROM workers) AND repository IS NOT NULL AND repository <> 'null'::jsonb)`, id).
		Scan(&builds, &releases, &repository)
	if err != nil {
		return nil, err
	}
	blockers := []string{}
	if builds {
		blockers = append(blockers, "WORKER_BUILD_IN_PROGRESS")
	}
	if releases {
		blockers = append(blockers, "WORKER_RELEASE_IN_PROGRESS")
	}
	if repository {
		blockers = append(blockers, "WORKER_REPOSITORY_AUTHORIZATION_ATTACHED")
	}
	return blockers, nil
}

func readWorkspaceTransfers(results pgx.BatchResults, st *domain.State) error {
	rows, err := results.Query()
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var t domain.WorkspaceTransfer
		if err := rows.Scan(&t.ID, &t.WorkspaceID, &t.SourceOrgID, &t.TargetOrgID, &t.WorkspaceRevision, &t.SourceRevision, &t.TargetRevision, &t.SourceApprover, &t.TargetApprover, &t.Status, &t.Revision, &t.Digest, &t.ExpiresAt); err != nil {
			return err
		}
		st.WorkspaceTransfers[t.ID] = t
	}
	return rows.Err()
}

func writeWorkspaceTransfers(ctx context.Context, tx ormTransaction, before, after *domain.State) error {
	for id, t := range after.WorkspaceTransfers {
		prior, exists := before.WorkspaceTransfers[id]
		if exists && prior == t {
			continue
		}
		row := models.WorkspaceTransfer{TransferID: id, WorkspaceID: t.WorkspaceID, SourceOrgID: t.SourceOrgID, TargetOrgID: t.TargetOrgID, WorkspaceRevision: t.WorkspaceRevision, SourceRevision: t.SourceRevision, TargetRevision: t.TargetRevision, SourceApprover: t.SourceApprover, TargetApprover: t.TargetApprover, Status: t.Status, Revision: t.Revision, Digest: t.Digest, ExpiresAt: t.ExpiresAt}
		if !exists {
			if _, err := tx.orm.NewInsert().Model(&row).Returning("NULL").Exec(ctx); err != nil {
				return err
			}
			continue
		}
		if t.Status == "succeeded" {
			// writeWorkspaces already changed the owner inside this transaction.
			// Count moved storage once under the new organization. Worker rows
			// move later and check their admission separately.
			for _, dimension := range []string{"buckets", "artifact_bytes"} {
				if err := checkCapacity(ctx, tx, t.TargetOrgID, dimension, 0); err != nil {
					return err
				}
			}
			// The Workspace CAS above holds the same row that new Worker
			// writes lock. Previously published releases stay in service.
			blockers, err := workspaceRuntimeBlockers(ctx, tx, t.WorkspaceID)
			if err != nil {
				return err
			}
			if len(blockers) > 0 {
				return domain.Conflict("WORKSPACE_TRANSFER_BLOCKED", strings.Join(blockers, ", "))
			}
			for org, expected := range map[string]int{t.SourceOrgID: t.SourceRevision, t.TargetOrgID: t.TargetRevision} {
				var revision int
				err := tx.QueryRow(ctx, `SELECT revision FROM krun_organizations WHERE org_id=$1 FOR SHARE`, org).Scan(&revision)
				if err != nil || revision != expected {
					return domain.Conflict("REVISION_CONFLICT", "Organization policy changed")
				}
			}
		}
		if err := ormCAS(ctx, "Workspace transfer changed", tx.orm.NewUpdate().Model(&row).Column("source_approver", "target_approver", "status", "revision").WherePK().Where("revision = ? AND expires_at > now()", prior.Revision)); err != nil {
			return err
		}
	}
	return nil
}
