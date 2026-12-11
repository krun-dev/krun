package control

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"slices"

	identityprovider "github.com/krun-dev/krun/internal/adapters/identity"
	appconfig "github.com/krun-dev/krun/internal/config"
	"github.com/krun-dev/krun/internal/domain"
)

type oidcDirectorySettings struct {
	UserIDClaim string                        `json:"user_id_claim"`
	Revision    int                           `json:"revision"`
	Enabled     bool                          `json:"enabled"`
	Settings    appconfig.DirectorySyncConfig `json:"settings"`
}

type oidcDirectoryProvider struct {
	ID            string                `json:"id"`
	Name          string                `json:"name"`
	SourceID      string                `json:"source_id"`
	SignInEnabled bool                  `json:"sign_in_enabled"`
	DirectorySync oidcDirectorySettings `json:"directory_sync"`
}

func (s *Server) readOIDCDirectorySettings(ctx context.Context, p appconfig.ProviderConfig) (oidcDirectorySettings, error) {
	row, err := s.Store.OIDCDirectorySettings(ctx, p.ID, p.Source)
	if err != nil {
		return oidcDirectorySettings{}, err
	}
	settings := oidcDirectorySettings{UserIDClaim: p.OIDCUserIDClaim, Revision: row.Revision, Enabled: row.Enabled}
	if row.Revision != 0 {
		if row.UserIDClaim != nil {
			settings.UserIDClaim = *row.UserIDClaim
		}
		err = json.Unmarshal(row.Settings, &settings.Settings)
		return settings, err
	}
	settings.Settings = appconfig.DirectorySyncConfig{Namespace: p.Source, ClaimsSource: "id_token"}
	if p.Directory != nil {
		settings.Enabled, settings.Settings = true, *p.Directory
	}
	return settings, nil
}

func (s *Server) listOIDCDirectoryProviders(st *State, p Principal, r *http.Request) (any, int, error) {
	if err := s.require(st, p, r, "system.configure", systemTarget()); err != nil {
		return nil, 0, err
	}
	out := []oidcDirectoryProvider{}
	for _, provider := range s.Config.Providers {
		if provider.Type != "oidc" {
			continue
		}
		settings, err := s.readOIDCDirectorySettings(r.Context(), provider)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, oidcDirectoryProvider{
			ID: provider.ID, Name: provider.Name, SourceID: provider.Source,
			SignInEnabled: provider.IsEnabled(), DirectorySync: settings,
		})
	}
	return items(out)
}

func (s *Server) updateOIDCDirectorySettings(st *State, p Principal, r *http.Request) (any, int, error) {
	if err := s.require(st, p, r, "system.configure", systemTarget()); err != nil {
		return nil, 0, err
	}
	id := r.PathValue("provider")
	index := slices.IndexFunc(s.Config.Providers, func(p appconfig.ProviderConfig) bool {
		return p.ID == id && p.Type == "oidc"
	})
	if index < 0 {
		return nil, 0, notFound()
	}
	provider := s.Config.Providers[index]
	var request struct {
		UserIDClaim *string                        `json:"user_id_claim"`
		Revision    *int                           `json:"revision"`
		Enabled     *bool                          `json:"enabled"`
		Settings    *appconfig.DirectorySyncConfig `json:"settings"`
	}
	if err := body(r, &request); err != nil {
		return nil, 0, err
	}
	if request.Revision == nil || request.Enabled == nil || request.Settings == nil {
		return nil, 0, domain.Invalid("INVALID_REQUEST", "Supply revision, enabled and settings")
	}
	in := oidcDirectorySettings{Revision: *request.Revision, Enabled: *request.Enabled, Settings: *request.Settings}
	current, err := s.readOIDCDirectorySettings(r.Context(), provider)
	if err != nil {
		return nil, 0, err
	}
	in.UserIDClaim = current.UserIDClaim
	if request.UserIDClaim != nil {
		in.UserIDClaim = *request.UserIDClaim
	}
	if err := appconfig.ValidateOIDCUserIDClaim("oidc", in.UserIDClaim); err != nil {
		return nil, 0, domain.Invalid("INVALID_REQUEST", err.Error())
	}
	if in.Revision != current.Revision {
		return nil, 0, domain.Conflict("REVISION_CONFLICT", "OIDC directory settings changed")
	}
	if in.Revision >= math.MaxInt32 {
		return nil, 0, domain.Conflict("REVISION_CONFLICT", "OIDC directory settings revision limit reached")
	}
	if in.Settings.Namespace != "" && in.Settings.Namespace != current.Settings.Namespace {
		return nil, 0, domain.Invalid("INVALID_REQUEST", "Directory namespace cannot be changed")
	}
	in.Settings.Namespace = current.Settings.Namespace
	if err := appconfig.ValidateDirectorySync("oidc", &in.Settings); err != nil {
		return nil, 0, domain.Invalid("INVALID_REQUEST", err.Error())
	}
	if in.Enabled {
		org, workspace := in.Settings.Organization, in.Settings.Workspace
		hasOrganization := org.IDClaim != "" || org.FixedID != ""
		if !hasOrganization && workspace.IDClaim == "" && workspace.FixedID == "" {
			return nil, 0, domain.Invalid("INVALID_REQUEST", "Directory sync requires an organization or Workspace mapping")
		}
		if workspace.AutoCreate && !hasOrganization {
			return nil, 0, domain.Invalid("INVALID_REQUEST", "Automatic Workspace creation requires an organization mapping")
		}
		if org.AutoCreate && org.NameClaim == "" || workspace.AutoCreate && workspace.NameClaim == "" {
			return nil, 0, domain.Invalid("INVALID_REQUEST", "Automatic creation requires a display name claim")
		}
	}
	raw, err := json.Marshal(in.Settings)
	if err != nil {
		return nil, 0, err
	}
	in.Revision = s.iam().SetOIDCDirectorySettings(st, domain.OIDCDirectorySettings{
		OIDCDirectoryRevision: domain.OIDCDirectoryRevision{ProviderID: id, SourceID: provider.Source, Revision: in.Revision},
		Enabled:               in.Enabled, Settings: raw, UserIDClaim: &in.UserIDClaim,
	})
	s.audit(st, p, r, "oidc.directory.configure", id, true)
	return in, http.StatusOK, nil
}

func (s *Server) providerWithDirectorySettings(ctx context.Context, p *identityprovider.Provider) (*identityprovider.Provider, *domain.OIDCDirectoryRevision, error) {
	if p.Config.Type != "oidc" {
		return p, nil, nil
	}
	settings, err := s.readOIDCDirectorySettings(ctx, p.Config)
	if err != nil {
		return nil, nil, err
	}
	effective := *p
	effective.Config.Directory = nil
	effective.Config.OIDCUserIDClaim = settings.UserIDClaim
	if settings.Enabled {
		effective.Config.Directory = &settings.Settings
	}
	revision := &domain.OIDCDirectoryRevision{ProviderID: p.Config.ID, SourceID: p.Config.Source, Revision: settings.Revision}
	return &effective, revision, nil
}
