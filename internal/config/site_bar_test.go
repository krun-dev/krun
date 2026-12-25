package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSiteBarConfig(t *testing.T) {
	setExampleCredentials(t)
	t.Setenv("KRUN_DATABASE_URL", "postgres://fixture/krun_test")
	raw, err := os.ReadFile("../../config/example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for setting, want := range map[string]int{"": 30, "site_bar_auto_hide_seconds: 12": 12, "site_bar_auto_hide_seconds: -1": -1, "site_bar_guide_url: javascript:bad": -1} {
		path := filepath.Join(t.TempDir(), "settings.yaml")
		if err := os.WriteFile(path, []byte(strings.Replace(string(raw), "site_bar_auto_hide_seconds: 30", setting, 1)), 0600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadConfig(path)
		if want < 0 {
			if err == nil {
				t.Errorf("accepted %q", setting)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Workers.SiteBarAutoHideSeconds != want || cfg.Workers.SiteBarGuideURL != cfg.PublicURL+"/docs/" {
			t.Fatal(setting)
		}
	}
}
