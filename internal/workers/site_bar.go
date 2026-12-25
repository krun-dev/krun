package workers

import (
	"github.com/krun-dev/krun/internal/authorization"
	"github.com/krun-dev/krun/internal/domain"
)

type SiteBarUpdate struct {
	Enabled          *bool `json:"enabled"`
	ExpectedRevision *int  `json:"expected_revision"`
}

type SiteBarView struct {
	GuideURL         string `json:"guide_url"`
	GloballyDisabled bool   `json:"globally_disabled"`
	Enabled          bool   `json:"enabled"`
	AutoHideSeconds  int    `json:"auto_hide_seconds"`
	Revision         int    `json:"revision"`
	CanManage        bool   `json:"can_manage"`
}

func (s *Service) siteBarView(st *domain.State, p authorization.Principal, t authorization.Target, ws domain.Worker) SiteBarView {
	decision, err := authorization.Authorize(st, p, "worker.update", t)
	current := st.GlobalSiteBar
	if current.GuideURL == "" {
		current.GuideURL = s.Config.Workers.SiteBarGuideURL
	}
	if current.AutoHideSeconds == 0 {
		current.AutoHideSeconds = s.Config.Workers.SiteBarAutoHideSeconds
	}
	return SiteBarView{GloballyDisabled: current.Disabled, Enabled: !ws.SiteBarDisabled, AutoHideSeconds: current.AutoHideSeconds, GuideURL: current.GuideURL,
		Revision: ws.DomainsRevision, CanManage: err == nil && decision.Allowed}
}

func (s *Service) WorkerSiteBar(st *domain.State, p authorization.Principal, t authorization.Target, in *SiteBarUpdate) (SiteBarView, error) {
	ws := s.WorkerView(st, t)
	if in == nil {
		return s.siteBarView(st, p, t, ws), nil
	}
	if in.Enabled == nil || in.ExpectedRevision == nil {
		return SiteBarView{}, domain.Invalid("SITE_BAR_INVALID", "enabled and expected_revision are required")
	}
	if *in.ExpectedRevision != ws.DomainsRevision {
		return SiteBarView{}, domain.Conflict("REVISION_CONFLICT", "Worker routing configuration changed")
	}
	disabled := !*in.Enabled
	if ws.SiteBarDisabled != disabled {
		ws = s.Worker(st, t)
		ws.SiteBarDisabled = disabled
		ws.DomainsRevision++
		st.Workers.Workers[t.ID] = ws
		s.audit(st, p, "workers.site-bar.update", t.ID, true)
	}
	return s.siteBarView(st, p, t, ws), nil
}
