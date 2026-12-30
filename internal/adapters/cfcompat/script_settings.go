package cfcompat

import (
	"encoding/json"
	"net/http"

	"github.com/krun-dev/krun/internal/authorization"
	"github.com/krun-dev/krun/internal/domain"
	workerapp "github.com/krun-dev/krun/internal/workers"
)

type logsSettings struct {
	Enabled      *bool    `json:"enabled"`
	SamplingRate *float64 `json:"head_sampling_rate"`
}

type scriptSettingsInput struct {
	Tags          *[]string         `json:"tags"`
	Logpush       bool              `json:"logpush"`
	Consumers     []json.RawMessage `json:"tail_consumers"`
	Observability struct {
		logsSettings
		Logs   logsSettings `json:"logs"`
		Traces struct {
			Enabled bool `json:"enabled"`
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
	if in.Logpush || len(in.Consumers) > 0 || obs.Traces.Enabled {
		return nil, 0, domain.Problem(422, "UNSUPPORTED_SETTING", "Logpush, Tail Consumers and traces are unavailable")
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
