package audit

import (
	"time"

	"github.com/krun-dev/krun/internal/authorization"
	"github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/securetoken"
)

func Record(st *domain.State, p authorization.Principal, requestID, action, target string, allowed bool) {
	key := ""
	if p.Key != nil {
		key = p.Key.ID
	}
	actor := p.User.ID
	if actor == "" {
		actor = key
	}
	org := ""
	if ws, ok := st.Workspaces[target]; ok {
		org = ws.Organization
	}
	if _, ok := st.Organizations[target]; ok {
		org = target
	}
	if res, ok := st.Resources[target]; ok {
		org = res.Organization
	}
	if key, ok := st.Keys[target]; ok {
		org = key.Organization
		if w, ok := st.Workspaces[key.Workspace]; ok {
			org = w.Organization
		}
	}
	st.RecordAudit(domain.Audit{ID: securetoken.NewID("audit"), Time: time.Now().UTC(), Actor: actor, Credential: p.Kind, KeyID: key, Action: action, Resource: target, Organization: org, Allowed: allowed, RequestID: requestID, Revision: st.Revision})

}
