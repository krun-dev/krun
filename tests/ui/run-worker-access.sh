#!/usr/bin/env bash
# Requires npm ci, npm run build, Chromium, Go and a disposable PostgreSQL 18 database.
set -euo pipefail
cd "$(dirname "$0")/../.."
: "${KRUN_TEST_POSTGRES_URL:?set a dedicated test database URI}"
test -f dist/console/index.html
directory="$(mktemp -d)"
pid=""
cleanup() {
  if [[ -n "$pid" ]]; then
    kill -TERM "$pid" 2>/dev/null || true
    wait "$pid" || true
  fi
  rm -rf "$directory"
}
trap cleanup EXIT
trap 'exit 130' INT TERM
go build -o "$directory/server" ./tests/objectbrowser
export KRUN_DATABASE_URL="$KRUN_TEST_POSTGRES_URL"
export KRUN_RUNTIME_TOKEN="$(openssl rand -hex 32)"
export KRUN_MANAGEMENT_TOKEN="$(openssl rand -hex 32)"
export KRUN_WORKERS_SECRETS_KEY="$(openssl rand -base64 32)"
"$directory/server" -access -config config/example.yaml >"$directory/server.log" 2>&1 &
pid=$!
origin=""
for _ in {1..200}; do
  origin="$(sed -n 's/^UI_ORIGIN=//p' "$directory/server.log")"
  if [[ -n "$origin" ]]; then break; fi
  if ! kill -0 "$pid" 2>/dev/null; then
    cat "$directory/server.log" >&2
    exit 1
  fi
  sleep 0.1
done
: "${origin:?fixture did not start}"
KRUN_ACCESS_E2E=1 KRUN_UI_ORIGIN="$origin" npx playwright test tests/ui/worker-access.e2e.spec.mjs --reporter=list --output="$directory/artifacts"
