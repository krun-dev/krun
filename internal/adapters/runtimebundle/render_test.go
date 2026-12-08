package runtimebundle

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/krun-dev/krun/internal/config"
)

func TestRenderedServingAndValidatorStartInRealWorkerd(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(root, "workers", "runtime", "node_modules", ".bin", "workerd")
	if _, err := os.Stat(binary); err != nil {
		t.Skip("install workers/runtime dependencies for actual workerd render validation")
	}
	for _, validator := range []bool{false, true} {
		t.Run(fmt.Sprintf("validator=%t", validator), func(t *testing.T) {
			var requests atomic.Int32
			epoch := strings.Repeat("a", 32)
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				if strings.Contains(r.URL.Path, "/changes") {
					w.Header().Set("X-Krun-Config-Epoch", epoch)
					w.WriteHeader(204)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"pool":"internal-a","config_epoch":"`+epoch+`","config_revision":1,"lazy_routes":true,"routes":[],"versions":{}}`)
			}))
			defer backend.Close()
			cfg := &config.WorkersConfig{
				ArtifactStorage: config.WorkerArtifactStorageConfig{
					Region:        "us-east-1",
					ConfigBaseURL: backend.URL + "/config",
				},

				ObjectStorage: &config.WorkerObjectStorageConfig{
					Stores: []config.WorkerObjectStore{
						{
							ID:              "data",
							Endpoint:        "https://storage.example.com",
							Bucket:          "fixture-data",
							AddressingStyle: "virtual",
						},
					},
				},
				Domains: []config.WorkerDomain{
					{
						Types: []config.WorkerDomainType{config.WorkerDomainDefault}, StaticDomain: "static.example.com",
						Access: "private",
					},
				},
			}
			if validator {
				cfg.RuntimeAPIURL = "https://runtime.example.test"
			}
			cfg.WorkerLogReceiver = &config.WorkerLogReceiverConfig{Address: "logs.example.test:8080", SecretName: "test-log-auth"}
			cfg.ProtectedEgressCIDRs = []string{"192.0.2.0/24", "192.0.0.0/8"}
			pool := config.WorkerRuntimePool{ID: "internal-a", Access: []string{"private"}, PublicEgress: "direct", PrivateEgress: "direct"}
			text, err := Render(cfg, pool, strings.TrimPrefix(backend.URL, "http://"), []string{
				"127.0.0.1/32",
			}, validator)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(text, `name = "PUBLIC_EGRESS"`) == validator {
				t.Fatal("public egress must be available only in serving workerd")
			}
			if strings.Contains(text, `name = "HYPERDRIVE_DIRECT_EGRESS"`) == validator {
				t.Fatal("database egress must be available only in serving workerd")
			}
			if !validator && !strings.Contains(text, `allow = ["public","10.0.0.0/8","100.64.0.0/10","172.16.0.0/12","fc00::/7"]`) {
				t.Fatal("database egress must match the pool policy")
			}
			if !validator && !strings.Contains(text, `deny = ["192.0.2.0/24","192.0.0.0/8","local"`) {
				t.Fatal("egress does not block deployment-owned or local addresses")
			}
			directory := t.TempDir()
			for _, name := range []string{
				"pod/name",
				"pod/uid",
				"secrets/KRUN_RUNTIME_TOKEN",
				"secrets/KRUN_MANAGEMENT_TOKEN",
				"worker-log/token",
				"storage/access",
				"storage/secret",
			} {
				target := filepath.Join(directory, name)
				if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(target, []byte("fixture-value"), 0600); err != nil {
					t.Fatal(err)
				}
				text = strings.ReplaceAll(text, `"/`+name+`"`, quote(target))
			}
			text = strings.ReplaceAll(text, `"/app/`, `"`+filepath.ToSlash(filepath.Join(root, "workers", "runtime"))+`/`)
			filename := filepath.Join(directory, "runtime.capnp")
			if err := os.WriteFile(filename, []byte(text), 0600); err != nil {
				t.Fatal(err)
			}
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			address := listener.Addr().String()
			listener.Close()
			args := []string{"serve", filename, "-I", "/", "--experimental", "-s", "management=" + address}
			var metricsAddress string
			if !validator {
				listener, err := net.Listen("tcp", "127.0.0.1:0")
				if err != nil {
					t.Fatal(err)
				}
				metricsAddress = listener.Addr().String()
				listener.Close()
				args = append(args, "-s", "private=127.0.0.1:0", "-s", "metrics="+metricsAddress)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			log, err := os.Create(filepath.Join(directory, "workerd.log"))
			if err != nil {
				t.Fatal(err)
			}
			defer log.Close()
			command := exec.CommandContext(ctx, binary, args...)
			command.Stdout = log
			command.Stderr = log
			if err := command.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() { cancel(); _ = command.Wait() }()
			client := &http.Client{Timeout: time.Second}
			deadline := time.Now().Add(10 * time.Second)
			for time.Now().Before(deadline) {
				response, err := client.Get("http://" + address + "/ready")
				if err == nil {
					raw, _ := io.ReadAll(io.LimitReader(response.Body, 4096))
					response.Body.Close()
					if response.StatusCode == 200 {
						var status struct{ Pool, Role string }
						if json.Unmarshal(raw, &status) != nil || status.Pool != pool.ID {
							t.Fatalf("wrong runtime identity: %s", raw)
						}
						if validator && (status.Role != "validator" || requests.Load() != 0) {
							t.Fatal("isolated validator bootstrapped serving configuration")
						}
						if !validator {
							response, err := client.Get("http://" + metricsAddress + "/metrics")
							if err != nil {
								t.Fatal(err)
							}
							body, err := io.ReadAll(response.Body)
							response.Body.Close()
							if err != nil || response.StatusCode != 200 || !strings.Contains(string(body), `krun_worker_requests_total{status_class="2xx"} 0`) {
								t.Fatalf("unexpected metrics response: HTTP %d, %v, %s", response.StatusCode, err, body)
							}
						}
						return
					}
				}
				time.Sleep(50 * time.Millisecond)
			}
			output, _ := os.ReadFile(log.Name())
			t.Fatalf("rendered workerd did not become ready: %s", output)
		})
	}
}

func TestRuntimeAPIURLRendersTLSIdentity(t *testing.T) {
	for _, validator := range []bool{false, true} {
		for _, origin := range []string{"", "https://runtime.example.com:8443"} {
			cfg := &config.WorkersConfig{RuntimeAPIURL: origin}
			text, err := Render(cfg, config.WorkerRuntimePool{ID: "default"}, "control.example.svc:8081", nil, validator)
			if err != nil {
				t.Fatal(err)
			}
			if origin == "" {
				if !strings.Contains(text, `external = (address = "control.example.svc:8081", http = ())`) {
					t.Fatal("default Service transport changed")
				}
				continue
			}
			for _, expected := range []string{
				`address = "runtime.example.com:8443"`, `name = "Host", value = "runtime.example.com:8443"`,
				`certificateHost = "runtime.example.com"`, `trustBrowserCas = true`,
			} {
				if !strings.Contains(text, expected) {
					t.Fatalf("missing TLS configuration %s", expected)
				}
			}
			if strings.Contains(text, "control.example.svc") {
				t.Fatal("explicit origin did not replace Service")
			}
		}
	}
}

func TestServingEgressFollowsPoolWithoutHyperdriveBinding(t *testing.T) {
	for _, tc := range []struct {
		name, public, private, service string
	}{
		{"closed", "deny", "deny", ""},
		{"public", "direct", "deny", "worker-public-egress"},
		{"private", "deny", "direct", "worker-hyperdrive-egress"},
		{"both", "direct", "direct", "worker-hyperdrive-egress"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool := config.WorkerRuntimePool{ID: "default", PublicEgress: tc.public, PrivateEgress: tc.private}
			text, err := Render(&config.WorkersConfig{}, pool, "control.example:8081", nil, false)
			if err != nil {
				t.Fatal(err)
			}
			binding := `name = "PUBLIC_EGRESS"`
			if tc.service == "" {
				if strings.Contains(text, binding) {
					t.Fatal("closed pool has worker egress")
				}
				return
			}
			if !strings.Contains(text, binding+`, service = "`+tc.service+`"`) {
				t.Fatal("worker egress does not match pool policy")
			}
			if tc.private == "direct" && !strings.Contains(text, `"10.0.0.0/8"`) {
				t.Fatal("private network missing")
			}
			if tc.public == "deny" && strings.Contains(text, `allow = ["public",`) {
				t.Fatal("private-only pool allows public")
			}
		})
	}
}
