package control

import (
	"cmp"
	"net/http"
	"slices"

	"github.com/krun-dev/krun/internal/adapters/cfcompat"
	"github.com/krun-dev/krun/internal/authorization"
	"github.com/krun-dev/krun/internal/config"
	"github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/iam"
)

func (s *Server) assignmentList(st *State, p Principal, r *http.Request) (any, int, error) {
	t, e := s.scopeRequire(st, p, r, "read")
	if e != nil {
		return nil, 0, e
	}
	out, err := s.iam().Assignments(st, t)
	if err != nil {
		return nil, 0, err
	}
	return items(out)
}

func (s *Server) assignmentCreate(st *State, p Principal, r *http.Request) (any, int, error) {
	return s.assignmentWrite(st, p, r, false)
}

func (s *Server) assignmentUpdate(st *State, p Principal, r *http.Request) (any, int, error) {
	return s.assignmentWrite(st, p, r, true)
}

func (s *Server) validateZone(in iam.AssignmentInput) error {
	if in.Conditions.ZoneID == "" {
		return nil
	}
	if in.ScopeKind == "workspace" && s.Config.Workers != nil {
		for _, suffix := range s.Config.Workers.Domains {
			if suffix.Allows(config.WorkerDomainApplication) && cfcompat.ZoneID(in.ScopeID, suffix.ID) == in.Conditions.ZoneID {
				return nil
			}
		}
	}
	return domain.Invalid("POLICY_INVALID", "Select an application zone in the specified workspace")
}

func (s *Server) assignmentWrite(st *State, p Principal, r *http.Request, update bool) (any, int, error) {
	t, e := s.scopeRequire(st, p, r, "grant")
	if e != nil {
		return nil, 0, e
	}
	var in iam.AssignmentInput
	if e = body(r, &in); e != nil {
		return nil, 0, e
	}
	if in.Conditions.ZoneID != "" {
		target, err := authorization.ResolveReference(st, in.ScopeKind, in.ScopeID, "global")
		if err != nil || target.Kind != "workspace" || target.Organization != t.ID {
			return nil, 0, domain.Invalid("POLICY_INVALID", "Select an application zone in the specified workspace")
		}
		in.ScopeID = target.ID
	}
	if err := s.validateZone(in); err != nil {
		return nil, 0, err
	}
	out, err := s.iam().WriteAssignment(st, t, r.PathValue("assignment"), in, update)
	return out, 201, err
}

func (s *Server) assignmentDelete(st *State, p Principal, r *http.Request) (any, int, error) {
	t, e := s.scopeRequire(st, p, r, "revoke")
	if e != nil {
		return nil, 0, e
	}
	err := s.iam().DeleteAssignment(st, t, r.PathValue("assignment"))
	return nil, 204, err
}

// Only product roles are delegated through the account endpoint. Workspace
// administrators and organization grants are managed at the parent level.
func (s *Server) workspacePolicies(st *State, p Principal, r *http.Request) (any, int, error) {
	w, err := s.requireWorkspace(st, p, r, "workspace.member.manage")
	if err != nil {
		return nil, 0, err
	}
	org, err := s.orgTarget(st, r)
	if err != nil {
		return nil, 0, err
	}
	switch r.Method {
	case http.MethodGet:
		out := []iam.ListedAssignment{}
		for _, a := range st.Assignments {
			if a.ScopeKind != "workspace" || a.ScopeID != w.ID {
				continue
			}
			item := iam.ListedAssignment{Assignment: a, RevokeBlocked: a.Role == "workspace_admin"}
			if a.SubjectKind == "group" {
				item.SubjectName = st.Groups[a.SubjectID].Name
			} else {
				item.SubjectName = st.Users[a.SubjectID].Name
			}
			out = append(out, item)
		}
		slices.SortFunc(out, func(a, b iam.ListedAssignment) int {
			return cmp.Or(cmp.Compare(a.SubjectKind, b.SubjectKind), cmp.Compare(a.SubjectID, b.SubjectID), cmp.Compare(a.Role, b.Role), cmp.Compare(a.ID, b.ID))
		})
		return items(out)
	case http.MethodPost:
		var in iam.AssignmentInput
		if err := body(r, &in); err != nil {
			return nil, 0, err
		}
		if in.Role == "workspace_admin" || in.ScopeKind != "" && in.ScopeKind != "workspace" || in.ScopeID != "" && in.ScopeID != w.ID {
			return nil, 0, forbidden()
		}
		in.ScopeKind, in.ScopeID = "workspace", w.ID
		if err := s.validateZone(in); err != nil {
			return nil, 0, err
		}
		a, err := s.iam().WriteAssignment(st, org, "", in, false)
		return a, 201, err
	default:
		a := st.Assignments[r.PathValue("assignment")]
		if a.ScopeKind != "workspace" || a.ScopeID != w.ID {
			return nil, 0, notFound()
		}
		if a.Role == "workspace_admin" {
			return nil, 0, forbidden()
		}
		return nil, 204, s.iam().DeleteAssignment(st, org, a.ID)
	}
}
