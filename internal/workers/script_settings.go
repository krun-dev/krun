package workers

import (
	"math"
	"strings"

	"github.com/krun-dev/krun/internal/authorization"
	"github.com/krun-dev/krun/internal/domain"
)

type ScriptSettingsPatch struct {
	Tags         *[]string
	Enabled      *bool
	SamplingRate *float64
}

func (s *Service) UpdateScriptSettings(st *domain.State, p authorization.Principal, t authorization.Target, patch ScriptSettingsPatch) (domain.WorkerScriptSettings, error) {
	ws := s.WorkerView(st, t)
	settings := ws.ScriptSettings
	if patch.Tags != nil {
		if len(*patch.Tags) > 64 {
			return settings, domain.Invalid("INVALID_REQUEST", "At most 64 script tags are allowed")
		}
		seen := map[string]bool{}
		for _, tag := range *patch.Tags {
			if len(tag) > 256 || strings.TrimSpace(tag) == "" || strings.ContainsAny(tag, "\r\n\x00") || seen[tag] {
				return settings, domain.Invalid("INVALID_REQUEST", "Invalid or duplicate script tag")
			}
			seen[tag] = true
		}
		settings.Tags = append([]string(nil), (*patch.Tags)...)
	}
	if patch.Enabled != nil {
		settings.Enabled = patch.Enabled
	}
	if patch.SamplingRate != nil {
		if math.IsNaN(*patch.SamplingRate) || *patch.SamplingRate < 0 || *patch.SamplingRate > 1 {
			return settings, domain.Invalid("INVALID_REQUEST", "head_sampling_rate must be between 0 and 1")
		}
		settings.SamplingRate = patch.SamplingRate
	}
	ws.ScriptSettings = settings
	st.Workers.Workers[t.ID] = ws
	s.audit(st, p, "workers.script-settings.update", t.ID, true)
	return settings, nil
}
