package config

import (
	"regexp"
	"strings"
	"testing"
)

func TestGatewayRequestTimeoutValidation(t *testing.T) {
	for _, tc := range []struct {
		input int
		want  int
		bad   bool
	}{
		{input: 0, want: 15},
		{input: 300, want: 300},
		{input: -1, bad: true},
		{input: 3601, bad: true},
	} {
		cfg := WorkersConfig{GatewayRequestTimeoutSeconds: tc.input}
		err := cfg.Validate()
		if tc.bad {
			if err == nil || !strings.Contains(err.Error(), "gateway request timeout") {
				t.Fatalf("timeout %d: expected validation error, got %v", tc.input, err)
			}
		} else if cfg.GatewayRequestTimeoutSeconds != tc.want {
			t.Fatalf("timeout %d: got %d, want %d", tc.input, cfg.GatewayRequestTimeoutSeconds, tc.want)
		}
	}
}

func TestGatewayExternalSchemeValidation(t *testing.T) {
	dns := regexp.MustCompile("^[a-z0-9.-]+$")
	for _, tc := range []struct {
		scheme string
		want   string
		bad    bool
	}{
		{scheme: "", want: "https"},
		{scheme: "HTTPS", want: "https"},
		{scheme: "http", want: "http"},
		{scheme: "ftp", bad: true},
	} {
		cfg := WorkersConfig{
			Gateways: []WorkerGateway{{ID: "gw", Name: "gw", Namespace: "kgateway-system", Section: "http", Scheme: tc.scheme}},
			Domains:  []WorkerDomain{{ID: "d", Types: []WorkerDomainType{WorkerDomainDefault}, Domain: "workers.example.com", Gateway: "gw"}},
		}
		err := cfg.ValidateCatalog(dns)
		if tc.bad {
			if err == nil || !strings.Contains(err.Error(), "scheme") {
				t.Fatalf("scheme %q: expected error, got %v", tc.scheme, err)
			}
		} else {
			if err != nil {
				t.Fatalf("scheme %q: unexpected error %v", tc.scheme, err)
			}
			if got := cfg.Gateways[0].ExternalScheme(); got != tc.want {
				t.Fatalf("scheme %q: got %q, want %q", tc.scheme, got, tc.want)
			}
		}
	}
}
