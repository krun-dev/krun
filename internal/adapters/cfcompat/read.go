package cfcompat

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/krun-dev/krun/internal/audit"
	"github.com/krun-dev/krun/internal/authorization"
	appconfig "github.com/krun-dev/krun/internal/config"
	"github.com/krun-dev/krun/internal/domain"
	workerapp "github.com/krun-dev/krun/internal/workers"
)

type cfAccount struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Type string `json:"type"`
}

func (s *Server) visibleAccounts(st *domain.State, p authorization.Principal) ([]cfAccount, error) {
	if p.OAuthActions != nil && !slices.Contains(p.OAuthActions, "organization.read") {
		return nil, domain.Forbidden()
	}
	workspaces, err := s.IAM().VisibleWorkspaces(st, p)
	if err != nil {
		return nil, err
	}
	result := make([]cfAccount, 0, len(workspaces))
	if len(workspaces) > 0 || p.Key != nil && p.Key.ScopeKind == "workspace" {
		for _, w := range workspaces {
			result = append(result, cfAccount{w.ID, w.Name, "standard"})
		}
		return result, nil
	}
	orgs, err := s.IAM().Organizations(st, p)
	if err != nil {
		return nil, err
	}
	for _, org := range orgs {
		result = append(result, cfAccount{org.ID, org.Name, "standard"})
	}
	return result, nil
}

