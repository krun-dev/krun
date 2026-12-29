package config

import (
	"encoding/json"
	"fmt"
	"regexp"
	slices "slices"
	"strings"

	workerartifact "github.com/krun-dev/krun/internal/artifact"
)

const (
	PreviewSubdomain = "subdomain"
	PreviewFlat      = "flat"
	PreviewDisabled  = "disabled"
)

// PreviewMode also handles configurations constructed without calling Validate.
func (c *WorkersConfig) PreviewMode() string {
	if c.CustomDomainPreviewMode == "" {
		return PreviewSubdomain
	}
	return c.CustomDomainPreviewMode
}

func (c *WorkersConfig) CustomDomainPreviewsEnabled() bool { return c.PreviewMode() != PreviewDisabled }

// Reserve the separator only for newly chosen DNS labels. Existing names remain addressable.
func (c *WorkersConfig) ReservedPreviewLabel(label string) bool {
	return c != nil && c.PreviewMode() == PreviewFlat && strings.Contains(label, "--")
}

// selectPoolForWorker uses rendezvous hashing so adding or removing a pool
// only moves the services whose winner changes. The result is persisted as a
// placement; this function is also useful for repairing a missing placement.
func (c *WorkersConfig) SelectPoolForWorker(profileID, workerID string) (WorkerRuntimePool, bool) {
	pools := c.PoolsForProfile(profileID)
	if len(pools) == 0 {
		return WorkerRuntimePool{}, false
	}
	best, bestScore := pools[0], ""
	for _, pool := range pools {
		score := workerartifact.BytesDigest([]byte(profileID + "\x00" + workerID + "\x00" + pool.ID))
		if score > bestScore {
			best, bestScore = pool, score
		}
	}
	return best, true
}

// validateCatalog normalises and checks the Gateway and domain lists. Gateways
// come first so domains can reference them by id.
func (c *WorkersConfig) ValidateCatalog(dns *regexp.Regexp) error {
	if len(c.Gateways) == 0 {
		return fmt.Errorf("Workers gateways required")
	}
	seenGateway := map[string]bool{}
	for i := range c.Gateways {
		g := &c.Gateways[i]
		if g.ID == "" {
			return fmt.Errorf("Workers gateway id required")
		}
		if seenGateway[g.ID] {
			return fmt.Errorf("duplicate Workers gateway id: %s", g.ID)
		}
		seenGateway[g.ID] = true
		if g.Namespace == "" {
			g.Namespace = "kgateway-system"
		}
		if g.Section == "" {
			g.Section = g.ID
		}
		g.Scheme = strings.ToLower(strings.TrimSpace(g.Scheme))
		if g.Scheme != "" && g.Scheme != "https" && g.Scheme != "http" {
			return fmt.Errorf("invalid Workers gateway %s scheme: %s", g.ID, g.Scheme)
		}
		for _, v := range []string{g.Name, g.Namespace, g.Section} {
			if !dns.MatchString(v) {
				return fmt.Errorf("invalid Workers gateway %s", g.ID)
			}
		}
	}
	if len(c.Domains) == 0 {
		return fmt.Errorf("Workers domains required")
	}
	seenDomain, seenID := map[string]bool{}, map[string]bool{}
	for i := range c.Domains {
		d := &c.Domains[i]
		if d.ID == "" {
			return fmt.Errorf("Workers domain id required")
		}
		if seenID[d.ID] {
			return fmt.Errorf("duplicate Workers domain id: %s", d.ID)
		}
		seenID[d.ID] = true
		if !dns.MatchString(d.Domain) {
			return fmt.Errorf("invalid Workers domain: %s", d.Domain)
		}
		if d.Domain != strings.ToLower(d.Domain) {
			return fmt.Errorf("invalid Workers domain: %s", d.Domain)
		}
		if seenDomain[d.Domain] {
			return fmt.Errorf("duplicate Workers domain: %s", d.Domain)
		}
		seenDomain[d.Domain] = true
		if !seenGateway[d.Gateway] {
			return fmt.Errorf("Workers domain %s references unknown gateway %q", d.ID, d.Gateway)
		}
		if d.Access == "" {
			d.Access = "public"
		}
		if d.Access != "public" && d.Access != "private" {
			return fmt.Errorf("Workers domain %s access must be public or private", d.ID)
		}
		if err := ValidateWorkerLabels(d.Labels); err != nil {
			return fmt.Errorf("Workers domain %s labels: %w", d.ID, err)
		}
		if len(d.Types) == 0 {
			return fmt.Errorf("Workers domain %s requires at least one type", d.ID)
		}
		slices.Sort(d.Types)
		for i, kind := range d.Types {
			switch kind {
			case WorkerDomainDefault, WorkerDomainCustom, WorkerDomainApplication:
			default:
				return fmt.Errorf("Workers domain %s has unknown type %q", d.ID, kind)
			}
			if i > 0 && d.Types[i-1] == kind {
				return fmt.Errorf("Workers domain %s has duplicate type %q", d.ID, kind)
			}
		}
		if d.Allows(WorkerDomainDefault) {
			if d.StaticDomain == "" {
				d.StaticDomain = "static." + d.Domain
			}
			if !dns.MatchString(d.StaticDomain) {
				return fmt.Errorf("invalid Workers static domain for %s", d.ID)
			}
		} else {
			if d.StaticDomain != "" {
				return fmt.Errorf("Workers domain %s can set static_domain only with type worker_default", d.ID)
			}
			if d.Default {
				return fmt.Errorf("Workers domain %s can set default only with type worker_default", d.ID)
			}
		}
		for _, host := range d.ReservedHosts {
			if host != strings.ToLower(host) || !dns.MatchString(host) || !strings.HasSuffix(host, "."+d.Domain) {
				return fmt.Errorf("invalid reserved host for Workers domain %s", d.ID)
			}
		}
	}
	for i, d := range c.Domains {
		for _, other := range c.Domains[i+1:] {
			if strings.HasSuffix(d.Domain, "."+other.Domain) || strings.HasSuffix(other.Domain, "."+d.Domain) {
				return fmt.Errorf("Workers domain suffixes %s and %s overlap", d.ID, other.ID)
			}
		}
	}
	if len(c.Domains) == 1 && c.Domains[0].Allows(WorkerDomainDefault) {
		c.Domains[0].Default = true
	}
	return nil
}

