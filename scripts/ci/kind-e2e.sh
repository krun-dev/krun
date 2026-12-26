#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../.."
[[ ! -f .data/dev.env && -z "${KRUN_DEV_KIND_CONFIG:-}" && -z "${KRUN_E2E_CONTEXT:-}" ]] || {
  echo "Use a clean checkout without development overrides" >&2
  exit 1
}
state=$(mktemp -d)
export KUBECONFIG="$state/config"
KIND_CLUSTER_NAME="krun-e2e-$(openssl rand -hex 6)"
export KIND_CLUSTER_NAME ASTRO_TELEMETRY_DISABLED=1
cleanup() {
  kind delete cluster --name "$KIND_CLUSTER_NAME"
  rm -f "$KUBECONFIG"
  rmdir "$state"
}
trap cleanup EXIT
trap 'exit 1' INT TERM
kind create cluster --name "$KIND_CLUSTER_NAME" --image kindest/node:v1.33.1 --kubeconfig "$KUBECONFIG" --wait 120s
bash deploy/workers-kind/gateway.sh
bash deploy/workers-kind/deploy.sh
bash scripts/ci/k8s-e2e.sh