func (s *Server) cfAccounts(st *domain.State, p authorization.Principal, _ *http.Request) (any, int, error) {
	accounts, err := s.visibleAccounts(st, p)
	return accounts, 200, err
}
func (s *Server) cfVerifyToken(st *domain.State, p authorization.Principal, r *http.Request) (any, int, error) {
	id := p.User.ID
	if p.Key != nil {
		id = p.Key.ID
	}
	return map[string]any{"id": id, "status": "active"}, 200, nil
}
func (s *Server) cfAccountSubdomain(st *domain.State, p authorization.Principal, r *http.Request) (any, int, error) {
	t, err := s.OrgTarget(st, r)
	if err != nil {
		return nil, 0, err
	}
	if err = s.Require(st, p, r, t.Kind+".read", t); err != nil {
		return nil, 0, err
	}
	return map[string]any{"subdomain": "krun"}, 200, nil
}
func (s *Server) cfScripts(st *domain.State, p authorization.Principal, r *http.Request) (any, int, error) {
	t, err := s.OrgTarget(st, r)
	if err != nil {
		return nil, 0, err
	}
	if err = s.Require(st, p, r, "worker.list", t); err != nil {
		return nil, 0, err
	}
	scripts, _ := r.Context().Value(cfScriptsContext{}).([]domain.Resource)
	out := []any{}
	for _, script := range scripts {
		ref := workerapp.WorkerRef{Organization: script.Organization, Workspace: script.Workspace, Worker: script.ID}
		if _, err := s.Application(r).WorkerCollectionTarget(st, ref, "worker.read", p); err != nil {
			continue
		}
		out = append(out, map[string]any{"id": script.Locator, "name": script.Locator, "tag": script.ID})
	}
	return out, 200, nil
}
func (s *Server) cfWorkersList(st *domain.State, p authorization.Principal, r *http.Request) (any, int, error) {
	t, err := s.OrgTarget(st, r)
	if err != nil {
		return nil, 0, err
	}
	if err = s.Require(st, p, r, "worker.list", t); err != nil {
		return nil, 0, err
	}
	query := r.URL.Query()
	page, perPage := 1, 20
	if query.Has("page") {
		page, err = strconv.Atoi(query.Get("page"))
	}
	if err != nil || page < 1 {
		return nil, 0, domain.Invalid("INVALID_PAGE", "page must be a positive integer")
	}
	if query.Has("per_page") {
		perPage, err = strconv.Atoi(query.Get("per_page"))
	}
	if err != nil || perPage < 1 || perPage > 100 {
		return nil, 0, domain.Invalid("INVALID_PAGE_SIZE", "per_page must be between 1 and 100")
	}
	scripts, _ := r.Context().Value(cfScriptsContext{}).([]domain.Resource)
	visible := []any{}
	for _, script := range scripts {
		ref := workerapp.WorkerRef{Organization: script.Organization, Workspace: script.Workspace, Worker: script.ID}
		target, err := s.Application(r).WorkerCollectionTarget(st, ref, "worker.read", p)
		if err != nil {
			continue
		}
		service := s.Application(r).WorkerView(st, target)
		env := service.Environments["production"]
		visible = append(visible, map[string]any{
			"id":        script.ID,
			"name":      script.Locator,
			"subdomain": s.cfSubdomain(r, service, env),
		})
	}
	total := len(visible)
	out := versionPage{items: []any{}, page: page, perPage: perPage, total: total}
	if page-1 <= total/perPage {
		start := (page - 1) * perPage
		for i := start; i < min(start+perPage, total); i++ {
			out.items = append(out.items, visible[i])
		}
	}
	return out, 200, nil
}
func (s *Server) cfCurrent(st *domain.State, p authorization.Principal, r *http.Request) (domain.Worker, domain.WorkerEnvironment, error) {
	ref := workerRef(r)
	t, err := s.WorkerTarget(st, r, ref.Environment, "worker.read", p)
	if err != nil {
		return domain.Worker{}, domain.WorkerEnvironment{}, err
	}
	service := s.Application(r).WorkerView(st, t)
	env, ok := service.Environments[ref.Environment]
	if !ok {
		return service, env, domain.NotFound()
	}
	return service, env, nil
}
func Bindings(env domain.WorkerEnvironment) []any {
	out := []any{}
	names := make([]string, 0, len(env.R2Bindings))
	for name := range env.R2Bindings {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		out = append(out, map[string]any{"name": name, "type": "r2_bucket", "bucket_name": env.R2Bindings[name].BucketName})
	}
	for _, name := range slices.Sorted(maps.Keys(env.ServiceBindings)) {
		binding := env.ServiceBindings[name]
		item := map[string]any{"name": name, "type": "service", "service": binding.Service, "environment": binding.Environment}
		if binding.Entrypoint != "" {
			item["entrypoint"] = binding.Entrypoint
		}
		out = append(out, item)
	}
	for _, name := range slices.Sorted(maps.Keys(env.HyperdriveBindings)) {
		out = append(out, map[string]any{"name": name, "type": "hyperdrive", "id": env.HyperdriveBindings[name]})
	}
	keys := make([]string, 0, len(env.Variables))
	for name := range env.Variables {
		keys = append(keys, name)
	}
	sort.Strings(keys)
	for _, name := range keys {
		if value, ok := env.Variables[name].(string); ok {
			out = append(out, map[string]any{"name": name, "type": "plain_text", "text": value})
		} else {
			out = append(out, map[string]any{"name": name, "type": "json", "json": env.Variables[name]})
		}
	}
	if env.VersionMetadata != "" {
		out = append(out, map[string]any{"name": env.VersionMetadata, "type": "version_metadata"})
	}
	if env.AssetsBinding != "" {
		out = append(out, map[string]any{"name": env.AssetsBinding, "type": "assets"})
	}
	for _, name := range domain.WorkerSecretNames(env.SecretVersions) {
		out = append(out, map[string]any{"name": name, "type": "secret_text"})
	}
	return out
}
func cfEnvBindings(env domain.WorkerEnvironment) map[string]any {
	out := map[string]any{}
	for _, raw := range Bindings(env) {
		binding := raw.(map[string]any)
		name := binding["name"].(string)
		copy := map[string]any{}
		for k, v := range binding {
			if k != "name" {
				copy[k] = v
			}
		}
		out[name] = copy
	}
	return out
}
func (s *Server) cfURL(env domain.WorkerEnvironment) string {
	if len(env.Hosts) == 0 {
		return ""
	}
	return s.cfHostURL(env.Hosts[0])
}
func (s *Server) cfHostURL(host string) string {
	if s.Config.Development {
		return "http://" + host
	}
	return "https://" + host
}

