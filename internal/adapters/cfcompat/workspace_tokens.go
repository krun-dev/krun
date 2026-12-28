package cfcompat

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/krun-dev/krun/internal/audit"
	"github.com/krun-dev/krun/internal/authorization"
	"github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/iam"
	"github.com/krun-dev/krun/internal/storage"
)

type accountPermissionGroup struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Actions []string `json:"-"`
	Kind    string   `json:"-"`
}

var accountPermissionGroups = []accountPermissionGroup{
	{"account-read", "Account Settings Read", []string{"workspace.read", "worker.list", "model.list"}, "workspace"},
	{"workers-read", "Workers Scripts Read", []string{"worker.read", "worker.version.read", "log.read"}, "worker"},
	{"workers-write", "Workers Scripts Write", []string{"worker.read", "worker.update", "worker.version.read", "worker.version.create", "worker.publish", "build.start"}, "worker"},
	{"workers-admin", "Workers Admin", []string{"worker.create", "worker.list"}, "workspace"},
	{"worker-routes-read", "Workers Routes Read", []string{"worker.hostname.read"}, "workspace"},
	{"worker-routes-write", "Workers Routes Write", []string{"worker.hostname.read", "worker.hostname.manage"}, "workspace"},
	{"hyperdrive-read", "Hyperdrive Read", []string{"workspace.read", "hyperdrive.read"}, "workspace"},
	{"hyperdrive-write", "Hyperdrive Edit", []string{"workspace.read", "hyperdrive.read", "hyperdrive.manage"}, "workspace"},
	{"r2-read", "Workers R2 Storage Read", []string{"workspace.read", "storage.object.read"}, "workspace"},
	{"r2-write", "Workers R2 Storage Write", []string{"workspace.read", "storage.bucket.create", "storage.bucket.update", "storage.object.read", "storage.object.write", "storage.object.delete"}, "workspace"},
}

type accountTokenInput struct {
	Name      string             `json:"name"`
	ExpiresOn time.Time          `json:"expires_on"`
	Policies  []accountTokenRule `json:"policies"`
}

type accountTokenRule struct {
	ID               string                   `json:"id,omitempty"`
	Effect           string                   `json:"effect"`
	PermissionGroups []accountTokenPermission `json:"permission_groups"`
	Resources        map[string]string        `json:"resources"`
}

type accountTokenPermission struct {
	ID   string          `json:"id"`
	Name string          `json:"name,omitempty"`
	Meta json.RawMessage `json:"meta,omitempty"`
}

func accountTokenPolicy(in accountTokenInput, workspace string) (domain.Policy, error) {
	out := domain.Policy{Version: 1}
	for _, p := range in.Policies {
		if p.Effect != "allow" || len(p.Resources) != 1 || p.Resources["com.cloudflare.api.account."+workspace] != "*" {
			return out, domain.Invalid("POLICY_INVALID", "Token policy must reference the current account")
		}
		for _, group := range p.PermissionGroups {
			i := slices.IndexFunc(accountPermissionGroups, func(item accountPermissionGroup) bool { return item.ID == group.ID })
			if i < 0 {
				return out, domain.Invalid("POLICY_INVALID", "Use a permission group returned by this account")
			}
			def := accountPermissionGroups[i]
			out.Statements = append(out.Statements, domain.Statement{
				Effect: "allow", Actions: slices.Clone(def.Actions),
				Resource: domain.Selector{Workspace: workspace, Kind: def.Kind, AllWorkspace: true},
			})
		}
	}
	return out, nil
}

func accountTokenResponse(k domain.APIKey) map[string]any {
	status := "active"
	if !k.Active() {
		status = "disabled"
	}
	out := map[string]any{"id": k.ID, "name": k.Name, "status": status, "expires_on": k.Expires}
	if rules, ok := accountTokenRules(k); ok {
		out["policies"] = rules
	}
	return out
}

func accountTokenRules(k domain.APIKey) ([]accountTokenRule, bool) {
	result := make([]accountTokenRule, 0, len(k.Policy.Statements))
	for _, rule := range k.Policy.Statements {
		selector := rule.Resource
		if selector.Workspace != k.Workspace || !selector.AllWorkspace || len(selector.IDs) != 0 ||
			len(rule.Conditions.Environments) != 0 || rule.Effect != "allow" {
			return nil, false
		}
		i := slices.IndexFunc(accountPermissionGroups, func(group accountPermissionGroup) bool {
			return selector.Kind == group.Kind && slices.Equal(rule.Actions, group.Actions)
		})
		if i < 0 {
			return nil, false
		}
		group := accountPermissionGroups[i]
		result = append(result, accountTokenRule{Effect: "allow", Resources: map[string]string{"com.cloudflare.api.account." + k.Workspace: "*"},
			PermissionGroups: []accountTokenPermission{{ID: group.ID, Name: group.Name}},
		})
	}
	return result, true
}

