package authorization

import (
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	cedar "github.com/cedar-policy/cedar-go"
	"github.com/krun-dev/krun/internal/domain"
)

const maxParsedPolicyCache = 4096

var (
	parsedPolicyMu    sync.RWMutex
	parsedPolicyCache = make(map[string]*cedar.Policy, 256)
)

func parseCachedPolicy(body string) (*cedar.Policy, error) {
	parsedPolicyMu.RLock()
	p := parsedPolicyCache[body]
	parsedPolicyMu.RUnlock()
	if p != nil {
		return p, nil
	}
	var parsed cedar.Policy
	if err := parsed.UnmarshalCedar([]byte(body)); err != nil {
		return nil, err
	}
	parsedPolicyMu.Lock()
	if len(parsedPolicyCache) >= maxParsedPolicyCache {
		clear(parsedPolicyCache)
	}
	parsedPolicyCache[body] = &parsed
	parsedPolicyMu.Unlock()
	return &parsed, nil
}

var (
	allActionsClause              string
	orgAdminActionsClause         string
	organizationPermissionActions []string
	roleActionsClause             map[string]string
	workspaceRoleActionsClause    map[string]string
	selfAPIKeyActionsClause       = actionSetClause([]string{"apiKey.read", "apiKey.update", "apiKey.revoke"})
)

func init() {
	all := make([]string, 0, len(actions))
	orgAdmin := make([]string, 0, len(actions))
	for action, kinds := range actions {
		all = append(all, action)
		if slices.Contains(kinds, "organization") && action != "worker.create" {
			organizationPermissionActions = append(organizationPermissionActions, action)
		}
		if strings.HasPrefix(action, "system.") || action == "organization.create" {
			continue
		}
		if len(kinds) == 1 && kinds[0] == "system" {
			continue
		}
		orgAdmin = append(orgAdmin, action)
	}
	sort.Strings(all)
	sort.Strings(orgAdmin)
	sort.Strings(organizationPermissionActions)
	allActionsClause = actionSetClause(all)
	orgAdminActionsClause = actionSetClause(orgAdmin)

	roleActionsClause = make(map[string]string, len(roleActions))
	for role, list := range roleActions {
		roleActionsClause[role] = actionSetClause(list)
	}
	workspaceRoleActionsClause = make(map[string]string, 3)
	for _, role := range append([]string{"viewer"}, workspacePolicyRoles...) {
		workspaceRoleActionsClause[role] = actionSetClause(workspaceRoleActions(role))
	}
}

func actionSetClause(list []string) string {
	if len(list) == 0 {
		return ""
	}
	if len(list) == 1 {
		return "action == Action::" + strconv.Quote(list[0])
	}
	var b strings.Builder
	b.Grow(len(list) * 24)
	b.WriteString("action in [")
	for i, action := range list {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString("Action::")
		b.WriteString(strconv.Quote(action))
	}
	b.WriteByte(']')
	return b.String()
}

type Principal struct {
	OAuthScope      string
	OAuthActions    []string
	User            domain.User
	Kind            string
	Key             *domain.APIKey
	SessionHash     string
	cache           *requestCache
	personalCatalog bool
}
type Target struct{ Kind, ID, Organization, Workspace, Owner, Environment, ZoneID string }
type Decision struct {
	Allowed     bool   `json:"allowed"`
	UserAllowed bool   `json:"user_allowed"`
	KeyAllowed  bool   `json:"key_allowed"`
	Revision    int    `json:"revision"`
	Reason      string `json:"reason"`
}

