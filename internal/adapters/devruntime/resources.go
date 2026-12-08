package devruntime

import "github.com/krun-dev/krun/internal/adapters/runtimebundle"

func kubernetesResource(kind, name string, fields map[string]any) map[string]any {
	resource := map[string]any{
		"apiVersion": "v1",
		"kind":       kind,
		"metadata": map[string]string{
			"name":      name,
			"namespace": "workers-mvp",
		},
	}
	for key, value := range fields {
		resource[key] = value
	}
	return resource
}

func resourceList(items []any) map[string]any {
	return map[string]any{
		"apiVersion": "v1",
		"kind":       "List",
		"items":      items,
	}
}

func (o renderOptions) secretResources() map[string]any {
	secrets := []any{
		kubernetesResource("Secret", "workers-runtime", map[string]any{
			"type": "Opaque",
			"stringData": map[string]string{
				"KRUN_RUNTIME_TOKEN":    o.pool.RuntimeToken,
				"KRUN_VALIDATOR_TOKEN":  o.pool.ValidatorToken,
				"KRUN_MANAGEMENT_TOKEN": o.pool.ManagementToken,
			},
		}),
	}
	if !o.workers.ArtifactUsesSTS() {
		secrets = append(secrets, kubernetesResource("Secret", "workers-storage", map[string]any{
			"type": "Opaque",
			"stringData": map[string]string{
				"access": o.workers.ArtifactStorage.Credentials.AccessKeyID,
				"secret": o.workers.ArtifactStorage.Credentials.SecretAccessKey,
			},
		}))
	}

	return resourceList(secrets)
}

func (o renderOptions) runtimePodPatch() map[string]any {
	// The patch preserves pod identity and runtime credentials. Storage
	// credentials are mounted separately for signed runtime reads.
	volumes := []any{
		map[string]any{
			"name": "config",
			"configMap": map[string]string{
				"name": "runtime-config",
			},
		},
		map[string]any{
			"name": "pod",
			"downwardAPI": map[string]any{
				"items": []any{
					map[string]any{
						"path": "name",
						"fieldRef": map[string]string{
							"fieldPath": "metadata.name",
						},
					},
					map[string]any{
						"path": "uid",
						"fieldRef": map[string]string{
							"fieldPath": "metadata.uid",
						},
					},
				},
			},
		},
		map[string]any{
			"name": "secrets",
			"secret": map[string]any{
				"secretName": "workers-runtime",
				"items": []any{
					map[string]string{
						"key":  "KRUN_RUNTIME_TOKEN",
						"path": "KRUN_RUNTIME_TOKEN",
					},
					map[string]string{
						"key":  "KRUN_MANAGEMENT_TOKEN",
						"path": "KRUN_MANAGEMENT_TOKEN",
					},
				},
			},
		},
	}

	mounts := []any{
		map[string]any{"name": "config", "mountPath": "/config", "readOnly": true},
		map[string]any{"name": "pod", "mountPath": "/pod", "readOnly": true},
		map[string]any{"name": "secrets", "mountPath": "/secrets", "readOnly": true},
	}

	if o.workers.WorkerLogReceiver != nil {
		volumes = append(volumes, map[string]any{
			"name":   "worker-log-auth",
			"secret": map[string]any{"secretName": o.workers.WorkerLogReceiver.SecretName, "items": []any{map[string]string{"key": "ingest-token", "path": "token"}}},
		})
		mounts = append(mounts, map[string]any{"name": "worker-log-auth", "mountPath": "/worker-log", "readOnly": true})
	}

	if !o.workers.ArtifactUsesSTS() {
		volumes = append(volumes,
			map[string]any{
				"name": "storage",
				"secret": map[string]string{
					"secretName": "workers-storage",
				},
			})
		mounts = append(mounts, map[string]any{"name": "storage", "mountPath": "/storage", "readOnly": true})
	}

	mounts = append(mounts, map[string]any{"name": "supervisor-tmp", "mountPath": "/tmp"})
	volumes = append(volumes, map[string]any{"name": "supervisor-tmp", "emptyDir": map[string]string{"sizeLimit": "128Mi"}})
	container := map[string]any{
		"name":           "workerd",
		"command":        runtimebundle.ServingCommand(),
		"readinessProbe": map[string]any{"httpGet": map[string]any{"path": "/healthz", "port": 8083}},
		"env":            runtimebundle.ServingEnvironment(o.pool, o.pool.DefaultPeerService(), 100),
		"resources":      map[string]any{"limits": map[string]string{"cpu": "4", "memory": "8Gi"}},
		"volumeMounts":   mounts,
	}
	podSpec := map[string]any{
		"securityContext": map[string]any{"fsGroup": 1000},
		"volumes":         volumes,
		"containers":      []any{container},
	}
	return map[string]any{
		"spec": map[string]any{
			"template": map[string]any{
				"spec": podSpec,
			},
		},
	}
}

func (o renderOptions) executionResources() map[string]any {
	const runtimeService = "runtime-default"
	policy := kubernetesResource("BackendConfigPolicy", runtimeService, map[string]any{"spec": runtimebundle.ServingHashSpec(runtimeService)})
	policy["apiVersion"] = "gateway.kgateway.dev/v1alpha1"
	items := []any{
		kubernetesResource("Service", o.pool.DefaultPeerService(), map[string]any{"spec": runtimebundle.ServingPeerSpec(runtimeService)}),
		policy,
	}
	if name := o.pool.StreamService(); name != "" {
		policy := kubernetesResource("BackendConfigPolicy", name, map[string]any{"spec": runtimebundle.ServingStreamSpec(name)})
		policy["apiVersion"] = "gateway.kgateway.dev/v1alpha1"
		items = append(items, kubernetesResource("Service", name, map[string]any{"spec": map[string]any{
			"selector": map[string]string{"app": runtimeService},
			"ports":    []any{map[string]any{"port": 8081, "targetPort": 8081}},
		}}), policy)
	}
	return resourceList(append(items, runtimebundle.StreamListenerPolicies(o.workers, o.pool.ID)...))
}
