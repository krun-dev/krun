package cfcompat

import (
	"encoding/json"
	"net/http"

	"github.com/krun-dev/krun/internal/authorization"
	"github.com/krun-dev/krun/internal/domain"
	workerapp "github.com/krun-dev/krun/internal/workers"
)

type samplingSettings struct {
	Enabled      *bool    `json:"enabled"`
	SamplingRate *float64 `json:"head_sampling_rate"`
}

type scriptSettingsInput struct {
	Tags          *[]string         `json:"tags"`
	Logpush       bool              `json:"logpush"`
	Consumers     []json.RawMessage `json:"tail_consumers"`
	Observability struct {
		samplingSettings
		RedactQueryString bool `json:"redact_query_string"`
		Logs              struct {
			samplingSettings
			InvocationLogs *bool    `json:"invocation_logs"`
			Persist        *bool    `json:"persist"`
			Destinations   []string `json:"destinations"`
		} `json:"logs"`
		Traces struct {
			samplingSettings
			Persist      *bool    `json:"persist"`
			Destinations []string `json:"destinations"`
		} `json:"traces"`
	} `json:"observability"`
}

func scriptSettingsView(settings domain.WorkerScriptSettings) map[string]any {
	enabled := settings.Enabled == nil || *settings.Enabled
	rate := 1.0
	if settings.SamplingRate != nil {
		rate = *settings.SamplingRate
	}
	logs := map[string]any{"enabled": enabled, "head_sampling_rate": rate}
	return map[string]any{"tags": append([]string{}, settings.Tags...), "observability": map[string]any{"enabled": enabled, "head_sampling_rate": rate, "logs": logs}, "logpush": false, "tail_consumers": []any{}}
}

func (s *Server) patchScriptSettings(st *domain.State, p authorization.Principal, r *http.Request) (any, int, error) {
	target, err := s.WorkerTarget(st, r, "production", "worker.publish", p)
	if err != nil {
		return nil, 0, err
	}
	var in scriptSettingsInput
	if err = s.body(r, &in); err != nil {
		return nil, 0, err
	}
	obs := in.Observability
	if in.Logpush || len(in.Consumers) > 0 || (obs.Traces.Enabled != nil && *obs.Traces.Enabled) {
		return nil, 0, domain.Problem(422, "UNSUPPORTED_SETTING", "Logpush, Tail Consumers and traces are unavailable")
	}
	// Wrangler sends defaults even for disabled traces. Accept those fields
	// without silently claiming support for alternate log sinks or policies.
	if len(obs.Logs.Destinations) != 0 || len(obs.Traces.Destinations) != 0 {
		return nil, 0, domain.Problem(422, "UNSUPPORTED_SETTING", "Custom observability destinations are unavailable")
	}
	if obs.RedactQueryString || (obs.Logs.InvocationLogs != nil && !*obs.Logs.InvocationLogs) || (obs.Logs.Persist != nil && !*obs.Logs.Persist) {
		return nil, 0, domain.Problem(422, "UNSUPPORTED_SETTING", "Query redaction and disabling invocation logs or log persistence are unavailable")
	}
	for _, rate := range []*float64{obs.SamplingRate, obs.Logs.SamplingRate, obs.Traces.SamplingRate} {
		if rate != nil && (*rate < 0 || *rate > 1) {
			return nil, 0, domain.Invalid("INVALID_REQUEST", "head_sampling_rate must be between 0 and 1")
		}
	}
	patch := workerapp.ScriptSettingsPatch{Tags: in.Tags, Enabled: obs.Enabled, SamplingRate: obs.SamplingRate}
	if obs.Logs.Enabled != nil {
		patch.Enabled = obs.Logs.Enabled
	}
	if obs.Logs.SamplingRate != nil {
		patch.SamplingRate = obs.Logs.SamplingRate
	}
	settings, err := s.Application(r).UpdateScriptSettings(st, p, target, patch)
	return scriptSettingsView(settings), 200, err
}
