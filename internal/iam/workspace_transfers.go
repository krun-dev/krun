package iam

import (
	"encoding/json"
	"time"

	"github.com/krun-dev/krun/internal/authorization"
	"github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/securetoken"
)

type TransferInput struct {
	Workspace string `json:"workspace_id"`
	Source    string `json:"source_organization_id"`
	Target    string `json:"target_organization_id"`
}
type TransferConfirmation struct {
	Side     string `json:"side,omitempty"`
	Digest   string `json:"plan_digest"`
	Revision int    `json:"expected_revision"`
}

func CanTransferSide(st *domain.State, u domain.User, org string) bool {
	return u.Status == "active" && authorization.SourceAllowed(st, u, org) && !authorization.AccessBlocked(st, u.ID, org, "") && authorization.IsAdmin(st, u, org)
}

func (s Service) PlanWorkspaceTransfer(st *domain.State, user domain.User, in TransferInput, now time.Time) (domain.WorkspaceTransfer, error) {
	if !CanTransferSide(st, user, in.Source) && !CanTransferSide(st, user, in.Target) {
		return domain.WorkspaceTransfer{}, domain.NotFound()
	}
	w := st.Workspaces[in.Workspace]
	source, target := st.Organizations[in.Source], st.Organizations[in.Target]
	if w.ID == "" || source.ID == "" || target.ID == "" || w.Organization != source.ID || source.ID == target.ID {
		return domain.WorkspaceTransfer{}, domain.NotFound()
	}
	t := domain.WorkspaceTransfer{ID: securetoken.NewID("wst"), WorkspaceID: w.ID, SourceOrgID: source.ID, TargetOrgID: target.ID, WorkspaceRevision: w.Revision, SourceRevision: source.Revision, TargetRevision: target.Revision, Status: "planned", Revision: 1, ExpiresAt: now.Add(time.Hour).UTC().Truncate(time.Microsecond)}
	plan, _ := json.Marshal(t)
	t.Digest = securetoken.DigestBytes(plan)
	st.WorkspaceTransfers[t.ID] = t
	st.Revision++
	return t, nil
}

func TransferBlockers(st *domain.State, w string) []string {
	blockers := []string{}
	for _, m := range st.DirectoryMappings {
		if m.Kind == "workspace" && m.TargetID == w && m.Active {
			blockers = append(blockers, "DIRECTORY_MAPPING_ACTIVE")
			break
		}
	}
	for _, a := range st.Assignments {
		if a.ScopeKind == "workspace" && a.ScopeID == w {
			blockers = append(blockers, "WORKSPACE_POLICIES_ACTIVE")
			break
		}
	}
	return blockers
}

func (s Service) ConfirmWorkspaceTransfer(st *domain.State, user domain.User, id string, in TransferConfirmation, execute bool, now time.Time) (domain.WorkspaceTransfer, error) {
	t, ok := st.WorkspaceTransfers[id]
	if !ok || (!CanTransferSide(st, user, t.SourceOrgID) && !CanTransferSide(st, user, t.TargetOrgID)) {
		return t, domain.NotFound()
	}
	if execute && t.Status == "succeeded" && t.Digest == in.Digest {
		return t, nil
	}
	w := st.Workspaces[t.WorkspaceID]
	if t.Status != "planned" || !now.Before(t.ExpiresAt) || t.Revision != in.Revision || t.Digest != in.Digest ||
		w.Organization != t.SourceOrgID || w.Revision != t.WorkspaceRevision ||
		st.Organizations[t.SourceOrgID].Revision != t.SourceRevision || st.Organizations[t.TargetOrgID].Revision != t.TargetRevision {
		return t, domain.Conflict("REVISION_CONFLICT", "Workspace transfer must be planned again")
	}
	if !execute {
		switch in.Side {
		case "source":
			if !CanTransferSide(st, user, t.SourceOrgID) {
				return t, domain.Forbidden()
			}
			t.SourceApprover = user.ID
		case "target":
			if !CanTransferSide(st, user, t.TargetOrgID) {
				return t, domain.Forbidden()
			}
			t.TargetApprover = user.ID
		default:
			return t, domain.Invalid("INVALID_REQUEST", "Transfer approval side is required")
		}
	} else {
		for _, side := range []struct{ user, org string }{{t.SourceApprover, t.SourceOrgID}, {t.TargetApprover, t.TargetOrgID}} {
			app := st.Users[side.user]
			if !CanTransferSide(st, app, side.org) || !s.sourceEnabled(app.Source) {
				return t, domain.Forbidden()
			}
		}
		if len(TransferBlockers(st, w.ID)) > 0 {
			return t, domain.Conflict("WORKSPACE_TRANSFER_BLOCKED", "Remove active workspace policies and disable directory mappings before moving it")
		}
		w.Organization = t.TargetOrgID
		w.Revision++
		w.OwnershipRevision++
		st.Workspaces[w.ID] = w
		for id, r := range st.Resources {
			if r.Workspace != w.ID {
				continue
			}
			r.Organization = w.Organization
			r.Revision++
			st.Resources[id] = r
		}
		// A pending invitation was issued under the old parent's rules.
		for id, in := range st.WorkspaceInvitations {
			if in.Workspace == w.ID {
				delete(st.WorkspaceInvitations, id)
			}
		}
		for id, key := range st.Keys {
			if key.ScopeKind == "workspace" && key.Workspace == w.ID && !key.Revoked {
				key.Revoked = true
				key.Revision++
				st.Keys[id] = key
			}
		}
		t.Status = "succeeded"
	}
	t.Revision++
	st.WorkspaceTransfers[id] = t
	st.Revision++
	return t, nil
}
