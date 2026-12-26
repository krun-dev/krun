#!/usr/bin/env bash
# Both executors enter here with the same freshly deployed application.
set -euo pipefail
cd "$(dirname "$0")/../.."
umask 077
lab=deploy/workers-kind
node "$lab/target.mjs"
python3 "$lab/check-manifests.py"
export WRANGLER_SEND_METRICS=false KUBECTL_PORT_FORWARD_WEBSOCKETS=false
export KRUN_UI_ORIGIN=http://127.0.0.1:4380
export KRUN_CLI_E2E_GATEWAY_ORIGIN=http://127.0.0.1:4382
export KRUN_CF_E2E_GATEWAY_ORIGIN="$KRUN_CLI_E2E_GATEWAY_ORIGIN"
export KRUN_CF_E2E_PUBLIC_GATEWAY_ORIGIN=http://127.0.0.1:4383
mkdir -p "$lab/evidence"
pids=()
restore=false
hash_header() {
  kubectl -n workers-mvp patch backendconfigpolicy runtime-default --type=json \
    -p="[{\"op\":\"replace\",\"path\":\"/spec/loadBalancer/ringHash/hashPolicies/0/header/name\",\"value\":\"$1\"}]"
}
finish() {
  if (( ${#pids[@]} )); then
    for pid in "${pids[@]}"; do kill "$pid" 2>/dev/null || true; done
  fi
  if [[ "$restore" == true ]]; then hash_header :authority; fi
}
trap finish EXIT
trap 'exit 1' INT TERM

# Raw test output may contain temporary credentials and signed URLs.
suite() {
  local file="$1" log="$lab/evidence/$1.log"
  echo "Running $file"
  if ! node "$lab/$file" >"$log" 2>&1; then
    echo "Failed $file. See private $log in the test checkout." >&2
    grep -Eo '[a-zA-Z0-9.-]+\.mjs:[0-9]+:[0-9]+' "$log" | head -5 >&2 || true
    return 1
  fi
  echo "Passed $file"
}
forward() {
  local namespace="$1" resource="$2" port="$3" remote="$4" log="$lab/evidence/$3.log"
  if [[ "$namespace" == kgateway-system && "${KRUN_E2E_IN_CLUSTER:-}" == true ]]; then
    # Use ClusterIP DNS. No pod access is needed in the Gateway namespace.
    node "$lab/forward.mjs" "${resource#service/}.$namespace.svc" "$port" "$remote" >"$log" 2>&1 &
  else
    kubectl -n "$namespace" port-forward "$resource" "$port:$remote" --address=127.0.0.1 >"$log" 2>&1 &
  fi
  local pid=$!
  pids+=("$pid")
  for _ in {1..60}; do
    kill -0 "$pid" || break
    if grep -q "Forwarding from 127.0.0.1:$port " "$log"; then return 0; fi
    sleep 0.5
  done
  echo "Could not forward $resource on $port" >&2
  return 1
}

# This suite replaces the backend Pod and owns its own port-forward.
suite e2e.mjs
forward workers-mvp deployment/backend 4380 9000
forward kgateway-system service/workers-mvp 4382 8080
forward kgateway-system service/workers-public 4383 8080
(
  KRUN_TOKEN=$(node -p "require('./$lab/generated/api-key.json').key")
  KRUN_CLI_E2E_ORG=$(node -p "require('./$lab/generated/test-service.json').org")
  KRUN_CLI_E2E_WORKSPACE=$(node -p "require('./$lab/generated/test-service.json').workspace")
  export KRUN_TOKEN KRUN_CLI_E2E_ORG KRUN_CLI_E2E_WORKSPACE
  suite cli.e2e.mjs
)
suite workspace-move.e2e.mjs
# Let the same host reach both replicas for the Cloudflare cache and split tests.
restore=true
hash_header x-cf-e2e-key
suite cloudflare.e2e.mjs