func (s *Server) cfSubdomain(r *http.Request, worker domain.Worker, env domain.WorkerEnvironment) map[string]any {
	// Wrangler uses the URL when re-enabling a default address. Keep the
	// prospective hostname in the subdomain API even while it is inactive.
	if worker.WorkersDevDisabled {
		s.Application(r).SyncEnvironmentHosts(&env, worker.Organization, worker.AddressName, worker.Domains)
	}
	out := map[string]any{
		"enabled":          !worker.WorkersDevDisabled,
		"previews_enabled": !worker.PreviewURLsDisabled,
		"url":              s.cfURL(env),
	}
	if suffixes := workerapp.VersionURLSuffixes(s.Config.Workers, worker); len(suffixes) > 0 {
		out["preview_url_suffix"] = suffixes[0]
	}
	return out
}

func (s *Server) cfScriptDetails(st *domain.State, p authorization.Principal, r *http.Request) (any, int, error) {
	service, env, err := s.cfCurrent(st, p, r)
	if err != nil {
		return nil, 0, err
	}
	name := r.PathValue("script")
	workerID := r.PathValue("resource")
	version := st.Workers.Versions[env.Version]
	settings := map[string]any{"bindings": Bindings(env), "compatibility_date": version.CompatibilityDate, "compatibility_flags": version.CompatibilityFlags, "logpush": false, "tail_consumers": []any{}}
	maps.Copy(settings, scriptSettingsView(service.ScriptSettings))
	subdomain := s.cfSubdomain(r, service, env)
	if strings.HasSuffix(r.URL.Path, "/settings") || strings.HasSuffix(r.URL.Path, "/script-settings") {
		return settings, 200, nil
	}
	if strings.HasSuffix(r.URL.Path, "/subdomain") {
		return subdomain, 200, nil
	}
	base := domain.WorkerEnvironment{}
	if service.PreviewBase != nil {
		base = *service.PreviewBase
	}
	deployedFrom := version.DeployedFrom
	if deployedFrom == "" {
		deployedFrom = "api"
	}
	return map[string]any{"id": name, "name": name, "tag": workerID, "subdomain": subdomain, "previews_base_config": map[string]any{"env": cfEnvBindings(base)}, "default_environment": map[string]any{"environment": "production", "script": map[string]any{"id": name, "tag": workerID, "tags": settings["tags"], "last_deployed_from": deployedFrom, "compatibility_date": version.CompatibilityDate, "compatibility_flags": version.CompatibilityFlags, "bindings": Bindings(env)}}}, 200, nil
}
func versionBindings(v domain.WorkerVersion) []any {
	return Bindings(domain.WorkerEnvironment{ServiceBindings: v.ServiceBindings, HyperdriveBindings: v.HyperdriveBindings, R2Bindings: v.R2Bindings, Variables: v.Variables, SecretVersions: v.SecretVersions, VersionMetadata: v.VersionMetadata, AssetsBinding: v.AssetsBinding})
}
func cfVersion(v domain.WorkerVersion, number int) map[string]any {
	annotations := map[string]any{"workers/tag": v.Tag, "workers/message": v.Message}
	if v.PreviewAlias != "" {
		annotations["workers/alias"] = v.PreviewAlias
	}
	return map[string]any{"id": v.ID, "number": number, "metadata": map[string]any{"created_on": v.Created, "has_preview": v.VersionURL, "source": "api", "author_id": "krun", "author_email": ""}, "annotations": annotations, "resources": map[string]any{"script": map[string]any{"etag": v.ArchiveDigest, "handlers": []string{"fetch"}}, "script_runtime": map[string]any{"compatibility_date": v.CompatibilityDate, "compatibility_flags": v.CompatibilityFlags}, "bindings": versionBindings(v)}}
}
func (s *Server) readableVersions(st *domain.State, p authorization.Principal, r *http.Request) ([]domain.WorkerVersion, error) {
	out, _, err := s.Application(r).WorkerVersionList(r.Context(), st, p, workerRef(r))
	if err != nil {
		return nil, err
	}
	return out.(map[string]any)["items"].([]domain.WorkerVersion), nil
}
func (s *Server) cfVersions(st *domain.State, p authorization.Principal, r *http.Request) (any, int, error) {
	versions, err := s.readableVersions(st, p, r)
	if err != nil {
		return nil, 0, err
	}
	items := []any{}
	for i, v := range versions {
		v.VersionURL = len(v.PreviewHosts) > 0
		if id := r.PathValue("version"); id != "" {
			if id == v.ID {
				return cfVersion(v, len(versions)-i), 200, nil
			}
			continue
		}
		items = append(items, cfVersion(v, len(versions)-i))
	}
	if r.PathValue("version") != "" {
		return nil, 0, domain.NotFound()
	}
	return map[string]any{"items": items}, 200, nil
}
func cfDeployment(d domain.WorkerDeployment) map[string]any {
	versions := []any{map[string]any{"version_id": d.Version, "percentage": float64(domain.WorkerFullWeight-d.CandidateWeight) / 1000}}
	if d.Candidate != "" {
		versions = append(versions, map[string]any{"version_id": d.Candidate, "percentage": float64(d.CandidateWeight) / 1000})
	}
	annotations := map[string]string{}
	if d.Message != "" {
		annotations["workers/message"] = d.Message
	}
	return map[string]any{"id": d.ID, "source": "api", "strategy": "percentage", "created_on": d.Created, "versions": versions, "annotations": annotations}
}
func (s *Server) cfDeployments(st *domain.State, p authorization.Principal, r *http.Request) (any, int, error) {
	ref := workerRef(r)
	ref.Environment = "production"
	if _, err := s.WorkerTarget(st, r, ref.Environment, "worker.version.read", p); err != nil {
		return nil, 0, err
	}
	items := []domain.WorkerDeployment{}
	for _, d := range st.Workers.Deployments {
		if d.Worker == ref.Worker && d.Organization == ref.RuntimeNamespace() && d.Environment == ref.Environment && d.Committed != nil {
			items = append(items, d)
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Created.After(items[j].Created) })
	out := []any{}
	for _, d := range items {
		if id := r.PathValue("deployment"); id != "" {
			if id == d.ID {
				return cfDeployment(d), 200, nil
			}
			continue
		}
		out = append(out, cfDeployment(d))
	}
	if r.PathValue("deployment") != "" {
		return nil, 0, domain.NotFound()
	}
	return map[string]any{"deployments": out}, 200, nil
}
func (s *Server) cfSecrets(st *domain.State, p authorization.Principal, r *http.Request) (any, int, error) {
	_, env, err := s.cfCurrent(st, p, r)
	if err != nil {
		return nil, 0, err
	}
	out := []any{}
	if env.VersionMetadata != "" {
		out = append(out, map[string]any{"name": env.VersionMetadata, "type": "version_metadata"})
	}
	if env.AssetsBinding != "" {
		out = append(out, map[string]any{"name": env.AssetsBinding, "type": "assets"})
	}
	for _, name := range domain.WorkerSecretNames(env.SecretVersions) {
		out = append(out, map[string]any{"name": name, "type": "secret_text"})
	}
	return out, 200, nil
}
func (s *Server) cfPreviewView(service domain.Worker, env domain.WorkerEnvironment) map[string]any {
	urls := []string{}
	for _, host := range env.Hosts {
		urls = append(urls, s.cfHostURL(host))
	}
	for _, host := range env.PreviewHosts {
		urls = append(urls, s.cfHostURL(host))
	}
	return map[string]any{"name": env.Name, "id": env.Name, "env": cfEnvBindings(env), "urls": urls, "worker_id": service.Worker}
}
func (s *Server) cfPreviews(st *domain.State, p authorization.Principal, r *http.Request) (any, int, error) {
	app := s.Application(r)
	ref := workerRef(r)
	if r.Method == http.MethodPost {
		var in struct {
			Name string `json:"name"`
		}
		if err := s.body(r, &in); err != nil {
			return nil, 0, err
		}
		if !appconfig.WorkerPreviewValid(in.Name) {
			return nil, 0, domain.Problem(422, "ENVIRONMENT_INVALID", "Invalid Preview name")
		}
		ref.Environment = in.Name
		out, _, err := app.WorkerEnvironmentCreate(r.Context(), st, p, ref, workerapp.WorkerEnvironmentCreateInput{Name: in.Name, IgnoreBase: r.URL.Query().Get("ignore_base_config") == "true"})
		if err != nil {
			return nil, 0, err
		}
		env := out.(domain.WorkerEnvironment)
		service := st.Workers.Workers[ref.Worker]
		domains, err := app.CustomPreviewDomains(r.Context(), service, nil)
		if err != nil {
			return nil, 0, err
		}
		env.PreviewHosts = domains.Hosts(env.Name, "")
		return s.cfPreviewView(service, env), 200, nil
	}
	if r.Method == http.MethodDelete {
		_, _, err := app.WorkerEnvironmentDelete(r.Context(), st, p, ref)
		return nil, 200, err
	}
	out, _, err := app.WorkerEnvironments(r.Context(), st, p, ref)
	if err != nil {
		return nil, 0, err
	}
	items := []any{}
	service := st.Workers.Workers[ref.Worker]
	for _, env := range out.(map[string]any)["items"].([]domain.WorkerEnvironment) {
		if env.Name == "production" {
			continue
		}
		if ref.Environment != "production" {
			if env.Name == ref.Environment {
				return s.cfPreviewView(service, env), 200, nil
			}
			continue
		}
		items = append(items, s.cfPreviewView(service, env))
	}
	if ref.Environment != "production" {
		return nil, 0, domain.Problem(404, "PREVIEW_NOT_FOUND", "Preview not found")
	}
	return items, 200, nil
}
func (s *Server) cfPreviewDeployments(st *domain.State, p authorization.Principal, r *http.Request) (any, int, error) {
	ref := workerRef(r)
	if _, err := s.WorkerTarget(st, r, ref.Environment, "worker.version.read", p); err != nil {
		return nil, 0, err
	}
	var selected domain.WorkerDeployment
	for _, d := range st.Workers.Deployments {
		if d.Worker != ref.Worker || d.Organization != ref.RuntimeNamespace() || d.Environment != ref.Environment || d.Committed == nil {
			continue
		}
		if r.PathValue("deployment") == "latest" {
			if selected.ID == "" || d.Created.After(selected.Created) {
				selected = d
			}
		} else if d.ID == r.PathValue("deployment") {
			selected = d
		}
	}
	if selected.ID == "" {
		return nil, 0, domain.Problem(404, "PREVIEW_DEPLOYMENT_NOT_FOUND", "Preview deployment not found")
	}
	out := cfDeployment(selected)
	version := st.Workers.Versions[selected.Version]
	out["annotations"] = map[string]string{"workers/tag": version.Tag, "workers/message": version.Message}
	out["id"] = selected.ID
	out["env"] = cfEnvBindings(domain.WorkerEnvironment{R2Bindings: st.Workers.Versions[selected.Version].R2Bindings, Variables: st.Workers.Versions[selected.Version].Variables, SecretVersions: st.Workers.Versions[selected.Version].SecretVersions, VersionMetadata: st.Workers.Versions[selected.Version].VersionMetadata, AssetsBinding: st.Workers.Versions[selected.Version].AssetsBinding})
	urls, err := s.cfDeploymentURLs(r, st, selected)
	out["urls"] = urls
	return out, 200, err
}
func (s *Server) cfDeploymentURLs(r *http.Request, st *domain.State, d domain.WorkerDeployment) ([]string, error) {
	service, ok := st.Workers.Workers[d.Worker]
	if !ok {
		return []string{}, nil
	}
	app := s.Application(r)
	service.AddressName = st.Resources[d.Worker].Locator
	service = app.NormalizeWorker(service)
	hosts := workerapp.DeploymentHosts(s.Config.Workers, service, d.ID)
	if d.Environment != appconfig.WorkerBaseline {
		domains, err := app.CustomPreviewDomains(r.Context(), service, map[string]domain.WorkerDeployment{d.ID: d})
		if err != nil {
			return nil, err
		}
		hosts = append(hosts, domains.Hosts(d.Environment, d.ID)...)
	}
	urls := []string{}
	for _, host := range hosts {
		urls = append(urls, s.cfHostURL(host))
	}
	return urls, nil
}