func entityType(kind string) string {
	switch kind {
	case "api_key":
		return "ApiKey"
	case "system":
		return "System"
	case "organization":
		return "Organization"
	case "workspace":
		return "Workspace"
	case "worker":
		return "Worker"
	case "model":
		return "Model"
	}
	return "Unknown"
}
func uid(kind, id string) string { return entityType(kind) + "::" + strconv.Quote(id) }
func stringSet(values []string) string {
	v := []string{}
	for _, x := range values {
		v = append(v, strconv.Quote(x))
	}
	return "[" + strings.Join(v, ",") + "]"
}
func RoleMatches(st *domain.State, a domain.Assignment, u domain.User) bool {
	if a.SubjectKind == "user" {
		return a.SubjectID == u.ID
	}
	g, ok := st.Groups[a.SubjectID]
	return ok && ((g.ScopeKind == "system" && a.ScopeKind == "system") || (g.ScopeKind == "organization" && a.ScopeKind != "system" && g.ScopeID == ScopeOrganization(st, a))) && slices.Contains(g.Members, u.ID)
}
func ScopeOrganization(st *domain.State, a domain.Assignment) string {
	if a.ScopeKind == "organization" {
		return a.ScopeID
	}
	if a.ScopeKind == "workspace" {
		return st.Workspaces[a.ScopeID].Organization
	}
	return st.Resources[a.ScopeID].Organization
}
func IsAdmin(st *domain.State, u domain.User, org string) bool {
	if u.Status != "active" {
		return false
	}
	for _, a := range st.Assignments {
		if !RoleMatches(st, a, u) {
			continue
		}
		if a.Role == "system_admin" && a.ScopeKind == "system" {
			return true
		}
		if org != "" && OrganizationAdministrator(a.Role) && a.ScopeKind == "organization" && a.ScopeID == org {
			if OrganizationMember(st, u, org) && !AccessBlocked(st, u.ID, org, "") {
				return true
			}
		}
	}
	return false
}
func SourceAllowed(st *domain.State, u domain.User, org string) bool {
	if org == "" {
		return true
	}
	o, ok := st.Organizations[org]
	return ok && (len(o.Sources) == 0 || slices.Contains(o.Sources, u.Source))
}
func addPolicy(ps *cedar.PolicySet, id, body string) error {
	p, e := parseCachedPolicy(body)
	if e != nil {
		return e
	}
	ps.Add(cedar.PolicyID(id), p)
	return nil
}
func addPermitPolicy(ps *cedar.PolicySet, id, principal, actionClause, resource, condition string) error {
	if actionClause == "" {
		return nil
	}
	var body string
	if condition == "" || condition == "true" {
		body = fmt.Sprintf("permit (%s, %s, %s);", principal, actionClause, resource)
	} else {
		body = fmt.Sprintf("permit (%s, %s, %s) when { %s };", principal, actionClause, resource, condition)
	}
	return addPolicy(ps, id, body)
}

// ForPersonalCatalog evaluates the user's own rights without platform-wide grants.
// Use an independent cache so listing items cannot affect operation permissions.
func ForPersonalCatalog(st *domain.State, p Principal) Principal {
	p.personalCatalog = true
	return ForReadSnapshot(st, p)
}

