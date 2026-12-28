package cfcompat

import (
	"net/http"
	"slices"
	"strings"

	"github.com/krun-dev/krun/internal/authorization"
	"github.com/krun-dev/krun/internal/config"
	"github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/securetoken"
	"github.com/krun-dev/krun/internal/storage"
)

type hostnameZone struct {
	ID      string              `json:"id"`
	Name    string              `json:"name"`
	Status  string              `json:"status"`
	Account map[string]string   `json:"account"`
	Suffix  config.WorkerDomain `json:"-"`
}

func ZoneID(org, suffix string) string {
	return securetoken.Digest(org + "\x00" + suffix)[:32]
}

func (s *Server) hostnameZones(st *domain.State, p authorization.Principal, r *http.Request) ([]hostnameZone, error) {
	filter := r.URL.Query().Get("account.id")
	if account := accountID(r); account != "" {
		filter = account
	} else if filter != "" {
		// Wrangler accepts either an organization ID or its short name as
		// account_id and sends that value during Zone discovery as well.
		lookup := r.Clone(r.Context())
		lookup.SetPathValue("account", filter)
		if err := s.ResolveAccount(lookup); err != nil {
			return nil, err
		}
		filter = accountID(lookup)
	}
	name := strings.ToLower(r.URL.Query().Get("name"))
	out := []hostnameZone{}
	include := func(kind, id, label string) error {
		if filter != "" && filter != id {
			return nil
		}
		target, err := authorization.Resolve(st, kind, id, "global")
		if err != nil {
			return err
		}
		read, err := authorization.Authorize(st, p, "worker.hostname.read", target)
		if err != nil {
			return err
		}
		for _, suffix := range s.Config.Workers.Domains {
			if !read.Allowed {
				if kind != "workspace" || !suffix.Allows(config.WorkerDomainApplication) {
					continue
				}
				target.ZoneID = ZoneID(id, suffix.ID)
				scoped, err := authorization.Authorize(st, p, "worker.hostname.read", target)
				if err != nil {
					return err
				}
				if !scoped.Allowed {
					continue
				}
			}
			if name != "" && name != suffix.Domain {
				continue
			}
			if !suffix.Allows(config.WorkerDomainCustom) && !suffix.Allows(config.WorkerDomainApplication) && r.PathValue("zone") == "" {
				continue
			}
			out = append(out, hostnameZone{ZoneID(id, suffix.ID), suffix.Domain, "active", map[string]string{"id": id, "name": label}, suffix})
		}
		return nil
	}
	for _, workspace := range st.Workspaces {
		if err := include("workspace", workspace.ID, workspace.Name); err != nil {
			return nil, err
		}
	}
	for _, org := range st.Organizations {
		if err := include("organization", org.ID, org.Name); err != nil {
			return nil, err
		}
	}
	slices.SortFunc(out, func(a, b hostnameZone) int { return strings.Compare(a.ID, b.ID) })
	return out, nil
}

func (s *Server) cfHostnameZones(st *domain.State, p authorization.Principal, r *http.Request) (any, int, error) {
	zones, err := s.hostnameZones(st, p, r)
	return zones, http.StatusOK, err
}

func (s *Server) cfHostnameZone(st *domain.State, p authorization.Principal, r *http.Request) (hostnameZone, error) {
	zones, err := s.hostnameZones(st, p, r)
	if err != nil {
		return hostnameZone{}, err
	}
	for _, zone := range zones {
		if zone.ID == r.PathValue("zone") {
			account := zone.Account["id"]
			if workspace, ok := st.Workspaces[account]; ok {
				r.SetPathValue("org", workspace.Organization)
				r.SetPathValue("workspace", workspace.ID)
			} else {
				r.SetPathValue("org", account)
			}
			return zone, nil
		}
	}
	return hostnameZone{}, domain.NotFound()
}

func (s *Server) cfGetHostnameZone(st *domain.State, p authorization.Principal, r *http.Request) (any, int, error) {
	zone, err := s.cfHostnameZone(st, p, r)
	return zone, http.StatusOK, err
}

func (s *Server) withHostnameTargets(r *http.Request, p authorization.Principal, fn func(*domain.State) (any, int, error)) (any, int, error) {
	ctx, err := s.Store.WorkspaceWriteContext(r.Context(), r.PathValue("workspace"), r.PathValue("org"))
	if err != nil {
		return nil, 0, err
	}
	*r = *r.WithContext(ctx)
	key := ""
	if p.Key != nil {
		key = p.Key.ID
	}
	ctx = storage.WithReadScope(ctx, storage.ReadScope{
		User: p.User.ID, Key: key, Organization: r.PathValue("org"), Workspace: r.PathValue("workspace"), Kind: "worker",
		Summary: true, WorkerHostnameTargets: true,
	})
	var out any
	var status int
	err = s.Store.Mutate(ctx, storage.PartitionAll, 0, func(st *domain.State) error {
		var err error
		out, status, err = fn(st)
		return err
	})
	return out, status, err
}
