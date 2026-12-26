"""Run one test command with a private, per-job TLS directory for krun.test."""

import base64
import json
import os
from pathlib import Path
import ssl
import subprocess
import sys
import tempfile


FILES = ("ca.crt", "tls.crt", "tls.key")
HOSTS = ("krun.test", "console.krun.test", "access.krun.test", "sso.krun.test",
         "demo.workers.krun.test", "demo.apps.krun.test")


def openssl(*args):
    subprocess.run(["openssl", *args], check=True, stdin=subprocess.DEVNULL,
                   stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)


def generate(directory):
    # Signing material is discarded before the test command starts.
    with tempfile.TemporaryDirectory() as work:
        key = str(Path(work) / "issuer.key")
        csr = str(Path(work) / "site.csr")
        extensions = Path(work) / "site.ext"
        ca = str(directory / "ca.crt")
        args = ("req", "-new", "-newkey", "ec", "-pkeyopt", "ec_paramgen_curve:P-256", "-nodes")
        openssl(*args, "-x509", "-days", "1", "-subj", "/CN=Krun ephemeral test CA",
                "-keyout", key, "-out", ca, "-addext", "basicConstraints=critical,CA:TRUE,pathlen:0",
                "-addext", "keyUsage=critical,keyCertSign,cRLSign",
                "-addext", "nameConstraints=critical,permitted;DNS:krun.test,"
                "excluded;IP:0.0.0.0/0.0.0.0,excluded;IP:0:0:0:0:0:0:0:0/0:0:0:0:0:0:0:0")
        openssl(*args, "-subj", "/CN=krun.test", "-out", csr,
                "-keyout", str(directory / "tls.key"))
        extensions.write_text(
            "basicConstraints=critical,CA:FALSE\nkeyUsage=critical,digitalSignature\n"
            "extendedKeyUsage=serverAuth\n"
            "subjectAltName=DNS:krun.test,DNS:*.krun.test,DNS:*.workers.krun.test,DNS:*.apps.krun.test\n"
        )
        openssl("x509", "-req", "-in", csr, "-CA", ca, "-CAkey", key, "-CAcreateserial",
                "-CAserial", str(Path(work) / "ca.srl"), "-days", "1", "-extfile", str(extensions),
                "-out", str(directory / "tls.crt"))


def prepare(directory):
    bundle = os.environ.pop("KRUN_TEST_TLS_BUNDLE", "")
    local = os.environ.pop("KRUN_TEST_TLS_SOURCE_DIR", "")
    if local and not os.environ.get("CI") and not bundle:
        for name in FILES:
            (directory / name).write_bytes((Path(local) / name).read_bytes())
        return "fixed"
    if os.environ.get("GITLAB_CI") and os.environ.get("CI_COMMIT_REF_PROTECTED") != "true":
        bundle = ""
    if bundle:
        try:
            encoded = Path(bundle).read_bytes()
        except OSError:
            print("TLS bundle unavailable", file=sys.stderr)
        else:
            data = json.loads(base64.b64decode(encoded.strip(), validate=True))
            if not isinstance(data, dict) or set(data) != set(FILES):
                raise ValueError
            for name in FILES:
                (directory / name).write_text(data[name], encoding="ascii")
            return "fixed"
    generate(directory)
    return "ephemeral"


def verify(directory):
    chain = str(directory / "tls.crt")
    context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
    context.load_cert_chain(chain, directory / "tls.key", password=b"")
    for host in HOSTS:
        openssl("verify", "-trusted", str(directory / "ca.crt"), "-untrusted", chain,
                "-purpose", "sslserver", "-verify_hostname", host, chain)


def main():
    with tempfile.TemporaryDirectory(prefix="krun-tls-") as work:
        directory = Path(work)
        previous = os.umask(0o077)
        try:
            mode = prepare(directory)
            verify(directory)
        except (ValueError, TypeError, OSError, subprocess.CalledProcessError):
            sys.exit("TLS setup failed: check the bundle, key pair, chain, names, dates and OpenSSL")
        finally:
            os.umask(previous)
        print(f"krun.test TLS verified ({mode})", flush=True)
        if len(sys.argv) > 1:
            env = dict(os.environ, KRUN_TEST_TLS_DIR=work, KRUN_TEST_TLS_MODE=mode,
                       NODE_EXTRA_CA_CERTS=str(directory / "ca.crt"))
            return subprocess.run(sys.argv[1:], env=env).returncode


if __name__ == "__main__":
    sys.exit(main())
