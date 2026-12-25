#!/usr/bin/env bash
# Rebuild only the runtime image. This is the one component that must run in
# the cluster; the control plane and builder run from source on the dev host.
set -euo pipefail
cd "$(dirname "$0")/.."

if [[ -f .data/dev.env ]]; then
  while IFS='=' read -r key value; do
    [[ -z "$key" || "$key" == \#* ]] && continue
    [[ -n "${!key:-}" ]] && continue
    export "$key=$value"
  done <.data/dev.env
fi
: "${KRUN_DEV_REMOTE:?set KRUN_DEV_REMOTE in .data/dev.env}"
: "${KRUN_DEV_CLUSTER:?set KRUN_DEV_CLUSTER in .data/dev.env}"
REMOTE="$KRUN_DEV_REMOTE"
KUBECONFIG_REMOTE="${KRUN_DEV_KUBECONFIG:-~/kind/kubeconfig}"
CLUSTER="$KRUN_DEV_CLUSTER"
IMAGE="${KRUN_DEV_RUNTIME_IMAGE:-krun-worker-runtime:dev}"

ssh -o ConnectTimeout=8 "$REMOTE" "rm -rf /tmp/krun-runtime && mkdir -p /tmp/krun-runtime"
runtime_files=(
  workers/runtime/.dockerignore
  workers/runtime/service.js
  workers/runtime/Dockerfile
  workers/runtime/entry.js
  workers/runtime/assets.js
  workers/runtime/site-bar.js
  workers/runtime/cache.js
  workers/runtime/package.json
  workers/runtime/package-lock.json
)
scp "${runtime_files[@]}" "$REMOTE:/tmp/krun-runtime/"
scp -r workers/runtime/storage workers/runtime/supervisor "$REMOTE:/tmp/krun-runtime/"
ssh -o ConnectTimeout=8 "$REMOTE" "set -e
  cd /tmp/krun-runtime
  docker build -t '$IMAGE' .
  kind load docker-image --name '$CLUSTER' '$IMAGE'
"
if [[ "${1:-}" == "--build-only" ]]; then
  exit 0
fi
touch .data/runtime-tunnel-refresh-needed
ssh -o ConnectTimeout=8 "$REMOTE" "set -e
  kubectl --kubeconfig $KUBECONFIG_REMOTE -n workers-mvp set image deployment/runtime-default deployment/runtime-validator-default workerd='$IMAGE'
  kubectl --kubeconfig $KUBECONFIG_REMOTE -n workers-mvp rollout restart deployment/runtime-default deployment/runtime-validator-default
  kubectl --kubeconfig $KUBECONFIG_REMOTE -n workers-mvp rollout status deployment/runtime-default --timeout=180s
  kubectl --kubeconfig $KUBECONFIG_REMOTE -n workers-mvp rollout status deployment/runtime-validator-default --timeout=180s"
