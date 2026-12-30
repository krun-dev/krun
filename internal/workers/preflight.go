package workers

import (
	"fmt"
	"strings"

	"github.com/krun-dev/krun/internal/artifact"
	"github.com/krun-dev/krun/internal/domain"
)

type BindingCheck struct {
	artifact.BindingRequirement
	Status string `json:"status"`
}

type PreflightResult struct {
	Ready  bool           `json:"ready"`
	Checks []BindingCheck `json:"checks"`
}

func (check BindingCheck) blocksPublish() bool {
	return check.Status != "matched" && check.Status != "manual"
}

func Preflight(requirements []artifact.BindingRequirement, env domain.WorkerEnvironment) PreflightResult {
	result := PreflightResult{Ready: true, Checks: []BindingCheck{}}
	for _, req := range requirements {
		name := req.Name
		var ok bool
		status := ""
		switch req.Kind {
		case "vars":
			_, ok = env.Variables[name]
			ok = ok || env.SecretVersions[name] != ""
		case "hyperdrive":
			ok = env.HyperdriveBindings[name] != ""
		case "r2_buckets":
			_, ok = env.R2Bindings[name]
		case "services":
			binding, found := env.ServiceBindings[name]
			ok = found
			// Older manifests only declared a binding name. New builds explicitly
			// identify the default export so a named target cannot pass by mistake.
			if found && req.Entrypoint != "" {
				actual := binding.Entrypoint
				if actual == "" {
					actual = "default"
				}
				if actual != req.Entrypoint {
					status = "mismatch"
				}
			}
		case "version_metadata":
			ok = env.VersionMetadata == name
		case "env":
			status = "manual"
		default:
			status = "unsupported"
		}
		if status == "" {
			status = "missing"
			if ok {
				status = "matched"
			}
		}
		check := BindingCheck{req, status}
		if check.blocksPublish() {
			result.Ready = false
		}
		result.Checks = append(result.Checks, check)
	}
	return result
}

func checkVersionBindings(code artifact.WorkerCode, v domain.WorkerVersion) error {
	report := Preflight(code.Requirements, domain.WorkerEnvironment{
		Variables: v.Variables, SecretVersions: v.SecretVersions,
		R2Bindings: v.R2Bindings, HyperdriveBindings: v.HyperdriveBindings,
		ServiceBindings: v.ServiceBindings, VersionMetadata: v.VersionMetadata,
	})
	if report.Ready {
		return nil
	}
	var failures []string
	for _, check := range report.Checks {
		if check.blocksPublish() {
			failures = append(failures, check.Kind+"."+check.Name+" ("+check.Status+")")
			if len(failures) == 6 {
				break
			}
		}
	}
	return fmt.Errorf("Wrangler preflight failed: %s", strings.Join(failures, ", "))
}
