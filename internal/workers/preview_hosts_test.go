package workers

import (
	"strings"
	"testing"

	appconfig "github.com/krun-dev/krun/internal/config"
)

func TestCustomPreviewHostModes(t *testing.T) {
	cfg := &appconfig.WorkersConfig{Domains: []appconfig.WorkerDomain{{Domain: "example.org", ReservedHosts: []string{"reserved--demo.example.org"}}}}
	base := "demo.example.org"
	if got := customPreviewHost(cfg, base, "dev", ""); got != "dev.demo.example.org" {
		t.Fatal(got)
	}
	cfg.CustomDomainPreviewMode = appconfig.PreviewFlat
	for _, tc := range []struct{ name, base, id, want string }{
		{"dev", base, "", "dev--demo.example.org"},
		{"dev", base, "dep-123", DeploymentEnvironment("dep-123") + "-dev--demo.example.org"},
		{"production", base, "", ""}, {"reserved", base, "", ""}, {"bad--name", base, "", ""}, {"dev", "old--name.example.org", "", ""},
		{strings.Repeat("a", 57), base, "", strings.Repeat("a", 57) + "--demo.example.org"},
		{strings.Repeat("a", 58), base, "", ""}, {strings.Repeat("a", 57), base, "dep-123", ""},
	} {
		if got := customPreviewHost(cfg, tc.base, tc.name, tc.id); got != tc.want {
			t.Errorf("%+v: got %q", tc, got)
		}
	}
	cfg.CustomDomainPreviewMode = appconfig.PreviewDisabled
	if got := customPreviewHost(cfg, base, "dev", ""); got != "" {
		t.Fatal(got)
	}
}
