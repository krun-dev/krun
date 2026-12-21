package config

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestGitHubProxyMainConfig(t *testing.T) {
	setExampleCredentials(t)
	t.Setenv("KRUN_DATABASE_URL", "postgres://fixture/krun_test")
	for _, raw := range []string{"", "http://127.0.0.1:3128", "https://proxy.example.com/"} {
		t.Setenv("KRUN_REPO_GITHUB_PROXY_URL", raw)
		c, err := LoadConfig(filepath.Join("..", "..", "config", "example.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		seen := false
		for _, p := range c.Workers.RepositoryProviders {
			want := ""
			if p.Type == "github" {
				seen = true
				want = raw
			}
			if p.GitHubProxyURL != want {
				t.Fatalf("wrong proxy for %s", p.ID)
			}
		}
		if !seen {
			t.Fatal("example missing github")
		}
	}
}

func TestGitHubProxyRejectsInvalidConfig(t *testing.T) {
	for _, raw := range []string{"socks5://proxy.example.com", "https://", "http://proxy.example.com:0", "http://proxy.example.com:99999", "http://proxy.example.com/path", "http://proxy.example.com?secret", "https://foo#secret", "http://user:secret@proxy.example.com"} {
		p := WorkerRepositoryProvider{ID: "github", Type: "github", GitHubProxyURL: raw}
		cfg := WorkersConfig{RepositoryProviders: []WorkerRepositoryProvider{p}}
		if err := cfg.ValidateRepositoryProviders(); err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatalf("expected redacted configuration error for %q", raw)
		}
	}
	cfg := WorkersConfig{RepositoryProviders: []WorkerRepositoryProvider{{ID: "gitlab", Type: "gitlab", GitHubProxyURL: "https://proxy.example.com"}}}
	if err := cfg.ValidateRepositoryProviders(); err == nil {
		t.Fatal("GitLab accepted GitHub-only proxy")
	}
}
