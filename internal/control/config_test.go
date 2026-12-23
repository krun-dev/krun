package control

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	identityprovider "github.com/krun-dev/krun/internal/adapters/identity"
	appconfig "github.com/krun-dev/krun/internal/config"
	"github.com/krun-dev/krun/internal/configfile"
)

func TestLoadYAMLProviderDefaultsAndOverrides(t *testing.T) {
	t.Setenv("TEST_SSO_SECRET", "test-only")
	t.Setenv("KRUN_DATABASE_URL", "postgres://ignored/other")
	raw := `public_url: http://127.0.0.1:5173
development: true
db: postgres://test-only/krun_test
providers:
  - id: github
    source_id: github-test
    type: github
    client_id: test-client
    client_secret: ${TEST_SSO_SECRET}
  - id: gitlab
    source_id: gitlab-test
    type: gitlab
    base_url: https://gitlab.example.com
    client_id: test-client
    client_secret: ${TEST_SSO_SECRET}
  - id: gitlab-api
    source_id: gitlab-api-test
    type: gitlab
    base_url: https://gitlab.example.com
    client_id: test-client
    client_secret: ${TEST_SSO_SECRET}
    scopes: [api]
  - id: oidc
    source_id: oidc-test
    type: oidc
    issuer: https://sso.example.com
    client_id: test-client
    client_secret: ${TEST_SSO_SECRET}
    organization_sync:
      directory_namespace: company
      organization:
        id_claim: org_id
        name_claim: org_name
        full_name_claim: org_chain
  - id: custom
    source_id: custom-test
    type: oauth2
    client_id: test-client
    client_secret: ${TEST_SSO_SECRET}
    authorize_url: https://sso.example.com/authorize
    token_url: https://sso.example.com/token
    userinfo_url: https://sso.example.com/user
    subject_path: data.id
    userinfo:
      method: POST
      body:
        include_profile: true
      success:
        path: code
        equals: 0
`
	path := filepath.Join(t.TempDir(), "server.yaml")
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := appconfig.LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if d := c.Providers[3].Directory; d == nil || d.Organization.FullNameClaim != "org_chain" {
		t.Fatal("organization full name claim not loaded")
	}
	if c.DB != "postgres://test-only/krun_test" {
		t.Fatal("db did not use the YAML value")
	}
	for i, want := range [][]string{
		{"read:user"},
		{"read_user"},
		{"api"},
		{
			"openid",
			"profile",
			"email",
		},
		nil,
	} {
		if !reflect.DeepEqual(c.Providers[i].Scopes, want) || c.Providers[i].Registration != "invite_only" {
			t.Fatalf("incorrect provider defaults: %d", i)
		}
	}
	custom := c.Providers[4]
	if custom.UserInfo.Success.Equals != json.Number("0") || custom.UserInfo.Body["include_profile"] != true {
		t.Fatal("userinfo configuration types changed")
	}
	for name, data := range map[string]string{
		"legacy.json":    raw,
		"legacy-db.yaml": strings.Replace(raw, "db: postgres://test-only/krun_test", "database_url_env: KRUN_DATABASE_URL", 1),
		"unknown.yaml":   raw + "unknown_field: true\n",
		"duplicate.yaml": raw + "public_url: http://localhost:5173\n",
		"nested.yaml":    strings.Replace(raw, "client_id: test-client", "client_id: test-client\n    client_secret_env: LEGACY_SECRET", 1),
	} {
		p := filepath.Join(filepath.Dir(path), name)
		if err := os.WriteFile(p, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := appconfig.LoadConfig(p); err == nil {
			t.Fatalf("invalid config accepted: %s", name)
		}
	}
}

func TestYAMLServerExamples(t *testing.T) {
	setExampleCredentials(t)
	t.Setenv("KRUN_DATABASE_URL", "postgres://test-only/krun_test")
	for _, name := range []string{
		"KRUN_GITHUB_SECRET",
		"KRUN_GITLAB_SECRET",
		"KRUN_OIDC_SECRET",
		"KRUN_ALIYUN_SECRET",
		"KRUN_COMPANY_SECRET",
	} {
		t.Setenv(name, "test-only")
	}
	t.Setenv("KRUN_SMTP_PASSWORD", "test-only")
	t.Setenv("KRUN_REPO_GITHUB_APP_SLUG", "test-app")
	t.Setenv("KRUN_REPO_GITHUB_CLIENT_ID", "test-app-client")
	t.Setenv("KRUN_REPO_GITHUB_CLIENT_SECRET", "test-app-secret")
	for _, name := range []string{"example.yaml"} {
		t.Run(name, func(t *testing.T) {
			loaded, err := appconfig.LoadConfig(filepath.Join("..", "..", "config", name))
			if err != nil {
				t.Fatal(err)
			}
			if !loaded.OrganizationSelfService {
				t.Fatal("example should enable organization self-service")
			}
		})
	}
	t.Run("GitHub App configuration", func(t *testing.T) {
		loaded, err := appconfig.LoadConfig(filepath.Join("..", "..", "config", "example.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		for _, provider := range loaded.Workers.RepositoryProviders {
			if provider.Type == "github" {
				oauth := (&Server{Config: loaded}).repositoryOAuthConfig(provider)
				if provider.GitHubAppSlug != "test-app" || oauth == nil || len(oauth.Scopes) != 0 {
					t.Fatal("GitHub App must use its configured permissions")
				}
				return
			}
		}
		t.Fatal("missing GitHub provider")
	})
	// Validate every template while enabled, so disabled examples cannot hide
	// invalid endpoints, missing credentials or SMTP fields.
	c, err := appconfig.LoadConfig(filepath.Join("..", "..", "config", "example.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	enabled := true
	for i := range c.Providers {
		if c.Providers[i].IsEnabled() {
			t.Fatalf("example source %s should require explicit opt-in", c.Providers[i].ID)
		}
		if c.Providers[i].Type != "dev" {
			c.Providers[i].Enabled = &enabled
		}
	}
	if err := c.Validate(); err != nil {
		t.Fatal("enabled production examples:", err)
	}
	c.Development = true
	c.Listen = "127.0.0.1:8080"
	c.InternalListen = "127.0.0.1:8081"
	c.PublicURL = "http://127.0.0.1:5173"
	for i := range c.Providers {
		c.Providers[i].Enabled = &enabled
	}
	if err := c.Validate(); err != nil {
		t.Fatal("enabled development examples:", err)
	}
	t.Run("disabled sources need no optional secrets", func(t *testing.T) {
		for _, name := range []string{
			"KRUN_GITHUB_SECRET",
			"KRUN_GITLAB_SECRET",
			"KRUN_OIDC_SECRET",
			"KRUN_ALIYUN_SECRET",
			"KRUN_COMPANY_SECRET",
			"KRUN_SMTP_PASSWORD",
		} {
			t.Setenv(name, "")
		}
		if _, err := appconfig.LoadConfig(filepath.Join("..", "..", "config", "example.yaml")); err != nil {
			t.Fatal(err)
		}
	})
}

func TestDevelopmentRequiresPostgres(t *testing.T) {
	c := appconfig.Config{
		Development: true,
		PublicURL:   "http://127.0.0.1:8080",
		DB:          "postgres://test-only/krun_test",
	}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{"", "  ", "postgres://user:PRIVATE_PASSWORD%@db.example.com/krun"} {
		c.DB = invalid
		err := c.Validate()
		if err == nil {
			t.Fatal("invalid db accepted")
		}
		if strings.Contains(err.Error(), "PRIVATE_PASSWORD") {
			t.Fatal("database credentials exposed in diagnostic")
		}
	}
	c.DB = "postgres://test-only/krun_test"
	var decoded appconfig.Config
	if err := configfile.Decode("server.yaml", []byte("data_file: .data/control.json\n"), &decoded); err == nil {
		t.Fatal("removed data_file setting accepted")
	}
}

func TestUnifiedEnvironmentConfiguration(t *testing.T) {
	const dsn = "postgres://test:PRIVATE_PASSWORD@127.0.0.1:25432/krun_test?sslmode=disable"
	t.Setenv("KRUN_DB_TEST", dsn)
	t.Setenv("KRUN_DB_EMPTY", "")
	t.Setenv("SSO_CLIENT_ID", "test-client")
	t.Setenv("SSO_SECRET", "private-client-secret")
	for _, tc := range []struct {
		name, settings string
		valid          bool
	}{
		{"direct", "db: " + dsn, true},
		{"environment", "db: ${KRUN_DB_TEST}", true},
		{"missing", "", false},
		{"empty-environment", "db: ${KRUN_DB_EMPTY}", false},
		{"legacy-field", "db_env: KRUN_DB_TEST", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "server.yaml")
			raw := "development: true\npublic_url: http://127.0.0.1:8080\n" + tc.settings + "\nproviders:\n  - id: github\n    source_id: github-test\n    type: github\n    client_id: ${SSO_CLIENT_ID}\n    client_secret: ${SSO_SECRET}\n"
			if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
				t.Fatal(err)
			}
			c, err := appconfig.LoadConfig(path)
			if !tc.valid {
				if err == nil {
					t.Fatal("invalid database configuration accepted")
				}
				if strings.Contains(err.Error(), "PRIVATE_PASSWORD") || strings.Contains(err.Error(), "private-client-secret") {
					t.Fatal("credentials exposed")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if c.DB != dsn || c.Providers[0].ClientID != "test-client" || c.Providers[0].ClientSecret != "private-client-secret" {
				t.Fatal("environment values not resolved")
			}
			if err = c.Validate(); err != nil {
				t.Fatal("repeated validation failed", err)
			}
			p, err := identityprovider.New(context.Background(), c, c.Providers[0], nil)
			if err != nil || p.Oauth.ClientSecret != "private-client-secret" {
				t.Fatal("resolved secret did not reach OAuth client")
			}
		})
	}
}

func TestExternalObjectStoreConfiguration(t *testing.T) {
	setExampleCredentials(t)
	t.Setenv("KRUN_DATABASE_URL", "postgres://test-only/krun_test")
	raw, err := os.ReadFile(filepath.Join("..", "..", "config", "example.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	base := string(raw)
	base = strings.Replace(base, "region: us-east-1", "region: cn-beijing", 1)
	base = strings.Replace(base, "addressing_style: auto", "addressing_style: virtual", 1)
	base = strings.Replace(base, "prefix: \"\"", "prefix: dev/run", 1)
	base = strings.Replace(base, "bucket_mode: managed", "bucket_mode: external", 1)
	base = strings.Replace(base, "    # runtime_endpoint:", "    runtime_endpoint:", 1)
	file := filepath.Join(t.TempDir(), "config.yaml")
	if err = os.WriteFile(file, []byte(base), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := appconfig.LoadConfig(file)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Workers.ArtifactStorage.Region != "cn-beijing" || cfg.Workers.ArtifactStorage.Prefix != "dev/run" || cfg.Workers.ArtifactStorage.BucketMode != "external" {
		t.Fatalf("object storage config not loaded correctly")
	}
	for _, test := range []struct{ from, to string }{
		{"region: cn-beijing", "region: invalid/region"},
		{"addressing_style: virtual", "addressing_style: invalid"},
		{"bucket_mode: external", "bucket_mode: invalid"},
		{"prefix: dev/run", "prefix: ../other"},
		{"prefix: dev/run", "prefix: .."},
		{"prefix: dev/run", "prefix: /dev/run"},
	} {
		os.WriteFile(file, []byte(strings.Replace(base, test.from, test.to, 1)), 0600)
		if _, err = appconfig.LoadConfig(file); err == nil {
			t.Fatalf("accepted invalid %s", test.to)
		}
	}
}

func TestDevelopmentPublicURLRequiresLoopback(t *testing.T) {
	for _, tc := range []struct {
		origin      string
		development bool
		valid       bool
	}{
		{"https://console.example.com", true, false},
		{"http://console.example.com", true, false},
		{"http://127.0.0.1:8080", true, true},
		{"http://[::1]:8080", true, true},
		{"https://localhost", true, true},
		{"https://console.example.com", false, true},
		{"http://localhost:8080", false, false},
	} {
		cfg := appconfig.Config{
			DB: "postgres://test-only/krun_test", Development: tc.development, PublicURL: tc.origin,
		}
		if err := cfg.Validate(); (err == nil) != tc.valid {
			t.Errorf("Validate development=%v origin=%s: %v", tc.development, tc.origin, err)
		}
	}
}