func compileUser(st *domain.State, u domain.User, personalCatalog bool) (*cedar.PolicySet, error) {
	ps := cedar.NewPolicySet()
	principal := "principal == User::" + strconv.Quote(u.ID)
	// Membership is independent of product roles. Directory grants carry
	// the provider's explicit self-service setting and expiry below.
	for _, m := range st.Members {
		if m.User != u.ID || !SourceAllowed(st, u, m.Organization) {
			continue
		}
		if err := addPermitPolicy(ps, "membership-"+m.Organization, principal, actionSetClause([]string{"organization.read", "workspace.create"}), "resource == "+uid("organization", m.Organization), ""); err != nil {
			return nil, err
		}
	}
	grantWorkspace := func(policy, id, role string) error {
		w, ok := st.Workspaces[id]
		if !ok || !SourceAllowed(st, u, w.Organization) {
			return nil
		}
		condition := fmt.Sprintf("context.workspace == %q && resource.organization == %q", id, w.Organization)
		// Build, source and log actions also exist for models.
		if WorkspacePolicyRole(role) && role != "workspace_admin" && role != "models_admin" && role != "models_read" {
			condition += ` && resource.kind != "model"`
		}
		return addPermitPolicy(ps, policy, principal, workspaceRoleActionsClause[role], "resource", condition)
	}
	for _, a := range st.Assignments {
		if !RoleMatches(st, a, u) {
			continue
		}
		// Never interpret a malformed zone condition as a workspace-wide grant.
		if ZoneRole(a.Role) != (a.Conditions.ZoneID != "") {
			continue
		}
		if a.ScopeKind == "workspace" {
			org := ScopeOrganization(st, a)
			if !OrganizationMember(st, u, org) {
				continue
			}
			if WorkspacePolicyRole(a.Role) && len(a.Conditions.Environments) == 0 {
				if ZoneRole(a.Role) {
					if _, ok := st.Workspaces[a.ScopeID]; !ok || !SourceAllowed(st, u, org) {
						continue
					}
					// Allow account discovery, but never pass an account-wide
					// hostname check without a matching, server-resolved zone.
					condition := fmt.Sprintf("context.workspace == %q && resource.organization == %q && (action == Action::\"workspace.read\" || context.zone == %q)", a.ScopeID, org, a.Conditions.ZoneID)
					if err := addPermitPolicy(ps, a.ID, principal, workspaceRoleActionsClause[a.Role], "resource", condition); err != nil {
						return nil, err
					}
					continue
				}
				if err := grantWorkspace(a.ID, a.ScopeID, a.Role); err != nil {
					return nil, err
				}
			}
			continue
		}
		resource := "resource"
		condition := ""
		var actionClause string
		var list []string
		org := ""
		if a.Role == "system_admin" && a.ScopeKind == "system" {
			if personalCatalog {
				continue
			}
			// Authorize validates that action is registered for target.Kind before
			// evaluating policies, so an unrestricted action scope is equivalent.
			actionClause = "action"
		} else {
			org = ScopeOrganization(st, a)
			if !OrganizationMember(st, u, org) || !SourceAllowed(st, u, org) {
				continue
			}
			if a.ScopeKind == "organization" && a.Role == "all_workspaces_admin" {
				if len(a.Conditions.Environments) == 0 {
					condition := fmt.Sprintf("context.workspace != \"\" && resource.organization == %q", org)
					if err := addPermitPolicy(ps, a.ID, principal, workspaceRoleActionsClause["workspace_admin"], "resource", condition); err != nil {
						return nil, err
					}
				}
				continue
			}
			if a.ScopeKind == "organization" {
				resource = "resource in " + uid("organization", org)
				if a.Role == "org_admin" {
					actionClause = orgAdminActionsClause
				} else {
					actionClause = roleActionsClause[AssignmentRole(a.Role)]
				}
			} else {
				resource = "resource == " + uid(a.ScopeKind, a.ScopeID)
				if a.Role == "org_admin" {
					for action, kinds := range actions {
						if strings.HasPrefix(action, "system.") || action == "organization.create" {
							continue
						}
						if len(kinds) == 1 && kinds[0] == "system" {
							continue
						}
						list = append(list, action)
					}
				} else {
					list = roleActions[AssignmentRole(a.Role)]
				}
			}
		}
		if len(a.Conditions.Environments) > 0 {
			condition = stringSet(a.Conditions.Environments) + ".contains(context.environment)"
		}
		// Existing organization roles govern the organization and its original
		// resources. Only legacy org_admin grants include all workspaces.
		if a.Role != "system_admin" && a.Role != "org_admin" {
			if condition == "" {
				condition = `context.workspace == ""`
			} else {
				condition += ` && context.workspace == ""`
			}
		}
		if actionClause != "" {
			if e := addPermitPolicy(ps, a.ID, principal, actionClause, resource, condition); e != nil {
				return nil, e
			}
			continue
		}
		var resActions, orgActions []string
		listAction := a.ScopeKind + ".list"
		for _, action := range list {
			if (a.ScopeKind == "worker" || a.ScopeKind == "model") && (action == listAction || action == "organization.read") {
				orgActions = append(orgActions, action)
			} else {
				resActions = append(resActions, action)
			}
		}
		if len(resActions) > 0 {
			if e := addPermitPolicy(ps, a.ID+"-res", principal, actionSetClause(resActions), resource, condition); e != nil {
				return nil, e
			}
		}
		if len(orgActions) > 0 {
			orgResource := "resource == " + uid("organization", org)
			if e := addPermitPolicy(ps, a.ID+"-org", principal, actionSetClause(orgActions), orgResource, condition); e != nil {
				return nil, e
			}
		}
	}
	// Membership, directory and user/group policies are additive. Access blocks
	// and credential restrictions are still enforced independently by Authorize.
	for _, member := range st.WorkspaceMembers {
		if member.User == u.ID {
			if err := grantWorkspace("workspace-"+member.Workspace, member.Workspace, member.Role); err != nil {
				return nil, err
			}
		}
	}
	for _, grant := range st.DirectoryGrants {
		if !activeDirectoryGrant(grant, u) {
			continue
		}
		policy := "directory-" + grant.Namespace + "-" + grant.TargetID
		if grant.Kind == "organization" {
			clause := `action == Action::"organization.read"`
			if grant.Role == DepartmentWorkspaceCreator {
				clause = actionSetClause([]string{"organization.read", "workspace.create"})
			}
			body := fmt.Sprintf(`permit (%s, %s, resource == %s);`, principal, clause, uid("organization", grant.TargetID))
			if err := addPolicy(ps, policy, body); err != nil {
				return nil, err
			}
		} else if grant.Kind == "workspace" && (grant.Role == "viewer" || grant.Role == "developer") {
			if err := grantWorkspace(policy, grant.TargetID, grant.Role); err != nil {
				return nil, err
			}
		}
	}

	// Every user can manage personal cross-workspace credentials. These grants do
	// not confer access to other users' keys or to any organization resource.
	if e := addPolicy(ps, "personal-create", fmt.Sprintf("permit (%s, action == Action::\"apiKey.create\", resource == %s);", principal, uid("system", "system"))); e != nil {
		return nil, e
	}
	if e := addPolicy(ps, "personal-manage", fmt.Sprintf("permit (%s, %s, resource) when { resource.kind == \"api_key\" && resource.owner == %q && resource.organization == \"\" };", principal, selfAPIKeyActionsClause, u.ID)); e != nil {
		return nil, e
	}
	// Membership grants only management of the user's own restricted credentials.
	for _, m := range st.Members {
		if m.User != u.ID || !SourceAllowed(st, u, m.Organization) {
			continue
		}
		if e := addPolicy(ps, "self-create-"+m.Organization, fmt.Sprintf("permit (%s, action == Action::\"apiKey.create\", resource == %s);", principal, uid("organization", m.Organization))); e != nil {
			return nil, e
		}
		if e := addPolicy(ps, "self-manage-"+m.Organization, fmt.Sprintf("permit (%s, %s, resource) when { resource has owner && resource.owner == %q && resource has organization && resource.organization == %q };", principal, selfAPIKeyActionsClause, u.ID, m.Organization)); e != nil {
			return nil, e
		}
	}
	return ps, nil
}

