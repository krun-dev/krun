#!/usr/bin/env bash
# Shared checks. Each executor supplies a clean checkout, toolchain and fixtures.
set -euo pipefail
cd "$(dirname "$0")/../.."
export ASTRO_TELEMETRY_DISABLED=1 WRANGLER_SEND_METRICS=false
export npm_config_audit=false npm_config_fund=false
if [[ -n "${KRUN_CI_NPM_REGISTRY:-}" ]]; then
  export npm_config_registry="$KRUN_CI_NPM_REGISTRY" npm_config_replace_registry_host=always
fi

go_static() {
  go vet ./...
  go build ./cmd/krun ./cmd/krun-server
}

case "${1:?check name required}" in
  migrations)
    base=${2:?missing migration base}
    git cat-file -e "$base^{commit}"
    ./scripts/check-migrations.sh "$base"
    ;;
  tls)
    python3 scripts/with-test-tls.py node scripts/check-test-tls.mjs
    ;;
  web)
    node scripts/ci/check-lockfiles.mjs
    npm run check:web-format
    npm run test:permissions
    npm run test:i18n
    npm --prefix web test
    npm run build
    make check-secrets check-static-build check-storage-models
    ;;
  cf-compat)
    bash scripts/ci/cf-compat.sh
    ;;
  workers)
    npm test --prefix workers/builder
    npm run test:vite --prefix workers/builder
    npm test --prefix workers/runtime
    ;;
  example)
    npm ci --prefix examples/workers-fullstack
    npm test --prefix examples/workers-fullstack
    npm run build --prefix examples/workers-fullstack
    ;;
  go-static)
    go_static
    ;;
  go|go-race)
    : "${KRUN_TEST_POSTGRES_URL:?isolated PostgreSQL required}"
    # The serving/validator and protocol tests can skip if the tools are missing.
    workers/runtime/node_modules/.bin/workerd --version
    test "$("${KRUN_TEST_CF:?cf CLI required}" --version)" = 1.1.0
    export KRUN_TEST_WRANGLER_JS="$PWD/workers/builder/node_modules/wrangler/bin/wrangler.js"
    export KRUN_TEST_WRANGLER="$PWD/workers/builder/node_modules/.bin/wrangler"
    test -x "$KRUN_TEST_WRANGLER"
    test -f "$KRUN_TEST_WRANGLER_JS"
    go version
    if [[ "$1" == go ]]; then go_static; fi
    make test-go
    ;;
  access)
    : "${KRUN_TEST_POSTGRES_URL:?isolated PostgreSQL required}"
    go test -count=1 -v -tags accessbrowser ./internal/control -run '^TestAccessApprovalBrowser$'
    # Only the static SPA is needed by the isolated UI fixture.
    ./node_modules/.bin/vite build
    bash tests/ui/run-worker-access.sh
    ;;
  *) echo "Unknown check: $1" >&2; exit 2 ;;
esac
