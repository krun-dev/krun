#!/usr/bin/env bash
# Sourced by deploy.sh after verifying the kind context.
task_cluster="$KIND_CLUSTER_NAME"
task_node="${task_cluster}-control-plane"
kubectl --kubeconfig "$KUBECONFIG" get gatewayclass kgateway >/dev/null
docker inspect "$task_node" >/dev/null
task_arch="$(kubectl --kubeconfig "$KUBECONFIG" get node "$task_node" -o jsonpath='{.status.nodeInfo.architecture}')"
case "$task_arch" in
  amd64|arm64) ;;
  *) echo "Unsupported kind node architecture: $task_arch" >&2; exit 1 ;;
esac
task_platform="linux/$task_arch"
task_build_args=()
for task_proxy_name in HTTP_PROXY HTTPS_PROXY NO_PROXY http_proxy https_proxy no_proxy; do
  if [[ -n "${!task_proxy_name:-}" ]]; then
    task_build_args+=(--build-arg "$task_proxy_name=${!task_proxy_name}")
  fi
done
bash deploy/workers-kind/prepare.sh "$task_arch"
docker build "${task_build_args[@]}" --platform "$task_platform" -t krun-worker-builder-base:20261013 workers/builder
docker build "${task_build_args[@]}" --platform "$task_platform" -t krun-worker-builder:20261013 -f deploy/workers-kind/Dockerfile.builder-kind deploy/workers-kind
docker build "${task_build_args[@]}" --platform "$task_platform" -t krun-worker-runtime:20261013 workers/runtime
docker build "${task_build_args[@]}" --platform "$task_platform" -t krun-e2e-git-mock:20261013 -f deploy/workers-kind/Dockerfile.git-mock .
docker build "${task_build_args[@]}" --platform "$task_platform" -t krun-workers-backend:20261013 -f deploy/workers-kind/Dockerfile.backend deploy/workers-kind
docker build "${task_build_args[@]}" --platform "$task_platform" -t krun-e2e-minio:20250907 -f deploy/workers-kind/Dockerfile.minio deploy/workers-kind
for task_image in postgres:18-alpine victoriametrics/victoria-logs:v1.55.0 krun-e2e-minio:20250907 krun-e2e-git-mock:20261013 krun-worker-builder:20261013 krun-worker-runtime:20261013 krun-workers-backend:20261013; do
  if [[ "$(docker image inspect --format '{{.Architecture}}' "$task_image" 2>/dev/null || true)" != "$task_arch" ]]; then
    docker pull --platform "$task_platform" "$task_image"
  fi
  docker save --platform "$task_platform" "$task_image" | docker exec -i "$task_node" ctr --namespace=k8s.io images import --platform "$task_platform" -
done
task_api_service="$(kubectl --kubeconfig "$KUBECONFIG" -n default get service kubernetes -o jsonpath='{.spec.clusterIP}')"
task_api_endpoints="$(kubectl --kubeconfig "$KUBECONFIG" -n default get endpoints kubernetes -o jsonpath='{range .subsets[*].addresses[*]}{.ip},{end}')"
export KRUN_KUBE_API_IPS="${task_api_endpoints}${task_api_service}"
