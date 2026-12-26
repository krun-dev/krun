#!/usr/bin/env bash
set -euo pipefail
: "${KIND_CLUSTER_NAME:?Expected a dedicated kind cluster}"
: "${KUBECONFIG:?Set the kind kubeconfig}"
[[ "$(kubectl config current-context)" == "kind-$KIND_CLUSTER_NAME" ]] || exit 1
helm_bin="${KRUN_DEV_HELM:-helm}"
if ! kubectl get gatewayclass kgateway >/dev/null 2>&1; then
  command -v "$helm_bin" >/dev/null || { echo "Install Helm to initialize the local Gateway." >&2; exit 1; }
  kind_node="$KIND_CLUSTER_NAME-control-plane"
  architecture="$(kubectl get node "$kind_node" -o jsonpath='{.status.nodeInfo.architecture}')"
  for image in cr.kgateway.dev/kgateway-dev/kgateway:v2.3.6 cr.kgateway.dev/kgateway-dev/envoy-wrapper:v2.3.6; do
    if [[ "$(docker image inspect --format '{{.Architecture}}' "$image" 2>/dev/null || true)" != "$architecture" ]]; then
      docker pull --platform "linux/$architecture" "$image"
    fi
    docker save --platform "linux/$architecture" "$image" \
      | docker exec -i "$kind_node" ctr --namespace=k8s.io images import --platform "linux/$architecture" -
  done
  kubectl apply --server-side -f https://github.com/kubernetes-sigs/gateway-api/releases/download/v1.4.0/standard-install.yaml
  for chart in kgateway-crds kgateway; do
    "$helm_bin" upgrade --install "$chart" "oci://cr.kgateway.dev/kgateway-dev/charts/$chart" \
      --version v2.3.6 --namespace kgateway-system --create-namespace --wait --timeout 180s
  done
fi
