package runtimebundle

import (
	"strings"
	"testing"

	"github.com/krun-dev/krun/internal/config"
)

func TestWorkerLogReceiverServingOnlyAndSecretReference(t *testing.T) {
	workers := &config.WorkersConfig{
		WorkerLogReceiver: &config.WorkerLogReceiverConfig{Address: "logs.example.svc:8080", SecretName: "log-auth"},
		ArtifactStorage:   config.WorkerArtifactStorageConfig{ConfigBaseURL: "https://artifacts.example.com/config"},
	}
	pool := config.WorkerRuntimePool{ID: "office", RuntimeService: "runtime-office", Deployment: &config.RuntimePoolDeployment{SecretName: "runtime-auth"}}
	serving, err := Render(workers, pool, "control.example:8080", nil, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{`name = "LOG_RECEIVER"`, `name = "LOG_INGEST_TOKEN"`, `embed "/worker-log/token"`, `address = "logs.example.svc:8080"`} {
		if !strings.Contains(serving, value) {
			t.Errorf("serving config missing %s", value)
		}
	}
	validator, err := Render(workers, pool, "control.example:8080", nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(validator, "LOG_RECEIVER") || strings.Contains(validator, "/worker-log/token") {
		t.Fatal("validator must not receive log credentials")
	}
	volumes, mounts := poolVolumes(pool, "runtime-config", true, workers.WorkerLogReceiver)
	volume := volumes[len(volumes)-1].(map[string]any)
	secret := volume["secret"].(map[string]any)
	if secret["secretName"] != "log-auth" {
		t.Fatalf("unexpected secret volume: %v", secret)
	}
	mount := mounts[len(mounts)-1].(map[string]any)
	if mount["mountPath"] != "/worker-log" || mount["readOnly"] != true {
		t.Fatalf("unexpected secret mount: %v", mount)
	}
	workers.WorkerLogReceiver = nil
	disabled, err := Render(workers, pool, "control.example:8080", nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(disabled, "LOG_RECEIVER") || strings.Contains(disabled, "/worker-log/token") {
		t.Fatal("disabled receiver leaked into config")
	}
}

func TestWorkerLogOTLPServingOnly(t *testing.T) {
	workers := &config.WorkersConfig{
		WorkerLogOTLPAddress: "vlinsert.example.svc:9428",
		ArtifactStorage:      config.WorkerArtifactStorageConfig{ConfigBaseURL: "https://artifacts.example.com/config"},
	}
	pool := config.WorkerRuntimePool{ID: "office", RuntimeService: "runtime-office"}
	for _, validator := range []bool{false, true} {
		result, err := Render(workers, pool, "control.example:8080", nil, validator)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(result, `name = "LOG_OTLP"`) == validator ||
			strings.Contains(result, "vlinsert.example.svc:9428") == validator ||
			strings.Contains(result, "LOG_INGEST_TOKEN") {
			t.Fatalf("unexpected OTLP bindings for validator=%t", validator)
		}
	}
}
