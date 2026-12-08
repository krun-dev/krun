package config

import (
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
)

const (
	DefaultWorkerMetricsDashboard = "krun-worker-metrics"
	DefaultWorkerLogsDashboard    = "krun-worker-logs"
)

type WorkerDashboardConfig struct {
	GrafanaURL   string `json:"grafana_url"`
	DashboardUID string `json:"dashboard_uid"`
}

func (c *WorkerDashboardConfig) validate(development bool, key, defaultUID string) error {
	if c == nil {
		return nil
	}
	c.GrafanaURL = strings.TrimRight(strings.TrimSpace(c.GrafanaURL), "/")
	u, err := url.Parse(c.GrafanaURL)
	if err != nil || u.Hostname() == "" || u.User != nil ||
		strings.ContainsAny(u.Host, `*'";`) || strings.ContainsAny(c.GrafanaURL, "?#") {
		return fmt.Errorf("%s.grafana_url must be an absolute URL without credentials, query or fragment", key)
	}
	if u.Port() != "" {
		port, err := strconv.Atoi(u.Port())
		if err != nil || port < 1 || port > 65535 {
			return fmt.Errorf("%s.grafana_url has an invalid port", key)
		}
	}
	loopback := strings.EqualFold(u.Hostname(), "localhost") || net.ParseIP(u.Hostname()).IsLoopback()
	if u.Scheme != "https" && !(development && u.Scheme == "http" && loopback) {
		return fmt.Errorf("%s.grafana_url requires HTTPS or development loopback HTTP", key)
	}
	if c.DashboardUID == "" {
		c.DashboardUID = defaultUID
	}
	if len(c.DashboardUID) > 40 || !Slug.MatchString(c.DashboardUID) {
		return fmt.Errorf("%s.dashboard_uid must be a Grafana dashboard UID", key)
	}
	return nil
}
