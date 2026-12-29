#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../.."

# Same MinIO release as deploy/workers-kind/Dockerfile.minio. Verify cached
# binaries too. Never connect the compatibility suite to an existing bucket.
release=RELEASE.2025-09-07T16-13-09Z
platform=$(node -p 'process.platform+"-"+(process.arch==="x64"?"amd64":process.arch)')
case "$platform" in
  linux-amd64) sha=7c5bd8512c6e966455b1d198209358b2d191c77a83ab377c4073281065fb855f ;;
  linux-arm64) sha=5c83cd2cf151717ba0243f73e1c7802ff36e272b67144bdd7f1f7d684fd6f03d ;;
  darwin-amd64) sha=4759080aeef7385aaceaac1131c30aaeb99605921553967dc6d3ef4e16ac64f9 ;;
  darwin-arm64) sha=7c3b3039b76e55a1b80935848ed83998d5e8d317374f87851f46a019ff5c0aa4 ;;
  *) echo "Unsupported MinIO platform: $platform" >&2; exit 1 ;;
esac
name=minio.$platform.$release
binary=.data/cf-compat/$name
mkdir -p .data/cf-compat
rm -f test-results/cf-compat/{report.json,summary.md}
verify() {
  node -e '
    const fs = require("node:fs");
    const { hash } = require("node:crypto");
    if (hash("sha256", fs.readFileSync(process.argv[1])) !== process.argv[2]) {
      throw new Error("MinIO checksum mismatch: " + process.argv[1]);
    }
  ' "$1" "$sha"
}
if [[ ! -f "$binary" ]]; then
  tmp=$(mktemp .data/cf-compat/download.XXXXXXXX)
  trap 'rm -f "$tmp"' EXIT
  python3 - "https://github.com/minio/minio/releases/download/$release/$name" "$tmp" <<'PYTHON'
import shutil
import sys
import time
import urllib.request

for attempt in range(3):
    try:
        with urllib.request.urlopen(sys.argv[1], timeout=40) as response, open(sys.argv[2], "wb") as output:
            shutil.copyfileobj(response, output)
        break
    except OSError:
        if attempt == 2:
            raise
        time.sleep(2)
PYTHON
  verify "$tmp"
  mv "$tmp" "$binary"
else
  verify "$binary"
fi
chmod +x "$binary"
node --test tests/cf-compat/report.test.mjs
node tests/cf-compat/run.mjs "$binary"