func (s *Server) cfManageAccountTokens(w http.ResponseWriter, r *http.Request) {
	c, err := s.ReadCredentials(r)
	if err != nil {
		s.WriteError(w, r, err)
		return
	}
	if !c.HasSession {
		s.WriteError(w, r, domain.Forbidden())
		return
	}
	if err = s.ResolveAccount(r); err != nil {
		s.WriteError(w, r, err)
		return
	}
	if r.PathValue("workspace") == "" {
		s.WriteError(w, r, domain.NotFound())
		return
	}
	// Token policies can name arbitrary resources in this Workspace, while
	// capabilities are only accepted from this authenticated Session.
	var input accountTokenInput
	rolling := r.Method == http.MethodPut && strings.HasSuffix(r.URL.Path, "/value")
	if r.Method == http.MethodPost || r.Method == http.MethodPut && !rolling {
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		if err = s.body(r, &input); err != nil {
			s.WriteError(w, r, err)
			return
		}
	}
	var out any
	persist := storage.PartitionIAM
	if r.Method == http.MethodGet {
		persist = 0
	}
	err = s.Store.Mutate(r.Context(), storage.PartitionIAM, persist, func(st *domain.State) error {
		p, err := s.ProtectedPrincipal(st, c, r, true)
		if err != nil {
			return err
		}
		t, err := s.OrgTarget(st, r)
		if err != nil {
			return err
		}
		if err = s.Require(st, p, r, "workspace.token.manage", t); err != nil {
			return err
		}
		key := st.Keys[r.PathValue("token")]
		if r.PathValue("token") != "" && (key.ScopeKind != "workspace" || key.Workspace != t.ID) {
			return domain.NotFound()
		}
		action, target := "", key.ID
		switch r.Method {
		case http.MethodGet:
			switch {
			case r.PathValue("token") != "":
				out = accountTokenResponse(key)
			case strings.HasSuffix(r.URL.Path, "/permission_groups"):
				out = accountPermissionGroups
			default:
				items := []any{}
				for _, k := range st.Keys {
					if k.ScopeKind == "workspace" && k.Workspace == t.ID {
						items = append(items, accountTokenResponse(k))
					}
				}
				out = items
			}
		case http.MethodPost:
			policy, err := accountTokenPolicy(input, t.ID)
			if err != nil {
				return err
			}
			k, err := s.IAM().CreateScopedKey(st, p, t.ID, iam.ScopedKeyInput{Name: input.Name, ExpiresIn: int(time.Until(input.ExpiresOn).Seconds()), Policy: &policy})
			if err != nil {
				return err
			}
			v := accountTokenResponse(k.Metadata)
			v["value"] = k.Key
			out = v
			action, target = "apiKey.create", k.ID
		case http.MethodPut:
			if rolling {
				k, err := s.IAM().RotateScopedKey(st, p, key, key.Revision, nil, 0)
				if err != nil {
					return err
				}
				out = map[string]string{"id": k.ID, "value": k.Key}
				action = "apiKey.rotate"
				break
			}
			if !input.ExpiresOn.IsZero() && (key.Expires == nil || input.ExpiresOn.Sub(*key.Expires).Abs() > time.Second) {
				return domain.Invalid("INVALID_REQUEST", "Issue a new token to change expiration")
			}
			var policy *domain.Policy
			if input.Policies != nil {
				draft, err := accountTokenPolicy(input, t.ID)
				if err != nil {
					return err
				}
				policy = &draft
			}
			updated, err := s.IAM().NarrowScopedKey(st, p, key, input.Name, key.Revision, policy)
			if err != nil {
				return err
			}
			out = accountTokenResponse(updated)
			action = "apiKey.update"
		case http.MethodDelete:
			if err := s.IAM().RevokeKey(st, authorization.Target{Kind: "api_key", ID: key.ID}); err != nil {
				return err
			}
			out = map[string]string{"id": key.ID}
			action = "apiKey.revoke"
		}
		if action != "" {
			audit.Record(st, p, r.Header.Get("X-Krun-Request-ID"), action, target, true)
		}
		return nil
	})
	if err != nil {
		s.WriteError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	s.JSON(w, 200, Response(out))
}
