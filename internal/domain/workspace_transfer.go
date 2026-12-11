package domain

import "time"

type WorkspaceTransfer struct {
	ID                string    `json:"transfer_id"`
	WorkspaceID       string    `json:"workspace_id"`
	SourceOrgID       string    `json:"source_organization_id"`
	TargetOrgID       string    `json:"target_organization_id"`
	WorkspaceRevision int       `json:"workspace_revision"`
	SourceRevision    int       `json:"source_revision"`
	TargetRevision    int       `json:"target_revision"`
	SourceApprover    string    `json:"source_approver,omitempty"`
	TargetApprover    string    `json:"target_approver,omitempty"`
	Status            string    `json:"status"`
	Revision          int       `json:"revision"`
	Digest            string    `json:"plan_digest"`
	ExpiresAt         time.Time `json:"expires_at"`
}
