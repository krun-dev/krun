package control

import (
	"net/http"

	"github.com/krun-dev/krun/internal/securetoken"
)

func (s *Server) resolveNativeRoute(r *http.Request) error {
	org := r.PathValue("org")
	if org == "" {
		return nil
	}
	if err := s.resolveOrganizationPath(r, org); err != nil {
		return err
	}
	org = r.PathValue("org")
	if resource := r.PathValue("resource"); resource != "" {
		id, err := s.nativeResourceID(r, org, resourceKind(r), resource)
		if err != nil {
			return err
		}
		r.SetPathValue("resource", id)
	}
	if r.Pattern == "GET /api/v1/orgs/{org}/workers" ||
		r.Pattern == "GET /api/v1/orgs/{org}/workspaces/{workspace}/workers" {
		if locator := r.URL.Query().Get("worker"); locator != "" {
			id, err := s.nativeResourceID(r, org, "worker", locator)
			if err != nil {
				return err
			}
			r.SetPathValue("workerFilter", id)
		}
	}
	return nil
}

func (s *Server) nativeResourceID(r *http.Request, org, kind, ref string) (string, error) {
	id, err := s.Store.ScopedResourceID(r.Context(), org, r.PathValue("workspace"), kind, ref, true)
	if isProblem(err, "RESOURCE_NOT_FOUND") {
		return ref, nil
	}
	return id, err
}

func (s *Server) resolveCloudflareAccount(r *http.Request) error {
	account := r.PathValue("account")
	if account == "" || r.PathValue("org") != "" {
		return nil
	}
	if securetoken.IsID(account, "ws") {
		org, err := s.Store.WorkspaceOrganization(r.Context(), account)
		if err != nil {
			return err
		}
		r.SetPathValue("workspace", account)
		r.SetPathValue("org", org)
		return nil
	}
	return s.resolveOrganizationPath(r, account)
}

// Leave unknown references for the handler to reject after authenticating.
func (s *Server) resolveOrganizationPath(r *http.Request, ref string) error {
	id, err := s.Store.OrganizationID(r.Context(), ref)
	if isProblem(err, "RESOURCE_NOT_FOUND") {
		id, err = ref, nil
	}
	if err == nil {
		r.SetPathValue("org", id)
	}
	return err
}

func workerFilter(r *http.Request) string {
	if id := r.PathValue("workerFilter"); id != "" {
		return id
	}
	return r.URL.Query().Get("worker_id")
}

func resourcePath(st *State, org, collection, locator string) string {
	shortName := st.Organizations[org].ShortName
	if shortName == "" || locator == "" {
		return ""
	}
	return shortName + "/" + collection + "/" + locator
}

func workspaceResourcePath(org, workspace, collection, id string) string {
	return org + "/workspaces/" + workspace + "/" + collection + "/" + id
}

func presentResource(st *State, resource Resource) Resource {
	if resource.Workspace != "" {
		resource.ResourcePath = workspaceResourcePath(resource.Organization, resource.Workspace, resource.Kind+"s", resource.ID)
		return resource
	}
	resource.ResourcePath = resourcePath(st, resource.Organization, resource.Kind+"s", resource.Locator)
	return resource
}

func requestAccountID(r *http.Request) string {
	if workspace := r.PathValue("workspace"); workspace != "" {
		return workspace
	}
	return r.PathValue("org")
}
