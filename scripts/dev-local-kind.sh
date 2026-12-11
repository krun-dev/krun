#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
state="$PWD/.data/dev-kind"
umask 077
mkdir -p "$state"
export KUBECONFIG="$state/kubeconfig"
export KIND_CLUSTER_NAME="${KRUN_DEV_CLUSTER:-krun-local-dev}"
export KRUN_DEV_KIND_STATE="$state"
port="${KRUN_DEV_PORT:-8080}"
if [[ ! "$port" =~ ^[1-9][0-9]{0,4}$ ]] || ((port > 65535 || port == 4382 || port == 4383)); then
  echo 'Set KRUN_DEV_PORT to an available TCP port other than 4382 or 4383.' >&2
  exit 1
fi
export KRUN_E2E_ORIGIN="http://127.0.0.1:$port" KRUN_E2E_DATABASE=krun_dev KRUN_E2E_BUCKET=krun-dev
# These objects belong to this dedicated local cluster.
export KRUN_MANAGE_NETWORK_POLICIES=false
helm_bin="${KRUN_DEV_HELM:-helm}"
for tool in docker kind kubectl go node npm python3 openssl curl lsof; do
  command -v "$tool" >/dev/null || { echo "Missing development dependency: $tool" >&2; exit 1; }
done
if [[ "${1:-}" != "--forward-only" ]]; then
  if ! kind get clusters | grep -Fxq "$KIND_CLUSTER_NAME"; then
    kind create cluster --name "$KIND_CLUSTER_NAME" --image kindest/node:v1.33.1 --kubeconfig "$KUBECONFIG" --wait 120s
  fi
  if [[ "$(kubectl config current-context)" != "kind-$KIND_CLUSTER_NAME" ]]; then
    echo "Expected the dedicated local kind kubeconfig in $state" >&2
    exit 1
  fi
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
  if [[ ! -f .data/dev.yaml ]]; then
    cat >.data/dev.yaml <<'YAML'
organization_self_service: true
providers:
  - id: local
    source_id: local-development
    type: dev
    name: 本地开发登录
YAML
  fi
  export KRUN_DEV_KIND_CONFIG="$state/identity.json"
  go run ./cmd/krun-dev-runtime --config .data/dev.yaml --kind-overrides > "$KRUN_DEV_KIND_CONFIG"
  if [[ ! -x node_modules/.bin/vite ]]; then npm ci; fi
  npm run check
  ./node_modules/.bin/vite build
  npm run docs:build
  node scripts/package-starlight.mjs
  bash deploy/workers-kind/deploy.sh
fi

forward() {
  local name="$1" namespace="$2" resource="$3" local_port="$4" pod_port="$5"
  local pidfile="$state/$name.pid" pid
  if [[ -f "$pidfile" ]]; then
    pid="$(cat "$pidfile")"
    if ps -p "$pid" -o command= | grep -F "$KUBECONFIG" | grep -Fq "port-forward $resource "; then
      kill "$pid"
      for _ in {1..25}; do
        if ! kill -0 "$pid" 2>/dev/null; then break; fi
        sleep 0.2
      done
    fi
  fi
  if lsof -tiTCP:"$local_port" -sTCP:LISTEN >/dev/null 2>&1; then
    echo "Local port $local_port is already in use." >&2
    exit 1
  fi
  python3 - "$pidfile" "$state/$name.log" kubectl --kubeconfig "$KUBECONFIG" -n "$namespace" \
    port-forward "$resource" "$local_port:$pod_port" --address=127.0.0.1 <<'PYTHON'
from pathlib import Path
import subprocess
import sys

pidfile, logfile, *command = sys.argv[1:]
with Path(logfile).open("w") as log:
    child = subprocess.Popen(command, stdin=subprocess.DEVNULL, stdout=log,
                             stderr=subprocess.STDOUT, start_new_session=True)
Path(pidfile).write_text(str(child.pid))
PYTHON
}

forward console workers-mvp deployment/backend "$port" 9000
forward private-gateway kgateway-system service/workers-mvp 4382 8080
forward public-gateway kgateway-system service/workers-public 4383 8080
for _ in {1..40}; do
  if curl -fsS --max-time 2 -o /dev/null "$KRUN_E2E_ORIGIN/api/healthz" 2>/dev/null \
    && curl -sS --max-time 2 -o /dev/null http://127.0.0.1:4382/ 2>/dev/null \
    && curl -sS --max-time 2 -o /dev/null http://127.0.0.1:4383/ 2>/dev/null; then
    printf '控制台 %s/\n使用文档 %s/docs/\nWorker 网关 http://127.0.0.1:4382/ 和 http://127.0.0.1:4383/\n' "$KRUN_E2E_ORIGIN" "$KRUN_E2E_ORIGIN"
    exit 0
  fi
  sleep 0.5
done
echo "Local console or gateways failed to start; see $state/*.log" >&2
exit 1
