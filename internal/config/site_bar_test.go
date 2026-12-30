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

func TestSiteBarDevelopmentHTTP(t *testing.T) {
	setExampleCredentials(t)
	t.Setenv("KRUN_DATABASE_URL", "postgres://fixture/krun_test")
	raw, err := os.ReadFile("../../config/example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	dev := strings.NewReplacer(
		"0.0.0.0:8080", "127.0.0.1:8080",
		"0.0.0.0:8081", "127.0.0.1:8081",
		"public_url: https://console.example.com", "public_url: http://127.0.0.1:4380",
		"development: false", "development: true",
	).Replace(string(raw))
	for guide, want := range map[string]string{
		"":                            "https://github.com/krun-dev/krun",
		"https://guide.example.com/":  "https://guide.example.com/",
		"http://127.0.0.1:4380/docs/": "",
	} {
		path := filepath.Join(t.TempDir(), "development.yaml")
		cfgText := strings.Replace(dev, "# site_bar_guide_url: https://example.com/docs/", "site_bar_guide_url: "+guide, 1)
		if err := os.WriteFile(path, []byte(cfgText), 0600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadConfig(path)
		if want == "" {
			if err == nil || !strings.Contains(err.Error(), "site_bar_guide_url") {
				t.Fatalf("expected invalid guide URL, got %v", err)
			}
		} else if err != nil || cfg.Workers.SiteBarGuideURL != want {
			t.Fatalf("guide %q: expected %q, err=%v", guide, want, err)
		}
	}
}
