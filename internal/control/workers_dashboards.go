package control

import (
	"net/http"
	"net/url"

	"github.com/krun-dev/krun/internal/config"
)

func (s *Server) workerMetrics(st *State, p Principal, r *http.Request) (any, int, error) {
	return s.workerDashboard(st, p, r, s.Config.WorkerMetrics)
}

func (s *Server) workerLogs(st *State, p Principal, r *http.Request) (any, int, error) {
	return s.workerDashboard(st, p, r, s.Config.WorkerLogs)
}

func (s *Server) workerDashboard(st *State, p Principal, r *http.Request, dashboardConfig *config.WorkerDashboardConfig) (any, int, error) {
	ref := workerRef(r)
	target, err := s.workerApplication(r).WorkerCollectionTarget(st, ref, "worker.read", p)
	if err != nil {
		return nil, 0, err
	}
	var out struct {
		DashboardURL string `json:"dashboard_url,omitempty"`
	}
	if dashboardConfig != nil {
		base, err := url.Parse(dashboardConfig.GrafanaURL)
		if err != nil {
			return nil, 0, err
		}
		dashboard := base.JoinPath("d", dashboardConfig.DashboardUID)
		// Both dashboards filter on the namespace stored in the runtime version.
		dashboard.RawQuery = url.Values{
			"var-organization": {ref.RuntimeNamespace()},
			"var-worker":       {target.ID},
		}.Encode()
		out.DashboardURL = dashboard.String()
	}
	return out, http.StatusOK, nil
}
