package kubernetes

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/krun-dev/krun/internal/adapters/buildlog"
	workerartifact "github.com/krun-dev/krun/internal/artifact"
	appconfig "github.com/krun-dev/krun/internal/config"
	domain "github.com/krun-dev/krun/internal/domain"
	corev1 "k8s.io/api/core/v1"
)

func (k *Client) GetBuildJob(ctx context.Context, name string) (WorkerJob, error) {
	var job WorkerJob
	err := k.Call(ctx, http.MethodGet, k.Jobs()+"/"+url.PathEscape(name), nil, &job)
	return job, err
}

type WorkerJob struct {
	Metadata struct {
		UID         string            `json:"uid"`
		Annotations map[string]string `json:"annotations"`
	} `json:"metadata"`
	Status struct {
		Succeeded int `json:"succeeded"`
		Failed    int `json:"failed"`
	} `json:"status"`
}

// BuildResourceLabels identify resources owned exclusively by one Worker.
func BuildResourceLabels(b domain.WorkerBuild) map[string]string {
	return map[string]string{
		"app":                      "krun-builder",
		"krun.dev/organization-id": b.Organization,
		"krun.dev/worker-id":       b.Worker,
	}
}

func (k *Client) EnsureBuildJob(ctx context.Context, b domain.WorkerBuild, private domain.WorkerBuildPrivate, sourceURL, uploadURL, assetsUploadURL, image, pullPolicy string) error {
	envInput := k.builderInputMode == "env"
	buildMode := "direct"
	configPath := private.ConfigPath
	assets := b.Assets
	if b.Repository != nil {
		configPath = b.Repository.ConfigPath
		if configPath == "" {
			return errors.New("repository build requires an explicit Wrangler config")
		}
	}
	if configPath != "" {
		buildMode = "wrangler"
		// The project configuration is authoritative for Wrangler builds.
		assets = nil
	}
	buildInput, e := json.Marshal(map[string]any{
		"build_mode":          buildMode,
		"config_path":         configPath,
		"entrypoint":          b.Entrypoint,
		"source_url":          sourceURL,
		"assets":              assets,
		"compatibility_date":  b.CompatibilityDate,
		"compatibility_flags": b.CompatibilityFlags,
	})
	if e != nil {
		return e
	}
	// The untrusted build phase never receives this payload. In particular it
	// cannot race the trusted packer by writing to the one-shot upload URLs.
	packPayload := map[string]any{
		"build_mode":          buildMode,
		"config_path":         configPath,
		"upload_url":          uploadURL,
		"compatibility_date":  b.CompatibilityDate,
		"compatibility_flags": b.CompatibilityFlags,
	}
	if assetsUploadURL != "" {
		packPayload["assets_upload_url"] = assetsUploadURL
	}
	packInput, e := json.Marshal(packPayload)
	if e != nil {
		return e
	}
	secretData := map[string]string{"build.json": string(buildInput), "pack.json": string(packInput)}
	if buildMode == "direct" {
		// Direct uploads only run the platform's fixed esbuild pipeline. They do
		// not execute repository build or lifecycle scripts, so they retain the
		// original single-container contract and can upload their own result.
		directPayload := map[string]any{
			"build_mode":          buildMode,
			"entrypoint":          b.Entrypoint,
			"source_url":          sourceURL,
			"assets":              assets,
			"compatibility_date":  b.CompatibilityDate,
			"compatibility_flags": b.CompatibilityFlags,
			"upload_url":          uploadURL,
		}
		if assetsUploadURL != "" {
			directPayload["assets_upload_url"] = assetsUploadURL
		}
		directInput, marshalErr := json.Marshal(directPayload)
		if marshalErr != nil {
			return marshalErr
		}
		secretData = map[string]string{"input.json": string(directInput)}
	}
	secret := map[string]any{
		"apiVersion": "v1",
		"kind":       "Secret",
		"metadata": map[string]any{
			"name":      b.Job,
			"namespace": k.Namespace,
			"labels":    BuildResourceLabels(b),
		},
		"type":       "Opaque",
		"stringData": secretData,
	}
	var job WorkerJob
	e = k.Call(ctx, "GET", k.Jobs()+"/"+b.Job, nil, &job)
	if e == nil {
		if envInput {
			return nil
		}
		if createErr := k.Call(ctx, "POST", k.Core("secrets"), secret, nil); createErr != nil && !KubeConflict(createErr) {
			return createErr
		}
		return k.AdoptBuildInput(ctx, b.Job, job)
	}
	if !KubeMissing(e) {
		return e
	}
	if !envInput {
		if e = k.Call(ctx, "POST", k.Core("secrets"), secret, nil); KubeConflict(e) {
			// A previous reconcile may have created the input before failing to
			// create the Job. Refresh the short-lived presigned URLs in that case.
			e = k.Call(ctx, http.MethodPatch, k.Core("secrets")+"/"+b.Job, map[string]any{"stringData": secret["stringData"]}, nil)
		}
		if e != nil {
			return e
		}
	}
	registry := k.NpmRegistry
	if registry == "" {
		registry = "https://registry.npmjs.org/"
	}
	timeout := k.timeoutSeconds
	if timeout == 0 {
		timeout = 600
	}
	commandTimeout := appconfig.WorkerBuilderCommandTimeoutMillis(timeout)
	effLimits := k.workerLimits.Effective()
	limitEnv := []map[string]string{
		{"name": "KRUN_ASSET_FILE_MAX_BYTES", "value": strconv.FormatInt(effLimits.AssetFileMaxBytes, 10)},
		{"name": "KRUN_ASSETS_TOTAL_MAX_BYTES", "value": strconv.FormatInt(effLimits.AssetsTotalMaxBytes, 10)},
		{"name": "KRUN_ASSETS_FILES_MAX", "value": strconv.Itoa(effLimits.AssetsFilesMax)},
		{"name": "KRUN_LOCAL_UPLOAD_MAX_BYTES", "value": strconv.FormatInt(effLimits.LocalUploadMaxBytes, 10)},
	}
	securityContext := func() map[string]any {
		return map[string]any{"runAsUser": 1000, "runAsGroup": 1000, "runAsNonRoot": true, "allowPrivilegeEscalation": false, "readOnlyRootFilesystem": true, "capabilities": map[string]any{"drop": []string{"ALL"}}, "seccompProfile": map[string]string{"type": "RuntimeDefault"}}
	}
	command := []string{"node", "/app/build-worker.mjs"}
	buildContainer := map[string]any{
		"name":            "builder-build",
		"image":           image,
		"imagePullPolicy": pullPolicy,
		"command":         command,
		"env": append([]map[string]string{
			{"name": "KRUN_BUILD_PHASE", "value": "build"},
			{"name": "KRUN_NPM_REGISTRY", "value": registry},
			{"name": "KRUN_BUILD_TIMEOUT_MS", "value": commandTimeout},
		}, limitEnv...),
		"resources": map[string]any{
			"requests": k.builderBuildResources.WithDefaults(appconfig.DefaultBuilderBuildResources()).Requests.Map(),
			"limits":   k.builderBuildResources.WithDefaults(appconfig.DefaultBuilderBuildResources()).Limits.Map(),
		},
		"securityContext": securityContext(),
		"volumeMounts": []any{
			map[string]any{"name": "build-input", "mountPath": "/input", "readOnly": true},
			map[string]any{"name": "work", "mountPath": "/work"},
			map[string]any{"name": "build-tmp", "mountPath": "/tmp"},
		},
	}
	packContainer := map[string]any{
		"name":            "builder-pack",
		"image":           image,
		"imagePullPolicy": pullPolicy,
		"command":         command,
		"env":             append([]map[string]string{{"name": "KRUN_BUILD_PHASE", "value": "pack"}}, limitEnv...),
		"resources": map[string]any{
			"requests": k.builderPackResources.WithDefaults(appconfig.DefaultBuilderPackResources()).Requests.Map(),
			"limits":   k.builderPackResources.WithDefaults(appconfig.DefaultBuilderPackResources()).Limits.Map(),
		},
		"securityContext": securityContext(),
		"volumeMounts": []any{
			map[string]any{"name": "pack-input", "mountPath": "/input", "readOnly": true},
			map[string]any{"name": "work", "mountPath": "/work"},
			map[string]any{"name": "pack-tmp", "mountPath": "/tmp"},
		},
	}
	secretVolume := func(key string) map[string]any {
		return map[string]any{"secretName": b.Job, "defaultMode": 0o400, "items": []any{map[string]any{"key": key, "path": "input.json"}}}
	}
	spec := map[string]any{
		"restartPolicy":                 "Never",
		"automountServiceAccountToken":  false,
		"enableServiceLinks":            false,
		"terminationGracePeriodSeconds": 5,
		"securityContext":               map[string]any{"fsGroup": 1000, "fsGroupChangePolicy": "OnRootMismatch"},
	}
	if buildMode == "wrangler" {
		spec["initContainers"] = []any{buildContainer}
		spec["containers"] = []any{packContainer}
		spec["volumes"] = []any{
			map[string]any{"name": "build-input", "secret": secretVolume("build.json")},
			map[string]any{"name": "pack-input", "secret": secretVolume("pack.json")},
			map[string]any{"name": "work", "emptyDir": map[string]any{"sizeLimit": WorkerBuilderWorkSize}},
			map[string]any{"name": "build-tmp", "emptyDir": map[string]any{"sizeLimit": WorkerBuilderTmpSize}},
			map[string]any{"name": "pack-tmp", "emptyDir": map[string]any{"sizeLimit": "64Mi"}},
		}
	} else {
		buildContainer["name"] = "builder-pack"
		buildContainer["env"] = append([]map[string]string{
			{"name": "KRUN_BUILD_PHASE", "value": "all"},
			{"name": "KRUN_NPM_REGISTRY", "value": registry},
			{"name": "KRUN_BUILD_TIMEOUT_MS", "value": commandTimeout},
		}, limitEnv...)
		buildContainer["volumeMounts"] = []any{
			map[string]any{"name": "direct-input", "mountPath": "/input", "readOnly": true},
			map[string]any{"name": "work", "mountPath": "/work"},
			map[string]any{"name": "build-tmp", "mountPath": "/tmp"},
		}
		spec["containers"] = []any{buildContainer}
		spec["volumes"] = []any{
			map[string]any{"name": "direct-input", "secret": secretVolume("input.json")},
			map[string]any{"name": "work", "emptyDir": map[string]any{"sizeLimit": WorkerBuilderWorkSize}},
			map[string]any{"name": "build-tmp", "emptyDir": map[string]any{"sizeLimit": WorkerBuilderTmpSize}},
		}
	}
	if buildlog.Pushed(b.Job) && k.builderLogs != nil {
		expires := time.Now().Add(time.Duration(timeout+60) * time.Second)
		configure := func(container map[string]any, phase string) {
			container["command"] = []string{"node", "/app/build-with-logs.mjs"}
			env := append(container["env"].([]map[string]string),
				map[string]string{"name": "KRUN_BUILD_LOG_URL", "value": k.builderLogs.IngestURL},
			)
			if k.builderLogs.Direct() {
				env = append(env,
					map[string]string{"name": "KRUN_BUILD_LOG_ORGANIZATION", "value": b.Organization},
					map[string]string{"name": "KRUN_BUILD_LOG_WORKER", "value": b.Worker},
					map[string]string{"name": "KRUN_BUILD_LOG_BUILD", "value": b.ID},
					map[string]string{"name": "KRUN_BUILD_LOG_PHASE", "value": phase},
					map[string]string{"name": "KRUN_BUILD_LOG_ROW_KEY", "value": buildlog.RowKey(k.builderLogs.SigningKey, b, phase)},
				)
			} else {
				env = append(env, map[string]string{"name": "KRUN_BUILD_LOG_TOKEN", "value": buildlog.Token(k.builderLogs.SigningKey, b, phase, expires)})
			}
			container["env"] = env
		}
		configure(buildContainer, "0")
		if buildMode == "wrangler" {
			configure(packContainer, "1")
		}
	}
	if envInput {
		if buildMode == "wrangler" {
			buildContainer["env"] = append(buildContainer["env"].([]map[string]string), map[string]string{"name": "KRUN_BUILD_INPUT_JSON", "value": string(buildInput)})
			packContainer["env"] = append(packContainer["env"].([]map[string]string), map[string]string{"name": "KRUN_BUILD_INPUT_JSON", "value": string(packInput)})
			buildContainer["volumeMounts"] = buildContainer["volumeMounts"].([]any)[1:]
			packContainer["volumeMounts"] = packContainer["volumeMounts"].([]any)[1:]
			spec["volumes"] = spec["volumes"].([]any)[2:]
		} else {
			buildContainer["env"] = append(buildContainer["env"].([]map[string]string), map[string]string{"name": "KRUN_BUILD_INPUT_JSON", "value": secretData["input.json"]})
			buildContainer["volumeMounts"] = buildContainer["volumeMounts"].([]any)[1:]
			spec["volumes"] = spec["volumes"].([]any)[1:]
		}
	}
	if len(k.builderNodeSelector) > 0 {
		spec["nodeSelector"] = k.builderNodeSelector
	}
	if len(k.builderTolerations) > 0 {
		spec["tolerations"] = k.builderTolerations
	}
	if k.runtimeClass != "" {
		spec["runtimeClassName"] = k.runtimeClass
	}
	value := map[string]any{"apiVersion": "batch/v1", "kind": "Job", "metadata": map[string]any{"name": b.Job, "namespace": k.Namespace, "labels": BuildResourceLabels(b)}, "spec": map[string]any{"backoffLimit": 0, "activeDeadlineSeconds": timeout, "ttlSecondsAfterFinished": 1800, "template": map[string]any{"metadata": map[string]any{"labels": BuildResourceLabels(b)}, "spec": spec}}}
	e = k.Call(ctx, "POST", k.Jobs(), value, &job)
	if KubeConflict(e) {
		if e = k.Call(ctx, "GET", k.Jobs()+"/"+b.Job, nil, &job); e != nil {
			return e
		}
	} else if e != nil {
		// The Secret cannot have an ownerReference until the Job has a UID. Do
		// not leak it forever when Job creation fails permanently.
		if !envInput {
			_ = k.Call(ctx, http.MethodDelete, k.Core("secrets")+"/"+b.Job, nil, nil)
		}
		return e
	}
	if envInput {
		return nil
	}
	return k.AdoptBuildInput(ctx, b.Job, job)
}

