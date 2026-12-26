package control

import (
	"net/http"

	"github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/iam"
)

func (s *Server) workspaceTransferRoutes(m *recordingMux) {
	none := m.scoped(scopeNone)
	const base = "/api/v1/workspace-transfers"
	none.HandleFunc("POST "+base, s.protected(true, s.planWorkspaceTransfer))
	none.HandleFunc("GET "+base+"/{transfer}", s.protected(true, s.getWorkspaceTransfer))
	none.HandleFunc("POST "+base+"/{transfer}/approvals", s.protected(true, s.approveWorkspaceTransfer))
	none.HandleFunc("POST "+base+"/{transfer}/execute", s.protected(true, s.executeWorkspaceTransfer))
}

func (s *Server) workspaceTransferView(st *State, r *http.Request, t domain.WorkspaceTransfer, status int) (any, int, error) {
	blockers, err := s.Store.WorkspaceRuntimeBlockers(r.Context(), t.WorkspaceID)
	if err != nil {
		return nil, 0, err
	}
	return struct {
		domain.WorkspaceTransfer
		Blockers     []string `json:"blockers"`
		PolicyChange bool     `json:"allowed_sources_may_change"`
		RevokeKeys   bool     `json:"revoke_workspace_keys"`
	}{t, append(iam.TransferBlockers(st, t.WorkspaceID), blockers...), true, true}, status, nil
}

func (s *Server) planWorkspaceTransfer(st *State, p Principal, r *http.Request) (any, int, error) {
	var in iam.TransferInput
	if err := body(r, &in); err != nil {
		return nil, 0, err
	}
	t, err := s.iam().PlanWorkspaceTransfer(st, p.User, in, now())
	if err != nil {
		return nil, 0, err
	}
	s.audit(st, p, r, "workspace.transfer.plan", t.WorkspaceID, true)
	return s.workspaceTransferView(st, r, t, 201)
}

func (s *Server) getWorkspaceTransfer(st *State, p Principal, r *http.Request) (any, int, error) {
	t, ok := st.WorkspaceTransfers[r.PathValue("transfer")]
	if !ok || (!iam.CanTransferSide(st, p.User, t.SourceOrgID) && !iam.CanTransferSide(st, p.User, t.TargetOrgID)) {
		return nil, 0, notFound()
	}
	return s.workspaceTransferView(st, r, t, 200)
}

func (s *Server) approveWorkspaceTransfer(st *State, p Principal, r *http.Request) (any, int, error) {
	return s.confirmWorkspaceTransfer(st, p, r, false)
}
func (s *Server) executeWorkspaceTransfer(st *State, p Principal, r *http.Request) (any, int, error) {
	return s.confirmWorkspaceTransfer(st, p, r, true)
}
func (s *Server) confirmWorkspaceTransfer(st *State, p Principal, r *http.Request, execute bool) (any, int, error) {
	var in iam.TransferConfirmation
	if err := body(r, &in); err != nil {
		return nil, 0, err
	}
	t, err := s.iam().ConfirmWorkspaceTransfer(st, p.User, r.PathValue("transfer"), in, execute, now())
	if err != nil {
		return nil, 0, err
	}
	action := "workspace.transfer.approve"
	if execute {
		action = "workspace.transfer.execute"
	}
	s.audit(st, p, r, action, t.WorkspaceID, true)
	return s.workspaceTransferView(st, r, t, 200)
}