func (s *Server) cfUser(st *domain.State, p authorization.Principal, r *http.Request) (any, int, error) {
	if p.OAuthScope != "" && !strings.Contains(" "+p.OAuthScope+" ", " krun:control ") && !slices.Contains(strings.Fields(p.OAuthScope), "user:read") {
		return nil, 0, domain.Forbidden()
	}
	return map[string]any{"id": p.User.ID, "email": p.User.Email, "first_name": p.User.Name, "last_name": "", "suspended": false}, 200, nil
}

func (s *Server) cfMemberships(st *domain.State, p authorization.Principal, _ *http.Request) (any, int, error) {
	accounts, err := s.visibleAccounts(st, p)
	if err != nil {
		return nil, 0, err
	}
	memberships := []any{}
	for _, account := range accounts {
		orgID := account.ID
		if ws, ok := st.Workspaces[account.ID]; ok {
			orgID = ws.Organization
		}
		// Report account roles only. Organization membership and IAM
		// privileges are not account policies.
		roles := []string{}
		if t, err := authorization.Resolve(st, "workspace", account.ID, ""); err == nil {
			if d, err := authorization.Authorize(st, p, "workspace.member.manage", t); err == nil && d.Allowed {
				roles = append(roles, "workspace_admin")
			}
		}
		if m, ok := st.WorkspaceMembers[domain.MemberKey(account.ID, p.User.ID)]; ok {
			roles = append(roles, m.Role)
		}
		if authorization.OrganizationMember(st, p.User, orgID) {
			for _, a := range st.Assignments {
				if a.ScopeKind == "workspace" && a.ScopeID == account.ID && authorization.RoleMatches(st, a, p.User) {
					roles = append(roles, a.Role)
				}
			}
		}
		for _, g := range st.DirectoryGrants {
			if g.Kind == "workspace" && g.TargetID == account.ID && g.UserID == p.User.ID && time.Now().Before(g.Expires) {
				roles = append(roles, g.Role)
			}
		}
		sort.Strings(roles)
		roles = slices.Compact(roles)
		memberships = append(memberships, map[string]any{"id": p.User.ID + "/" + account.ID, "status": "accepted", "account": account, "roles": roles})
	}
	return memberships, 200, nil
}

