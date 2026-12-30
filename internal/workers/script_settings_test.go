package workers

import (
	"math"
	"testing"

	"github.com/krun-dev/krun/internal/authorization"
	"github.com/krun-dev/krun/internal/config"
	"github.com/krun-dev/krun/internal/domain"
)

func TestScriptSettingsRejectNaN(t *testing.T) {
	rate := math.NaN()
	st := &domain.State{}
	svc := Service{Config: &config.Config{Workers: &config.WorkersConfig{}}}
	_, err := svc.UpdateScriptSettings(st, authorization.Principal{}, authorization.Target{ID: "test"}, ScriptSettingsPatch{SamplingRate: &rate})
	if err == nil || len(st.Workers.Workers) != 0 {
		t.Fatal("NaN sampling rate accepted")
	}
}
