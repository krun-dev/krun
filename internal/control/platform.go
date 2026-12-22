package control

import (
	"net/http"
	"strconv"
	"time"

	"github.com/krun-dev/krun/internal/authorization"
	"github.com/krun-dev/krun/internal/storage"
)

func (s *Server) platformReport(st *State, p Principal, r *http.Request) (any, int, error) {
	if err := s.require(st, p, r, "system.inventory.read", systemTarget()); err != nil {
		return nil, 0, err
	}
	report := r.PathValue("report")
	ctx := r.Context()
	switch report {
	case "overview":
		counts, err := s.Store.PlatformOverview(ctx)
		if err != nil {
			return nil, 0, err
		}
		links := map[string]string{}
		if cfg := s.Config.WorkerMetrics; cfg != nil {
			links["runtime"] = cfg.GrafanaURL + "/d/krun-workers-runtime"
			links["usage"] = cfg.GrafanaURL + "/d/krun-platform-usage"
			links["alerts"] = cfg.GrafanaURL + "/alerting/list"
		}
		return map[string]any{"counts": counts, "grafana": links, "time": now()}, 200, nil
	case "info":
		if err := s.require(st, p, r, "system.config.read", systemTarget()); err != nil {
			return nil, 0, err
		}
		stats := s.Store.PoolStats()
		return map[string]any{
			"ready":                     !s.shuttingDown.Load(),
			"uptime_seconds":            int64(time.Since(s.metrics.startedAt).Seconds()),
			"database_connections":      stats.TotalConns,
			"database_in_use":           stats.AcquiredConns,
			"database_max":              stats.MaxConns,
			"object_storage_configured": s.bucketObjects != nil,
			"metrics_configured":        s.Config.WorkerMetrics != nil,
			"logs_configured":           s.Config.WorkerLogs != nil,
			"workers_configured":        s.Config.Workers != nil,
		}, 200, nil
	case "providers":
		if err := s.require(st, p, r, "system.config.read", systemTarget()); err != nil {
			return nil, 0, err
		}
		providers := []map[string]any{}
		for _, provider := range s.Config.Providers {
			ns := ""
			if provider.Directory != nil {
				ns = provider.Directory.Namespace
			}
			providers = append(providers, map[string]any{"id": provider.ID, "name": provider.Name, "type": provider.Type, "enabled": provider.IsEnabled(), "source": provider.Source, "namespace": ns, "claim": provider.OIDCUserIDClaim})
		}
		return items(providers)
	}
	options, err := workerListOptions(r)
	if err != nil {
		return nil, 0, err
	}
	offset := 0
	if options.after != "" {
		offset, err = strconv.Atoi(options.after)
		if err != nil || offset < 0 || offset > 10000000 {
			return nil, 0, problem(422, "PAGE_INVALID", "Invalid offset")
		}
	}
	month := now().UTC().Format("2006-01")
	if value := r.URL.Query().Get("month"); value != "" {
		month = value
	}
	start, err := time.Parse("2006-01", month)
	if err != nil {
		return nil, 0, problem(422, "INVALID_REQUEST", "Use YYYY-MM")
	}
	var from *time.Time
	if raw := r.URL.Query().Get("from"); raw != "" {
		at, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			return nil, 0, problem(422, "INVALID_REQUEST", "Use RFC3339 timestamps")
		}
		from = &at
	}
	category := r.URL.Query().Get("category")
	if category != "" && (report != "activity" || category != "build" && category != "release") {
		return nil, 0, problem(422, "INVALID_REQUEST", "Use build or release on activity reports")
	}
	out, err := s.Store.PlatformReport(ctx, storage.PlatformQuery{
		Report: report, Search: options.search, Limit: options.limit, Offset: offset,
		Status: r.URL.Query().Get("status"), Month: start, From: from, Category: category,
	})
	return out, 200, err
}

func (s *Server) setPlatformLimits(st *State, p Principal, r *http.Request) (any, int, error) {
	if err := s.require(st, p, r, "system.configure", systemTarget()); err != nil {
		return nil, 0, err
	}
	var input struct {
		Workers  *int   `json:"workers"`
		Buckets  *int   `json:"buckets"`
		Active   *int   `json:"active_builds"`
		Bytes    *int64 `json:"artifact_bytes"`
		Revision *int   `json:"revision"`
	}
	if err := body(r, &input); err != nil {
		return nil, 0, err
	}
	if input.Workers == nil || input.Buckets == nil || input.Active == nil || input.Bytes == nil || input.Revision == nil {
		return nil, 0, problem(422, "INVALID_REQUEST", "All limits and revision required")
	}
	org := r.PathValue("organization")
	limits, err := s.Store.SetPlatformLimits(r.Context(), org, storage.PlatformLimits{
		Workers: *input.Workers, Buckets: *input.Buckets, ActiveBuilds: *input.Active,
		ArtifactBytes: *input.Bytes, Revision: *input.Revision,
	})
	if err != nil {
		return nil, 0, err
	}
	s.audit(st, p, r, "organization.limits.update", org, true)
	return limits, 200, nil
}

func (s *Server) diagnoseUser(st *State, p Principal, r *http.Request) (any, int, error) {
	if err := s.require(st, p, r, "system.role.read", systemTarget()); err != nil {
		return nil, 0, err
	}
	var in struct {
		User        string `json:"user_id"`
		Kind        string `json:"resource_kind"`
		ID          string `json:"resource_id"`
		Action      string `json:"action"`
		Environment string `json:"environment"`
	}
	if err := body(r, &in); err != nil {
		return nil, 0, err
	}
	u, ok := st.Users[in.User]
	if !ok {
		return nil, 0, notFound()
	}
	target, err := authorization.ResolveReference(st, in.Kind, in.ID, in.Environment)
	if err != nil {
		return nil, 0, err
	}
	s.audit(st, p, r, "system.permission.diagnose", u.ID, true)
	if u.Status != "active" || !s.sourceEnabled(u.Source) {
		return authorization.Decision{Reason: "USER_DISABLED"}, 200, nil
	}
	if !authorization.SourceAllowed(st, u, target.Organization) {
		return authorization.Decision{Reason: "SOURCE_NOT_ALLOWED"}, 200, nil
	}
	if authorization.AccessBlocked(st, u.ID, target.Organization, target.Workspace) {
		return authorization.Decision{Reason: "ACCESS_BLOCKED"}, 200, nil
	}
	decision, err := authorization.Authorize(st, Principal{User: u, Kind: "session"}, in.Action, target)
	return decision, 200, err
}
