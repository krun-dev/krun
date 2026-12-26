#!/usr/bin/env bash
set -euo pipefail
task_root="$(cd "$(dirname "$0")/../.." && pwd)"
cd "$task_root"
if [[ -f .data/dev.env ]]; then
  while IFS='=' read -r key value; do
    [[ -z "$key" || "$key" == \#* ]] && continue
    [[ -n "${!key:-}" ]] && continue
    export "$key=$value"
  done <.data/dev.env
fi
node deploy/workers-kind/target.mjs
if [[ -n "${KRUN_E2E_CONTEXT:-}" ]]; then
  # A pre-provisioned cluster has its own platform resources and pullable images.
  [[ -z "${KRUN_DEV_KIND_CONFIG:-}" && "${KRUN_MANAGE_NETWORK_POLICIES:-false}" == false ]] || exit 1
else
  source deploy/workers-kind/kind-images.sh
fi
task_manifests=deploy/workers-kind/generated/manifests.json
if [[ -n "${KRUN_DEV_KIND_CONFIG:-}" ]]; then
  task_manifests="$KRUN_DEV_KIND_STATE/manifests.json"
fi
python3 deploy/workers-kind/manifests.py
# Initialize the local database before the application can accept connections.
task_database="${KRUN_E2E_DATABASE:-krun_e2e}"
if [[ ! "$task_database" =~ ^[a-z][a-z0-9_]{0,62}$ ]]; then echo "Invalid KRUN_E2E_DATABASE" >&2; exit 1; fi
if [[ -n "${KRUN_DEV_KIND_CONFIG:-}" ]]; then
  kubectl --kubeconfig "$KUBECONFIG" apply --server-side -f "$KRUN_DEV_KIND_STATE/database.json"
else
  kubectl --kubeconfig "$KUBECONFIG" apply -f "$task_manifests"
fi
kubectl --kubeconfig "$KUBECONFIG" -n workers-mvp rollout status deployment/postgres --timeout=180s
task_database_exists="$(kubectl --kubeconfig "$KUBECONFIG" -n workers-mvp exec deployment/postgres -- psql -U postgres -d postgres -tAc "SELECT 1 FROM pg_database WHERE datname='$task_database'")"
if [[ "$task_database_exists" != "1" ]]; then
  kubectl --kubeconfig "$KUBECONFIG" -n workers-mvp exec deployment/postgres -- createdb -U postgres "$task_database"
fi
if [[ -n "${KRUN_DEV_KIND_CONFIG:-}" ]]; then
  if [[ -n "${KRUN_DEV_KIND_INITIAL_DUMP:-}" ]]; then
    task_existing_tables="$(kubectl --kubeconfig "$KUBECONFIG" -n workers-mvp exec deployment/postgres -- psql -U postgres -d "$task_database" -tAc "SELECT count(*) FROM pg_tables WHERE schemaname='public'")"
    if [[ "$task_existing_tables" != "0" ]]; then
      echo "Only an empty local database can be initialized from a dump." >&2
      exit 1
    fi
    kubectl --kubeconfig "$KUBECONFIG" -n workers-mvp exec -i deployment/postgres --       pg_restore --no-owner --no-acl --exit-on-error --single-transaction -U postgres -d "$task_database" < "$KRUN_DEV_KIND_INITIAL_DUMP"
  fi
  if [[ "${KRUN_DEV_MIGRATE:-false}" == "true" ]]; then
    task_migration="$(kubectl --kubeconfig "$KUBECONFIG" -n workers-mvp create -f "$KRUN_DEV_KIND_STATE/migration.json" -o name)"
    if ! kubectl --kubeconfig "$KUBECONFIG" -n workers-mvp wait --for=condition=complete "$task_migration" --timeout=90s; then
      kubectl --kubeconfig "$KUBECONFIG" -n workers-mvp logs "$task_migration"
      exit 1
    fi
    kubectl --kubeconfig "$KUBECONFIG" -n workers-mvp logs "$task_migration"
  fi
  kubectl --kubeconfig "$KUBECONFIG" apply --server-side -f "$task_manifests"
fi
# Rebuilt tags are local to this lab. Restart to consume updated images/config.
kubectl --kubeconfig "$KUBECONFIG" -n workers-mvp rollout restart deployment/backend deployment/git-mock deployment/runtime-default deployment/runtime-isolated deployment/runtime-validator-default deployment/tester
for task_deployment in postgres minio victoria-logs git-mock backend runtime-default runtime-isolated runtime-validator-default tester; do
  kubectl --kubeconfig "$KUBECONFIG" -n workers-mvp rollout status "deployment/$task_deployment" --timeout=180s
done
for task_gateway in workers-mvp workers-public; do
  if [[ -z "${KRUN_E2E_CONTEXT:-}" ]]; then
    kubectl -n kgateway-system wait --for=condition=Programmed "gateway/$task_gateway" --timeout=120s
  fi
  task_gateway_ready=false
  for _ in $(seq 1 60); do
    task_gateway_ip="$(kubectl --kubeconfig "$KUBECONFIG" -n kgateway-system get service "$task_gateway" -o jsonpath='{.spec.clusterIP}' 2>/dev/null || true)"
    task_gateway_endpoints="$(kubectl --kubeconfig "$KUBECONFIG" -n kgateway-system get endpoints "$task_gateway" -o jsonpath='{range .subsets[*].addresses[*]}{.ip}{end}' 2>/dev/null || true)"
    if [[ -n "$task_gateway_ip" && "$task_gateway_ip" != "None" && -n "$task_gateway_endpoints" ]]; then
      task_gateway_ready=true
      break
    fi
    sleep 2
  done
  if [[ "$task_gateway_ready" != true ]]; then
    echo "Gateway service $task_gateway did not receive a ClusterIP and ready endpoint" >&2
    exit 1
  fi
done
echo "Backend deployed in workers-mvp; existing workers-lab was not modified"
