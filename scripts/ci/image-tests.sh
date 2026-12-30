#!/bin/sh
# Passed on stdin to sh inside the final image filesystem.
set -eu
cd /app
test "$(id -u)" = 1000
test ! -w /app
case "$1" in
  builder)
    test ! -e /app/package-lock.json
    test ! -e /usr/local/lib/node_modules/npm
    test ! -e /usr/local/bin/npm
    test ! -e /usr/local/bin/npx
    for pkg in undici ip-address tar glob minimatch promzard; do
      test ! -e "/app/node_modules/npm/node_modules/$pkg"
    done
    export HOME=/tmp WRANGLER_SEND_METRICS=false WRANGLER_LOG_PATH=/tmp/ci-wrangler.log
    test "$(node_modules/.bin/wrangler --version | tail -n 1)" = 4.173.1
    ;;
  runtime)
    export KRUN_TEST_SUPERVISOR=/usr/local/bin/krun-runtime-supervisor
    # Compare against the shipped validator, including images on a pinned fork.
    expected="$(node --input-type=module -e 'import { COMPATIBILITY_DATE_MAX } from "./manifest.js"; console.log(COMPATIBILITY_DATE_MAX)')"
    node_modules/.bin/workerd --version | grep -Fx "workerd $expected"
    if [ "$(node -p 'process.arch')" = arm64 ] && [ ! -f /app/.workerd-metrics ]; then
      echo "Standard ARM64 workerd has no per-version CPU or memory extensions"
    else
      export KRUN_TEST_EXPECT_CPU_METRICS=1 KRUN_TEST_EXPECT_MEMORY_METRICS=1
    fi
    node /app/test/r2-workerd-smoke.mjs
    node /app/test/r2-workerd-smoke.mjs --access
    ;;
  *) exit 2 ;;
esac
