#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../.."
task_arch="${1:?Supply the target architecture}"
mkdir -p deploy/workers-kind/generated
# The verification image serves the same exported static console as OSS.
if [[ -z "${KRUN_DEV_KIND_CONFIG:-}" && -d node_modules ]]; then npm run build; fi
if [[ -f dist/console/index.html ]]; then
  mkdir -p deploy/workers-kind/generated/console
  cp -R dist/console/. deploy/workers-kind/generated/console/
fi
if [[ ! -f deploy/workers-kind/generated/console/index.html ]]; then
  echo "Build the static console with npm ci && npm run build before deployment" >&2
  exit 1
fi
if ! command -v openssl >/dev/null; then
  echo "OpenSSL is required to create the local Git fixture certificate" >&2
  exit 1
fi
(
  umask 077
  openssl req -x509 -newkey rsa:2048 -nodes -days 30 -sha256 \
    -config deploy/workers-kind/git-mock/ca.cnf \
    -keyout deploy/workers-kind/generated/git-mock-ca.key \
    -out deploy/workers-kind/generated/git-mock-ca.crt
  openssl req -new -newkey rsa:2048 -nodes -sha256 \
    -config deploy/workers-kind/git-mock/server.cnf \
    -keyout deploy/workers-kind/generated/git-mock.key \
    -out deploy/workers-kind/generated/git-mock.csr
  openssl x509 -req -days 30 -sha256 -set_serial 1 \
    -CA deploy/workers-kind/generated/git-mock-ca.crt \
    -CAkey deploy/workers-kind/generated/git-mock-ca.key \
    -extfile deploy/workers-kind/git-mock/server.ext \
    -in deploy/workers-kind/generated/git-mock.csr \
    -out deploy/workers-kind/generated/git-mock.crt
)
if command -v go >/dev/null; then
  CGO_ENABLED=0 GOOS=linux GOARCH="$task_arch" go build -trimpath -o deploy/workers-kind/generated/krun-server ./cmd/krun-server
elif [[ ! -x deploy/workers-kind/generated/krun-server ]]; then
  echo "Provide Go 1.26, or cross-compile an executable generated/krun-server before copying the source" >&2
  exit 1
else
  python3 - deploy/workers-kind/generated/krun-server "$task_arch" <<'PY'
import pathlib
import mmap
import struct
import sys

binary = pathlib.Path(sys.argv[1])
expected = {'amd64': 62, 'arm64': 183}[sys.argv[2]]
with binary.open('rb') as stream:
    header = stream.read(20)
if len(header) < 20 or header[:4] != b'\x7fELF':
    raise SystemExit(f'{binary} is not a Linux ELF binary; rebuild it for linux/{sys.argv[2]}')
byte_order = {1: '<', 2: '>'}.get(header[5])
if byte_order is None or struct.unpack(byte_order + 'H', header[18:20])[0] != expected:
    raise SystemExit(f'{binary} does not target linux/{sys.argv[2]}; rebuild it before deploying')
with binary.open('rb') as stream, mmap.mmap(stream.fileno(), 0, access=mmap.ACCESS_READ) as contents:
    if contents.find(b'build\tGOOS=linux\n') < 0 or contents.find(f'build\tGOARCH={sys.argv[2]}\n'.encode()) < 0:
        raise SystemExit(f'{binary} Go build metadata does not target linux/{sys.argv[2]}')
PY
fi
