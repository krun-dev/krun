package control

import (
	"net"
	"net/url"
	"strings"

	"github.com/krun-dev/krun/internal/config"
)

func (s *Server) consoleContentSecurityPolicy() string {
	return s.consolePolicyWithImage("")
}

func (s *Server) consolePolicyWithImage(image string) string {
	images := "'self' data:"
	if image != "" {
		images += " " + image
	}
	sources := []string{"'self'"}
	seen := map[string]bool{}
	if s.Config.Workers != nil && s.Config.Workers.ObjectStorage != nil {
		for _, store := range s.Config.Workers.ObjectStorage.Stores {
			u, err := url.Parse(store.TransferEndpoint())
			if err != nil {
				continue
			}
			if store.AddressingStyle == "virtual" {
				host := store.Bucket + "." + u.Hostname()
				if u.Port() != "" {
					host = net.JoinHostPort(host, u.Port())
				}
				u.Host = host
			}
			origin := u.Scheme + "://" + u.Host
			if !strings.ContainsAny(origin, "'; \t\r\n") && !seen[origin] {
				seen[origin] = true
				sources = append(sources, origin)
			}
		}
	}
	frame := ""
	frameSources := []string{"'self'"}
	frameSeen := map[string]bool{}
	for _, dashboard := range []*config.WorkerDashboardConfig{s.Config.WorkerMetrics, s.Config.WorkerLogs} {
		if dashboard == nil {
			continue
		}
		u, err := url.Parse(dashboard.GrafanaURL)
		if err != nil || u.Host == "" {
			continue
		}
		origin := u.Scheme + "://" + u.Host
		if !frameSeen[origin] {
			frameSources = append(frameSources, origin)
			frameSeen[origin] = true
		}
	}
	if len(frameSources) > 1 {
		frame = "frame-src " + strings.Join(frameSources, " ") + "; "
	}
	return "default-src 'self'; script-src 'self'; style-src 'self'; img-src " + images + "; connect-src " + strings.Join(sources, " ") + "; " + frame + "frame-ancestors 'none'; base-uri 'self'; form-action 'self'"
}
