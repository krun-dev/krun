"""Fetch the pinned MinIO test binary. Never use a configured storage endpoint."""
import gzip
import hashlib
import os
import platform
import shutil
import sys
import tempfile
import time
import urllib.request
from pathlib import Path

# Same release as deploy/workers-kind/Dockerfile.minio.
RELEASE = "RELEASE.2025-09-07T16-13-09Z"
DIGESTS = {
    "linux-amd64": "7c5bd8512c6e966455b1d198209358b2d191c77a83ab377c4073281065fb855f",
    "linux-arm64": "5c83cd2cf151717ba0243f73e1c7802ff36e272b67144bdd7f1f7d684fd6f03d",
    "darwin-amd64": "4759080aeef7385aaceaac1131c30aaeb99605921553967dc6d3ef4e16ac64f9",
    "darwin-arm64": "7c3b3039b76e55a1b80935848ed83998d5e8d317374f87851f46a019ff5c0aa4",
}


def download(name, target):
    if os.environ.get("GITLAB_CI") == "true":
        api = os.environ["CI_API_V4_URL"]
        project = os.environ["CI_PROJECT_ID"]
        url = f"{api}/projects/{project}/packages/generic/krun-ci-minio/2025.09.07/{name}.gz"
        request = urllib.request.Request(url)
        request.add_unredirected_header("JOB-TOKEN", os.environ["CI_JOB_TOKEN"])
        with urllib.request.urlopen(request, timeout=60) as response:
            with gzip.GzipFile(fileobj=response) as raw:
                shutil.copyfileobj(raw, target)
    else:
        url = f"https://github.com/minio/minio/releases/download/{RELEASE}/{name}"
        with urllib.request.urlopen(url, timeout=60) as response:
            shutil.copyfileobj(response, target)


def verify(path, digest):
    if hashlib.sha256(path.read_bytes()).hexdigest() != digest:
        raise SystemExit(f"MinIO checksum mismatch: {path}")


def main():
    arch = {"x86_64": "amd64", "aarch64": "arm64"}.get(platform.machine(), platform.machine())
    system = f"{sys.platform}-{arch}"
    if system not in DIGESTS:
        raise SystemExit(f"Unsupported MinIO platform: {system}")
    name = f"minio.{system}.{RELEASE}"
    binary = Path(".data/cf-compat") / name
    binary.parent.mkdir(parents=True, exist_ok=True)
    if binary.is_file():
        verify(binary, DIGESTS[system])
    else:
        print(f"Downloading {name}", file=sys.stderr, flush=True)
        with tempfile.TemporaryDirectory(dir=binary.parent) as directory:
            tmp = Path(directory) / name
            for attempt in range(3):
                try:
                    with tmp.open("wb") as target:
                        download(name, target)
                    break
                except OSError as error:
                    if attempt == 2:
                        raise
                    print(f"MinIO download failed ({error}), retrying", file=sys.stderr, flush=True)
                    time.sleep(2)
            verify(tmp, DIGESTS[system])
            tmp.replace(binary)
    binary.chmod(0o700)
    print(binary)


if __name__ == "__main__":
    main()