func (s *Server) cfAccountDetails(st *domain.State, p authorization.Principal, r *http.Request) (any, int, error) {
	t, err := s.OrgTarget(st, r)
	if err != nil {
		return nil, 0, err
	}
	if err := s.Require(st, p, r, t.Kind+".read", t); err != nil {
		var problem *domain.APIError
		if errors.As(err, &problem) && problem.HTTPStatus() == 403 {
			return nil, 0, domain.NotFound()
		}
		return nil, 0, err
	}
	if t.Kind == "workspace" {
		w := st.Workspaces[t.ID]
		return cfAccount{w.ID, w.Name, "standard"}, 200, nil
	}
	o := st.Organizations[t.ID]
	return cfAccount{o.ID, o.Name, "standard"}, 200, nil
}

func (s *Server) cfAccountUpdate(st *domain.State, p authorization.Principal, r *http.Request) (any, int, error) {
	t, err := s.OrgTarget(st, r)
	if err != nil {
		return nil, 0, err
	}
	if t.Kind != "workspace" {
		return nil, 0, domain.NotFound()
	}
	if err := s.Require(st, p, r, "workspace.update", t); err != nil {
		return nil, 0, err
	}
	var input struct {
		ID   string          `json:"id"`
		Name string          `json:"name"`
		Type json.RawMessage `json:"type,omitempty"`
	}
	if err := s.body(r, &input); err != nil {
		return nil, 0, err
	}
	if input.ID != t.ID || strings.TrimSpace(input.Name) == "" || len(input.Name) > 65 {
		return nil, 0, domain.Invalid("INVALID_REQUEST", "Supply the Account ID and a name between 1 and 65 bytes")
	}
	if accountType := bytes.TrimSpace(input.Type); len(accountType) > 0 && !bytes.Equal(accountType, []byte(`"standard"`)) {
		var defaults map[string]json.RawMessage
		if err := json.Unmarshal(accountType, &defaults); err != nil || defaults == nil || len(defaults) > 0 {
			return nil, 0, domain.Invalid("INVALID_REQUEST", "Only the standard Account type is supported")
		}
	}
	w, err := s.IAM().UpdateWorkspace(st, t.ID, st.Workspaces[t.ID].Revision, input.Name, nil)
	if err != nil {
		return nil, 0, err
	}
	audit.Record(st, p, r.Header.Get("X-Krun-Request-ID"), "workspace.update", t.ID, true)
	return cfAccount{w.ID, w.Name, "standard"}, 200, nil
}

