#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../.."
case "${1:?image component required}" in
  builder)
    options=(--tmpfs /tmp:rw,noexec,nosuid,size=16m)
    ;;
  runtime)
    options=(--cpus 4 --memory 8g --tmpfs /tmp:rw,mode=1777
      --mount "type=bind,src=$PWD/workers/runtime/test,dst=/app/test,readonly"
      --mount "type=bind,src=$PWD/workers/runtime/node_modules/ws,dst=/app/node_modules/ws,readonly")
    ;;
  *) exit 2 ;;
esac
image="krun-worker-$1:test"
docker build -t "$image" "workers/$1"
docker run --rm -i --read-only "${options[@]}" --entrypoint sh "$image" -s -- "$1" < scripts/ci/image-tests.sh