// Expand action wildcards against the registered actions for this selector.
// Authorization still intersects the resulting policy with the owner's roles.
func statementActions(s domain.Statement) []string {
	set := map[string]bool{}
	for _, action := range s.Actions {
		if action != "*" {
			set[action] = true
			continue
		}
		for name, kinds := range actions {
			if s.Resource.Kind == "*" || slices.Contains(kinds, s.Resource.Kind) {
				set[name] = true
			}
		}
	}
	out := make([]string, 0, len(set))
	for name := range set {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

func compileKey(k domain.APIKey) (*cedar.PolicySet, error) {
	ps := cedar.NewPolicySet()
	for i, s := range k.Policy.Statements {
		if s.Conditions.ZoneID != "" {
			return nil, domain.Invalid("POLICY_INVALID", "Zone conditions require a role assignment")
		}
		effect := "permit"
		if s.Effect == "deny" {
			effect = "forbid"
		}
		selector := s.Resource
		parts := []string{"resource.kind == " + strconv.Quote(selector.Kind)}
		if selector.Kind == "*" {
			parts = []string{"true"}
		}
		if !selector.AllSystem {
			if selector.Organization != "" {
				parts = append(parts, "resource.organization == "+strconv.Quote(selector.Organization))
			}
			if selector.Workspace != "" {
				parts = append(parts, "context.workspace == "+strconv.Quote(selector.Workspace))
			}
			if !selector.All && !selector.AllWorkspace {
				ids := []string{}
				for _, id := range selector.IDs {
					ids = append(ids, uid(selector.Kind, id))
				}
				parts = append(parts, "["+strings.Join(ids, ",")+"].contains(resource)")
			}
		}
		if len(s.Conditions.Environments) > 0 {
			parts = append(parts, stringSet(s.Conditions.Environments)+".contains(context.environment)")
		}
		acts := statementActions(s)
		if len(acts) == 0 {
			continue
		}
		clause := actionSetClause(acts)
		body := fmt.Sprintf("%s (principal == ApiKey::%q, %s, resource) when { %s };", effect, k.ID, clause, strings.Join(parts, " && "))
		if e := addPolicy(ps, fmt.Sprintf("key-%d", i), body); e != nil {
			return nil, e
		}
	}
	return ps, nil
}

func cachedCompileKey(cache *requestCache, k domain.APIKey) (*cedar.PolicySet, error) {
	if cache != nil {
		if ps := cache.keys[k.ID]; ps != nil {
			return ps, nil
		}
	}
	ps, err := compileKey(k)
	if err == nil && cache != nil {
		cache.keys[k.ID] = ps
	}
	return ps, err
}

func buildEvalInputs(t Target) (cedar.EntityMap, cedar.Record) {
	resUID := cedar.NewEntityUID(cedar.EntityType(entityType(t.Kind)), cedar.String(t.ID))
	var parents cedar.EntityUIDSet
	entities := make(cedar.EntityMap, 2)
	if t.Organization != "" && t.Kind != "organization" {
		orgUID := cedar.NewEntityUID("Organization", cedar.String(t.Organization))
		parents = cedar.NewEntityUIDSet(orgUID)
		entities[orgUID] = cedar.Entity{
			UID:     orgUID,
			Parents: cedar.NewEntityUIDSet(),
			Attributes: cedar.NewRecord(cedar.RecordMap{
				"kind":         cedar.String("organization"),
				"organization": cedar.String(t.Organization),
				"owner":        cedar.String(""),
			}),
		}
	} else {
		parents = cedar.NewEntityUIDSet()
	}
	entities[resUID] = cedar.Entity{
		UID:     resUID,
		Parents: parents,
		Attributes: cedar.NewRecord(cedar.RecordMap{
			"kind":         cedar.String(t.Kind),
			"organization": cedar.String(t.Organization),
			"owner":        cedar.String(t.Owner),
		}),
	}
	evalCtx := cedar.NewRecord(cedar.RecordMap{
		"environment": cedar.String(t.Environment),
		"workspace":   cedar.String(t.Workspace),
		"zone":        cedar.String(t.ZoneID),
	})
	return entities, evalCtx
}

func evaluateCached(cache *requestCache, ps *cedar.PolicySet, kind, id, action string, t Target) (bool, error) {
	var entities cedar.EntityMap
	var evalCtx cedar.Record
	if cache != nil && cache.hasTarget && cache.lastTarget == t {
		entities = cache.lastEnts
		evalCtx = cache.lastContext
	} else {
		entities, evalCtx = buildEvalInputs(t)
		if cache != nil {
			cache.hasTarget = true
			cache.lastTarget = t
			cache.lastEnts = entities
			cache.lastContext = evalCtx
		}
	}
	req := cedar.Request{
		Principal: cedar.NewEntityUID(cedar.EntityType(kind), cedar.String(id)),
		Action:    cedar.NewEntityUID("Action", cedar.String(action)),
		Resource:  cedar.NewEntityUID(cedar.EntityType(entityType(t.Kind)), cedar.String(t.ID)),
		Context:   evalCtx,
	}
	decision, diag := cedar.Authorize(ps, entities, req)
	if len(diag.Errors) > 0 {
		return false, errors.New("cedar evaluation failed")
	}
	return decision == cedar.Allow, nil
}

func Authorize(st *domain.State, p Principal, action string, t Target) (Decision, error) {
	// Enforce this before evaluating any role, including system administrators
	// and persisted grants used to resume queued builds and deployments.
	if (t.Kind == "worker" && t.Workspace == "") ||
		(action == "worker.create" && (t.Kind != "workspace" || t.Workspace == "")) {
		return Decision{Revision: st.Revision, Reason: "WORKSPACE_REQUIRED"}, nil
	}
	cache := p.cache
	if cache != nil && (cache.state != st || cache.revision != st.Revision) {
		cache = nil
	}
	if p.OAuthActions != nil && !slices.Contains(p.OAuthActions, action) &&
		!(action == "workspace.read" && slices.Contains(p.OAuthActions, "organization.read")) {
		return Decision{Revision: st.Revision, Reason: "OAUTH_SCOPE"}, nil
	}
	d := Decision{Revision: st.Revision, KeyAllowed: p.Key == nil, Reason: "PERMISSION_DENIED"}
	if !slices.Contains(actions[action], t.Kind) || !EnvironmentValid(t.Environment) {
		return d, nil
	}
	if p.Key != nil && p.Key.ScopeKind == "workspace" {
		return authorizeWorkspaceKey(st, p, cache, action, t, d)
	}
	if t.Workspace != "" && !WorkspaceUserAllowed(st, p.User, t.Organization, t.Workspace) {
		return d, nil
	}
	if p.Key != nil && p.Key.ScopeKind == "personal" && WorkspaceAdmission(st, t.Organization, t.Workspace).DisablePersonalKeys {
		return d, nil
	}
	if p.User.Status != "active" || !SourceAllowed(st, p.User, t.Organization) || AccessBlocked(st, p.User.ID, t.Organization, t.Workspace) {
		return d, nil
	}
	var ps *cedar.PolicySet
	var e error
	if cache != nil {
		ps = cache.users[p.User.ID]
	}
	if ps == nil {
		ps, e = compileUser(st, p.User, p.personalCatalog)
		if e == nil && cache != nil {
			cache.users[p.User.ID] = ps
		}
	}
	if e != nil {
		return d, e
	}
	d.UserAllowed, e = evaluateCached(cache, ps, "User", p.User.ID, action, t)
	if e != nil {
		return d, e
	}
	if p.Key != nil && p.Key.ScopeKind == "personal" {
		d.KeyAllowed = personalKeyActionAllowed(action)
		if d.KeyAllowed && len(p.Key.Policy.Statements) != 0 {
			ps, err := cachedCompileKey(cache, *p.Key)
			if err != nil {
				return d, err
			}
			d.KeyAllowed, err = evaluateCached(cache, ps, "ApiKey", p.Key.ID, action, t)
			if err != nil {
				return d, err
			}
		}
	} else if p.Key != nil {
		// Old organization policies have no Workspace selector.
		if t.Workspace != "" {
			return d, nil
		}
		if p.Key.ScopeKind == "organization" && p.Key.Organization != t.Organization {
			return d, nil
		}
		ps, e = cachedCompileKey(cache, *p.Key)
		if e != nil {
			return d, e
		}
		d.KeyAllowed, e = evaluateCached(cache, ps, "ApiKey", p.Key.ID, action, t)
		if e != nil {
			return d, e
		}
	}
	d.Allowed = d.UserAllowed && d.KeyAllowed
	if d.Allowed {
		d.Reason = "ALLOWED"
	}
	return d, nil
}
func Resolve(st *domain.State, kind, id, env string) (Target, error) {
	if env == "" {
		env = "global"
	}
	t := Target{Kind: kind, ID: id, Environment: env}
	switch kind {
	case "system":
		if id != "system" {
			return t, domain.NotFound()
		}
	case "organization":
		if _, ok := st.Organizations[id]; !ok {
			return t, domain.NotFound()
		}
		t.Organization = id
	case "workspace":
		w, ok := st.Workspaces[id]
		if !ok || st.Organizations[w.Organization].ID == "" {
			return t, domain.NotFound()
		}
		t.Organization = w.Organization
		t.Workspace = w.ID
	case "worker", "model":
		r, ok := st.Resources[id]
		if !ok || r.Kind != kind {
			return t, domain.NotFound()
		}
		t.Organization = r.Organization
		if r.Workspace != "" {
			w, ok := st.Workspaces[r.Workspace]
			if !ok || w.Organization != r.Organization || st.Organizations[w.Organization].ID == "" {
				return t, domain.NotFound()
			}
			t.Workspace = w.ID
		}
	case "api_key":
		k, ok := st.Keys[id]
		if !ok {
			return t, domain.NotFound()
		}
		t.Organization = k.Organization
		t.Owner = k.Owner
		if k.Workspace != "" {
			w, ok := st.Workspaces[k.Workspace]
			if !ok {
				return t, domain.NotFound()
			}
			t.Workspace, t.Organization = w.ID, w.Organization
		}
	default:
		return t, domain.NotFound()
	}
	return t, nil
}
