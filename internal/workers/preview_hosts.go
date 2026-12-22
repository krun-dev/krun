package workers

import (
	"context"
	"regexp"
	"slices"
	"strings"

	appconfig "github.com/krun-dev/krun/internal/config"
	"github.com/krun-dev/krun/internal/domain"
)

type customPreviewDomain struct {
	host   string
	public bool
}

// Separate deployment hostnames from mutable Preview names, including names
// already present before custom Preview URLs were introduced.
var previewDeploymentLabel = regexp.MustCompile(`^d-[0-9a-f]{20}-`)

func customPreviewHost(cfg *appconfig.WorkersConfig, base, name, deployment string) string {
	if name == appconfig.WorkerBaseline || name != strings.ToLower(name) ||
		!managedLabel.MatchString(name) || previewDeploymentLabel.MatchString(name) {
		return ""
	}
	if !cfg.CustomDomainPreviewsEnabled() {
		return ""
	}
	if cfg.PreviewMode() == appconfig.PreviewFlat {
		prefix, suffix, ok := strings.Cut(base, ".")
		if !ok || cfg.ReservedPreviewLabel(name) || cfg.ReservedPreviewLabel(prefix) {
			return ""
		}
		if deployment != "" {
			name = DeploymentEnvironment(deployment) + "-" + name
		}
		label := name + "--" + prefix
		host := label + "." + suffix
		if !managedLabel.MatchString(label) || len(host) > domain.RuntimeRouteHostMaxBytes || cfg.ManagedHostReserved(host) {
			return ""
		}
		return host
	}
	label := name
	if deployment != "" {
		prefix := DeploymentEnvironment(deployment) + "-"
		label = prefix + strings.TrimRight(name[:min(len(name), 63-len(prefix))], "-")
	}
	host := label + "." + base
	if len(host) > 253 {
		return ""
	}
	return host
}

// CustomPreviews resolves a batch of environments or deployments with a single
// conflict lookup. The publication transaction rechecks ownership.
type CustomPreviews map[string][]string

func (s *Service) CustomPreviewDomains(ctx context.Context, worker domain.Worker, deployments map[string]domain.WorkerDeployment) (CustomPreviews, error) {
	if !s.Config.Workers.CustomDomainPreviewsEnabled() {
		return nil, nil
	}
	account, err := s.Store.WorkerAccountID(ctx, worker.Worker)
	if err != nil {
		return nil, err
	}
	bindings, err := s.Store.WorkerManagedHostnames(ctx, account, worker.Worker)
	if err != nil {
		return nil, err
	}
	var hosts []string
	for _, item := range s.typedHostnames(bindings, appconfig.WorkerDomainCustom) {
		if len(item.Routes) == 1 && item.Routes[0].PreviewsEnabled &&
			s.Config.Workers.ManagedDomainAllowsWorker(item.SuffixID, worker.NetworkProfile) {
			hosts = append(hosts, item.Host)
		}
	}

	cfg := s.Config.Workers
	out := CustomPreviews{}
	candidates := map[string]string{}
	add := func(name, id string) {
		for _, base := range hosts {
			h := customPreviewHost(cfg, base, name, id)
			if h == "" {
				continue
			}
			key := name + "/" + id
			out[key] = append(out[key], h)
			if cfg.PreviewMode() == appconfig.PreviewFlat {
				candidates[h] = flatPreviewClaim(cfg, h)
			}
		}
	}
	if deployments == nil {
		for name := range worker.Environments {
			add(name, "")
		}
	} else {
		for _, d := range deployments {
			if d.Worker == worker.Worker {
				add(d.Environment, d.ID)
			}
		}
	}
	if len(candidates) > 0 {
		blocked, err := s.Store.UnavailableFlatPreviews(ctx, worker.Worker, candidates)
		if err != nil {
			return nil, err
		}
		for k, urls := range out {
			out[k] = slices.DeleteFunc(urls, func(h string) bool { return blocked[h] })
		}
	}
	return out, nil
}

// Shared suffixes use the same label namespace as default Worker addresses.
// An independent custom suffix only needs to reserve its own hostname.
func flatPreviewClaim(cfg *appconfig.WorkersConfig, host string) string {
	if cfg.PreviewMode() != appconfig.PreviewFlat {
		return ""
	}
	if suffix, ok := cfg.DomainForHost(host); ok && suffix.Allows(appconfig.WorkerDomainDefault) {
		label, _, _ := strings.Cut(host, ".")
		return label
	}
	return host
}

func (c CustomPreviews) Hosts(name, deployment string) []string { return c[name+"/"+deployment] }
