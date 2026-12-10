package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkerLogReceiverConfig(t *testing.T) {
	cases := []struct {
		name      string
		value     *WorkerLogReceiverConfig
		wantError bool
	}{
		{"disabled", nil, false},
		{"internal service", &WorkerLogReceiverConfig{Address: "logs.example.svc:8080", SecretName: "log-auth"}, false},
		{"missing port", &WorkerLogReceiverConfig{Address: "logs.example.svc", SecretName: "log-auth"}, true},
		{"bad port", &WorkerLogReceiverConfig{Address: "logs.example.svc:65536", SecretName: "log-auth"}, true},
		{"bad host", &WorkerLogReceiverConfig{Address: "http://example:80", SecretName: "log-auth"}, true},
		{"bad secret", &WorkerLogReceiverConfig{Address: "logs.example.svc:8080", SecretName: "INVALID"}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.value.validate()
			if (err != nil) != tc.wantError {
				t.Fatalf("validate() = %v, want error %v", err, tc.wantError)
			}
		})
	}
}

func TestLoadWorkerLogOTLPAddress(t *testing.T) {
	setExampleCredentials(t)
	t.Setenv("KRUN_DATABASE_URL", "postgres://fixture/krun_test")
	example, err := os.ReadFile(filepath.Join("..", "..", "config", "example.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	const exampleLine = "  # worker_log_otlp_address: vlinsert.example.svc:9428"
	for _, tc := range []struct{ address, errorField string }{
		{"vlinsert.example.svc:9428", ""},
		{"https://vlinsert.example.svc:9428", "worker_log_otlp_address"},
		{"vlinsert.example.svc:9428\n  worker_log_receiver:\n    address: logs.example.svc:8080\n    secret_name: log-auth", "configure only one"},
	} {
		path := filepath.Join(t.TempDir(), "dev.yaml")
		raw := strings.Replace(string(example), exampleLine, "  worker_log_otlp_address: "+tc.address, 1)
		if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadConfig(path)
		if tc.errorField != "" {
			if err == nil || !strings.Contains(err.Error(), tc.errorField) {
				t.Fatalf("expected %q error, got %v", tc.errorField, err)
			}
		} else if err != nil || cfg.Workers.WorkerLogOTLPAddress != tc.address {
			t.Fatalf("OTLP address did not load: %v", err)
		}
	}
}

func TestLoadWorkerLogQueryURL(t *testing.T) {
	setExampleCredentials(t)
	t.Setenv("KRUN_DATABASE_URL", "postgres://fixture/krun_test")
	example, err := os.ReadFile(filepath.Join("..", "..", "config", "example.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"http://vlselect.example.svc:9428", "http://user:pass@vlselect.example.svc:9428"} {
		path := filepath.Join(t.TempDir(), "dev.yaml")
		raw := strings.Replace(string(example), "  # worker_log_query_url: http://vlselect.example.svc:9428", "  worker_log_query_url: "+target, 1)
		if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadConfig(path)
		if strings.Contains(target, "@") {
			if err == nil || !strings.Contains(err.Error(), "workers.worker_log_query_url") {
				t.Fatalf("expected rejection for credentials, got %v", err)
			}
		} else if err != nil || cfg.Workers.WorkerLogQueryURL != target {
			t.Fatalf("expected log query URL to load, got %v", err)
		}
	}
}