func (k *Client) AdoptBuildInput(ctx context.Context, name string, job WorkerJob) error {
	const AdoptedAnnotation = "workers.krun.dev/input-adopted"
	if job.Metadata.UID == "" {
		return errors.New("Kubernetes Job has no UID")
	}
	owner := map[string]any{
		"apiVersion": "batch/v1",
		"kind":       "Job",
		"name":       name,
		"uid":        job.Metadata.UID,
		"controller": true,
	}
	if err := k.Call(ctx, http.MethodPatch, k.Core("secrets")+"/"+name, map[string]any{"metadata": map[string]any{"ownerReferences": []any{owner}}}, nil); err != nil {
		return err
	}
	if job.Metadata.Annotations[AdoptedAnnotation] == "true" {
		return nil
	}
	return k.Call(ctx, http.MethodPatch, k.Jobs()+"/"+name, map[string]any{"metadata": map[string]any{"annotations": map[string]string{AdoptedAnnotation: "true"}}}, nil)
}

func (k *Client) BuildLog(ctx context.Context, job string) string {
	var pods corev1.PodList
	if k.Call(ctx, "GET", k.Core("pods")+"?labelSelector="+url.QueryEscape("job-name="+job), nil, &pods) != nil || len(pods.Items) == 0 {
		return "Builder log unavailable"
	}
	var logs []string
	for _, container := range []string{"builder-build", "builder-pack"} {
		var text string
		route := k.Core("pods") + "/" + pods.Items[0].Name + "/log?container=" + url.QueryEscape(container) + "&limitBytes=16384"
		if k.Call(ctx, "GET", route, nil, &text) == nil && strings.TrimSpace(text) != "" {
			logs = append(logs, text)
		}
	}
	if len(logs) == 0 {
		return "Builder log unavailable"
	}
	return workerartifact.SafeWorkerLog(strings.Join(logs, "\n"))
}
