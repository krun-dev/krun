package cfcompat

import (
	"net/http"
	"time"

	"github.com/krun-dev/krun/internal/audit"
	"github.com/krun-dev/krun/internal/authorization"
	"github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/iam"
)

type cfOrganization struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func (s *Server) cfOrganizations(st *domain.State, p authorization.Principal, r *http.Request) (any, int, error) {
	if r.PathValue("org") != "" {
		t, err := s.OrgTarget(st, r)
		if err != nil {
			return nil, 0, err
		}
		if err := s.Require(st, p, r, t.Kind+".read", t); err != nil {
			return nil, 0, domain.NotFound()
		}
		org := st.Organizations[t.Organization]
		value := cfOrganization{org.ID, org.Name}
		if t.Kind == "workspace" {
			return []cfOrganization{value}, 200, nil
		}
		return value, 200, nil
	}
	orgs, err := s.IAM().Organizations(st, p)
	if err != nil {
		return nil, 0, err
	}
	out := make([]cfOrganization, 0, len(orgs))
	for _, org := range orgs {
		out = append(out, cfOrganization{org.ID, org.Name})
	}
	return out, 200, nil
}

func (s *Server) cfMoveAccount(st *domain.State, p authorization.Principal, r *http.Request) (any, int, error) {
	if p.OAuthActions != nil {
		return nil, 0, domain.Forbidden()
	}
	t, err := s.OrgTarget(st, r)
	if err != nil {
		return nil, 0, err
	}
	if t.Kind != "workspace" {
		return nil, 0, domain.NotFound()
	}
	var input struct {
		Destination string `json:"destination_organization_id"`
	}
	if err := s.body(r, &input); err != nil {
		return nil, 0, err
	}
	if input.Destination == "" {
		return nil, 0, domain.Invalid("INVALID_REQUEST", "destination_organization_id is required")
	}
	if !iam.CanTransferSide(st, p.User, t.Organization) && !iam.CanTransferSide(st, p.User, input.Destination) {
		return nil, 0, domain.NotFound()
	}
	currentTime := time.Now().UTC()
	var match domain.WorkspaceTransfer
	for _, plan := range st.WorkspaceTransfers {
		if plan.WorkspaceID != t.ID || plan.TargetOrgID != input.Destination {
			continue
		}
		active := plan.Status == "planned" && plan.SourceOrgID == t.Organization &&
			currentTime.Before(plan.ExpiresAt) && plan.SourceApprover != "" && plan.TargetApprover != ""
		retry := plan.Status == "succeeded" && plan.TargetOrgID == t.Organization
		if !active && !retry {
			continue
		}
		if match.ID == "" || plan.ExpiresAt.After(match.ExpiresAt) {
			match = plan
		}
	}
	if match.ID == "" {
		return nil, 0, domain.Conflict("WORKSPACE_TRANSFER_APPROVAL_REQUIRED", "Approve the Workspace transfer in both organizations first")
	}
	out, err := s.IAM().ConfirmWorkspaceTransfer(st, p.User, match.ID, iam.TransferConfirmation{
		Digest: match.Digest, Revision: match.Revision,
	}, true, currentTime)
	if err != nil {
		return nil, 0, err
	}
	if match.Status != out.Status {
		audit.Record(st, p, r.Header.Get("X-Krun-Request-ID"), "workspace.transfer.execute", out.WorkspaceID, true)
	}
	return map[string]string{"account_id": out.WorkspaceID, "source_organization_id": out.SourceOrgID, "destination_organization_id": out.TargetOrgID}, 200, nil
}
