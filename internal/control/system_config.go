package control

import (
	"errors"
	"net/http"
	"slices"

	"github.com/krun-dev/krun/internal/adapters/runtimebundle"
	"github.com/krun-dev/krun/internal/iam"
)

type systemConfigView struct {
	Workers    *workersConfigView    `json:"workers"`
	Deployment *deploymentConfigView `json:"deployment,omitempty"`
}

type workersConfigView struct {
	RuntimePools       []runtimePoolConfigView `json:"runtime_pools"`
	ValidatorPool      string                  `json:"validator_pool,omitempty"`
	RuntimeAPIOverride bool                    `json:"runtime_api_override"`
	BuilderMode        string                  `json:"builder_mode"`
	PreviewLimit       int                     `json:"preview_limit"`
}

type runtimePoolConfigView struct {
	ID                  string   `json:"id"`
	Default             bool     `json:"default"`
	Access              []string `json:"access"`
	PrivateEgress       string   `json:"private_egress"`
	PublicEgress        string   `json:"public_egress"`
	ValidatorConfigured bool     `json:"validator_configured"`
	NetworkProfiles     []string `json:"network_profiles"`
	ManifestsConfigured bool     `json:"manifests_configured,omitempty"`
}

type deploymentConfigView struct {
	RuntimeReplicas   int `json:"runtime_replicas"`
	ValidatorReplicas int `json:"validator_replicas"`
}

func (s *Server) systemConfig(st *State, p Principal, r *http.Request) (any, int, error) {
	if err := s.require(st, p, r, "system.config.read", systemTarget()); err != nil {
		return nil, 0, err
	}
	return describeSystemConfig(s.Config), http.StatusOK, nil
}

func (s *Server) systemRuntimePoolManifests(st *State, p Principal, r *http.Request) (any, int, error) {
	if err := s.require(st, p, r, "system.config.read", systemTarget()); err != nil {
		return nil, 0, err
	}

	manifests, err := runtimebundle.RenderPoolManifests(s.Config, r.PathValue("pool"))
	switch {
	case errors.Is(err, runtimebundle.ErrPoolNotFound):
		return nil, 0, problem(404, "RESOURCE_NOT_FOUND", err.Error())
	case errors.Is(err, runtimebundle.ErrPoolDeploymentNotConfigured):
		return nil, 0, problem(409, "RUNTIME_POOL_DEPLOYMENT_NOT_CONFIGURED", err.Error())
	case err != nil:
		return nil, 0, err
	default:
		return manifests, http.StatusOK, nil
	}
}

// Project approved fields from the effective configuration. Do not serialize
// config structs or arbitrary label/selector values across this boundary.
func describeSystemConfig(c Config) systemConfigView {
	var view systemConfigView
	w := c.Workers
	if w == nil {
		return view
	}

	profilesByPool := make(map[string][]string)
	for _, profile := range w.ConfiguredNetworkProfiles() {
		for _, pool := range w.PoolsForProfile(profile.ID) {
			profilesByPool[pool.ID] = append(profilesByPool[pool.ID], profile.ID)
		}
	}

	workers := &workersConfigView{
		RuntimePools:       make([]runtimePoolConfigView, 0, len(w.ConfiguredRuntimePools())),
		ValidatorPool:      w.ValidatorPool,
		RuntimeAPIOverride: w.RuntimeAPIURL != "",
		BuilderMode:        w.BuilderMode,
		PreviewLimit:       w.PreviewLimit,
	}
	for _, pool := range w.ConfiguredRuntimePools() {
		profiles := profilesByPool[pool.ID]
		slices.Sort(profiles)
		workers.RuntimePools = append(workers.RuntimePools, runtimePoolConfigView{
			ID:                  pool.ID,
			Default:             pool.Default,
			Access:              pool.Access,
			PrivateEgress:       pool.PrivateEgress,
			PublicEgress:        pool.PublicEgress,
			ValidatorConfigured: pool.ValidatorService != "",
			NetworkProfiles:     append([]string{}, profiles...),
			ManifestsConfigured: pool.Deployment != nil,
		})
	}
	view.Workers = workers
	if d := c.Deployment; d != nil {
		view.Deployment = &deploymentConfigView{
			RuntimeReplicas:   d.RuntimeReplicas,
			ValidatorReplicas: d.ValidatorReplicas,
		}
	}
	return view
}

func (s *Server) systemSiteBar(st *State, p Principal, r *http.Request) (any, int, error) {
	action := "system.config.read"
	if r.Method == http.MethodPut {
		action = "system.configure"
	}
	if err := s.require(st, p, r, action, systemTarget()); err != nil {
		return nil, 0, err
	}
	if r.Method == http.MethodPut {
		var input iam.SiteBarUpdate
		if err := body(r, &input); err != nil {
			return nil, 0, err
		}
		before := st.GlobalSiteBar
		if err := s.iam().UpdateSiteBar(st, input); err != nil {
			return nil, 0, err
		}
		if before != st.GlobalSiteBar {
			action := "system.site-bar.update"
			if before.Disabled != st.GlobalSiteBar.Disabled {
				action = "system.site-bar.enable"
				if st.GlobalSiteBar.Disabled {
					action = "system.site-bar.disable"
				}
			}
			s.audit(st, p, r, action, "system", true)
		}
	}
	current := st.GlobalSiteBar
	decision, err := Authorize(st, p, "system.configure", systemTarget())
	defaultURL, defaultSeconds := s.Config.PublicURL+"/docs/", 30
	if w := s.Config.Workers; w != nil {
		if w.SiteBarGuideURL != "" {
			defaultURL = w.SiteBarGuideURL
		}
		if w.SiteBarAutoHideSeconds > 0 {
			defaultSeconds = w.SiteBarAutoHideSeconds
		}
	}
	return map[string]any{
		"enabled": !current.Disabled, "revision": current.Revision, "can_manage": err == nil && decision.Allowed,
		"guide_url": current.GuideURL, "auto_hide_seconds": current.AutoHideSeconds,
		"default_guide_url": defaultURL, "default_auto_hide_seconds": defaultSeconds,
	}, http.StatusOK, nil
}