func (s *Server) cfVerifyAccountToken(st *domain.State, p authorization.Principal, r *http.Request) (any, int, error) {
	if p.Key == nil || p.Key.ScopeKind != "workspace" || p.Key.Workspace != r.PathValue("workspace") {
		return nil, 0, domain.Forbidden()
	}
	return s.cfVerifyToken(st, p, r)
}

func (s *Server) cfAccountMembers(st *domain.State, p authorization.Principal, r *http.Request) (any, int, error) {
	t, err := s.OrgTarget(st, r)
	if err != nil {
		return nil, 0, err
	}
	if t.Kind != "workspace" {
		return nil, 0, domain.NotFound()
	}
	if err := s.Require(st, p, r, "workspace.member.manage", t); err != nil {
		return nil, 0, err
	}
	type member struct {
		ID     string              `json:"id"`
		Email  string              `json:"email"`
		Status string              `json:"status"`
		Roles  []map[string]string `json:"roles"`
		User   map[string]string   `json:"user"`
	}
	makeMember := func(id, user, role, status string) member {
		u := st.Users[user]
		return member{
			ID: id, Email: u.Email, Status: status,
			Roles: []map[string]string{{"id": role, "name": role}},
			User:  map[string]string{"id": u.ID, "email": u.Email, "first_name": u.Name},
		}
	}
	items := []member{}
	for _, m := range st.WorkspaceMembers {
		if m.Workspace == t.ID {
			items = append(items, makeMember(m.User, m.User, m.Role, "accepted"))
		}
	}
	for _, in := range st.WorkspaceInvitations {
		if in.Workspace == t.ID && time.Now().Before(in.Expires) {
			items = append(items, makeMember(in.ID, in.User, in.Role, "pending"))
		}
	}
	if id := r.PathValue("member"); id != "" {
		for _, m := range items {
			if m.ID == id {
				return m, 200, nil
			}
		}
		return nil, 0, domain.NotFound()
	}
	if status := r.URL.Query().Get("status"); status != "" {
		items = slices.DeleteFunc(items, func(m member) bool { return m.Status != status })
	}
	slices.SortFunc(items, func(a, b member) int { return strings.Compare(a.ID, b.ID) })
	return items, 200, nil
}
