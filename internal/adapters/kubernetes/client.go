package kubernetes

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	appconfig "github.com/krun-dev/krun/internal/config"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/rest"
)

type Client struct {
	Base                  string
	TokenFile             string
	Client                *http.Client
	Namespace             string
	NpmRegistry           string
	runtimeClass          string
	timeoutSeconds        int
	requestTimeoutSeconds int
	builderBuildResources appconfig.BuilderResources
	builderPackResources  appconfig.BuilderResources
	workerLimits          appconfig.WorkerLimitsConfig
	builderNodeSelector   map[string]string
	builderTolerations    []appconfig.BuilderToleration
	builderInputMode      string
	builderLogs           *appconfig.BuilderLogsConfig
}

type WorkerKubeError struct {
	status    int
	operation string
}

func (e *WorkerKubeError) Error() string {
	return fmt.Sprintf("Kubernetes %s returned %d", e.operation, e.status)
}

func New(config *appconfig.WorkersConfig) (*Client, error) {
	if config.KubernetesKubeconfigFile != "" {
		return newKubeconfigClient(config)
	}
	token, e := os.ReadFile(config.KubernetesTokenFile)
	if e != nil {
		return nil, e
	}
	if strings.TrimSpace(string(token)) == "" {
		return nil, errors.New("empty Kubernetes bearer token")
	}
	settings := &rest.Config{
		Host:            config.KubernetesAPI,
		BearerTokenFile: config.KubernetesTokenFile,
		TLSClientConfig: rest.TLSClientConfig{
			CAFile: config.KubernetesCAFile,
		},
		Timeout: 10 * time.Second,
	}
	return newClientFromRESTConfig(config, settings)
}

func newClientFromRESTConfig(config *appconfig.WorkersConfig, settings *rest.Config) (*Client, error) {
	tokenFile := settings.BearerTokenFile
	// Clear BearerTokenFile on the client-go transport config when present so we
	// re-read the projected ServiceAccount token per request instead of pinning a
	// cached token for 60s across atomic kubelet rotations.
	transportConfig := rest.CopyConfig(settings)
	if tokenFile != "" {
		transportConfig.BearerTokenFile = ""
	}
	if transportConfig.Timeout == 0 {
		transportConfig.Timeout = 10 * time.Second
	}
	httpClient, err := rest.HTTPClientFor(transportConfig)
	if err != nil {
		return nil, err
	}
	return &Client{
		Base:                  strings.TrimSuffix(settings.Host, "/"),
		TokenFile:             tokenFile,
		Client:                httpClient,
		Namespace:             config.Namespace,
		NpmRegistry:           config.NPMRegistry,
		runtimeClass:          config.BuilderRuntimeClass,
		timeoutSeconds:        config.BuilderTimeoutSeconds,
		requestTimeoutSeconds: config.GatewayRequestTimeoutSeconds,
		builderBuildResources: config.BuilderBuildResources,
		builderPackResources:  config.BuilderPackResources,
		workerLimits:          config.Limits,
		builderNodeSelector:   config.BuilderNodeSelector,
		builderTolerations:    config.BuilderTolerations,
		builderInputMode:      config.BuilderInputMode,
		builderLogs:           config.BuilderLogs,
	}, nil
}

func (k *Client) Call(ctx context.Context, method, route string, in, out any) error {
	var raw []byte
	if in != nil {
		var e error
		raw, e = json.Marshal(in)
		if e != nil {
			return e
		}
	}
	req, e := http.NewRequestWithContext(ctx, method, k.Base+route, bytes.NewReader(raw))
	if e != nil {
		return e
	}
	if k.TokenFile != "" {
		token, readErr := os.ReadFile(k.TokenFile)
		if readErr != nil {
			return readErr
		}
		value := strings.TrimSpace(string(token))
		if value == "" {
			return errors.New("empty Kubernetes bearer token")
		}
		req.Header.Set("Authorization", "Bearer "+value)
	}
	req.Header.Set("Content-Type", "application/json")
	if method == http.MethodPatch {
		req.Header.Set("Content-Type", "application/merge-patch+json")
	}
	resp, e := k.Client.Do(req)
	if e != nil {
		return e
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 65536))
		return &WorkerKubeError{resp.StatusCode, method + " " + strings.Split(route, "?")[0]}
	}
	if out == nil {
		_, e = io.Copy(io.Discard, io.LimitReader(resp.Body, 2<<20))
		return e
	}
	if text, ok := out.(*string); ok {
		data, e := io.ReadAll(io.LimitReader(resp.Body, 32768))
		*text = string(data)
		return e
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(out)
}

func KubeMissing(e error) bool {
	if apierrors.IsNotFound(e) {
		return true
	}
	var target *WorkerKubeError
	return errors.As(e, &target) && target.status == http.StatusNotFound
}

func KubeConflict(e error) bool {
	if apierrors.IsConflict(e) {
		return true
	}
	var target *WorkerKubeError
	return errors.As(e, &target) && target.status == http.StatusConflict
}

func (k *Client) Core(kind string) string {
	return "/api/v1/namespaces/" + k.Namespace + "/" + kind
}

func (k *Client) Jobs() string { return "/apis/batch/v1/namespaces/" + k.Namespace + "/jobs" }