func (g WorkerGateway) ExternalScheme() string {
	if strings.EqualFold(strings.TrimSpace(g.Scheme), "http") {
		return "http"
	}
	return "https"
}

func (d WorkerDomain) Allows(kind WorkerDomainType) bool {
	return slices.Contains(d.Types, kind)
}

// gateway returns the configured Gateway instance by id.
func (c *WorkersConfig) Gateway(id string) (WorkerGateway, bool) {
	if c == nil {
		return WorkerGateway{}, false
	}
	for _, g := range c.Gateways {
		if g.ID == id {
			return g, true
		}
	}
	return WorkerGateway{}, false
}

// domain returns the configured domain entry by id.
func (c *WorkersConfig) Domain(id string) (WorkerDomain, bool) {
	if c == nil {
		return WorkerDomain{}, false
	}
	for _, d := range c.Domains {
		if d.ID == id {
			return d, true
		}
	}
	return WorkerDomain{}, false
}

// DomainForHost finds the exact configured suffix after one DNS label.
func (c *WorkersConfig) DomainForHost(host string) (WorkerDomain, bool) {
	_, suffix, ok := strings.Cut(host, ".")
	if c != nil && ok {
		for _, d := range c.Domains {
			if d.Domain == suffix {
				return d, true
			}
		}
	}
	return WorkerDomain{}, false
}

// DefaultDomains returns the Worker default suffixes selected for new environments.
func (c *WorkersConfig) DefaultDomains() []string {
	out := []string{}
	if c == nil {
		return out
	}
	fallback := ""
	for _, d := range c.Domains {
		if !d.Allows(WorkerDomainDefault) {
			continue
		}
		if fallback == "" {
			fallback = d.ID
		}
		if d.Default {
			out = append(out, d.ID)
		}
	}
	if len(out) == 0 && fallback != "" {
		out = append(out, fallback)
	}
	return out
}

// hostFor derives the route host for one environment under one domain suffix.
// Every domain of an environment shares the same label, so a service keeps one
// identity; only the DNS suffix differs, and the suffix decides which Gateway
// instance serves the host.
func HostFor(slug, env, suffix string) string {
	if slug == "" || env == "" || suffix == "" {
		return ""
	}
	label := slug
	if env != WorkerBaseline {
		label = env + "-" + slug
	}
	if len(label) > 63 || len(label)+1+len(suffix) > 253 {
		return ""
	}
	return label + "." + suffix
}

// A service has one durable baseline ("production") plus any number of
// short-lived preview environments identified by a slug.
const WorkerBaseline = "production"

var workerPreviewLabel = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)

func WorkerEnvValid(v string) bool { return v == WorkerBaseline || WorkerPreviewValid(v) }

func WorkerPreviewValid(v string) bool {
	return v != WorkerBaseline && v != "global" && v != "development" && workerPreviewLabel.MatchString(v)
}

func WorkerTerminal(v string) bool {
	return slices.Contains([]string{"succeeded", "failed", "available", "superseded"}, v)
}

func WorkerOperationAction(kind string) string {
	if kind == "secret" || kind == "version-url" {
		return "worker.publish"
	}
	return "worker." + kind
}

func WorkerVariablesValid(vars map[string]any) bool {
	if len(vars) > 32 {
		return false
	}
	size := 0
	re := regexp.MustCompile(`^[A-Za-z_$][A-Za-z0-9_$]{0,127}$`)
	for k, v := range vars {
		if !re.MatchString(k) || strings.HasPrefix(k, "KRUN_") {
			return false
		}
		raw, err := json.Marshal(v)
		if err != nil {
			return false
		}
		size += len(k) + len(raw)
	}
	return size <= 16<<10
}

func (c *WorkersConfig) ManagedHostReserved(host string) bool {
	label, _, _ := strings.Cut(host, ".")
	if strings.HasPrefix(label, "xn--") {
		return true
	}
	for _, suffix := range c.Domains {
		if host == suffix.Domain || host == suffix.StaticDomain ||
			slices.Contains(suffix.ReservedHosts, host) {
			return true
		}
	}
	return false
}

// WorkerNameReserved prevents default hosts from shadowing platform-owned hosts.
func (c *WorkersConfig) WorkerNameReserved(name string) bool {
	if c.ReservedPreviewLabel(name) {
		return true
	}
	if c == nil {
		return false
	}
	for _, suffix := range c.Domains {
		if suffix.Allows(WorkerDomainDefault) && c.ManagedHostReserved(name+"."+suffix.Domain) {
			return true
		}
	}
	return false
}

func (c *WorkersConfig) ManagedDomainAllowsWorker(suffixID, profileID string) bool {
	profile, ok := c.NetworkProfile(profileID)
	if !ok {
		return false
	}
	for _, suffix := range c.DomainsForProfile(profile) {
		if suffix.ID == suffixID {
			return true
		}
	}
	return false
}
