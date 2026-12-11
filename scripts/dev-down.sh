#!/usr/bin/env bash
# Stop the local dev processes started by scripts/dev-up.sh.
# Locally managed MinIO and the cluster serving runtime/validator are intentionally left running.
set -euo pipefail
cd "$(dirname "$0")/.."

for pidfile in .data/dev-kind/*.pid; do
  [[ -f "$pidfile" ]] || continue
  pid="$(cat "$pidfile")"
  if ps -p "$pid" -o command= | grep -Fq "$PWD/.data/dev-kind/kubeconfig"; then
    kill "$pid" 2>/dev/null || true
  fi
  rm -f "$pidfile"
done

for name in krun-server-dev vite-dev tunnel-runtime tunnel-k8s; do
  pidfile=".data/$name.pid"
  if [[ -f "$pidfile" ]]; then
    pid="$(cat "$pidfile")"
    if kill -0 "$pid" 2>/dev/null; then
      kill "$pid" 2>/dev/null || true
    fi
    rm -f "$pidfile"
  fi
done
echo "local dev services stopped; independently managed MinIO and remote runtime/validator are still running"
