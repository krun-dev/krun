package config

import "testing"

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
