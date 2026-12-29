#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../.."
rm -f test-results/cf-compat/{report.json,summary.md}
node --test tests/cf-compat/report.test.mjs
binary=$(python3 scripts/ci/cf-minio.py)
node tests/cf-compat/run.mjs "$binary"
node tests/cf-compat/check-docs.mjs
