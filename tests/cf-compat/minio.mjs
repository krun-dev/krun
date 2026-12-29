import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { randomUUID } from "node:crypto";
import { once } from "node:events";
import { mkdtemp, rm } from "node:fs/promises";
import { createServer } from "node:net";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { setTimeout as delay } from "node:timers/promises";
import { createR2Bucket } from "../../workers/runtime/storage/binding.js";
import {
  prepareStorageRequest,
  createCursor,
  createMultipartToken,
} from "../../workers/runtime/storage/signer.js";
import { signRequest } from "../../workers/runtime/storage/signature.js";

async function freeAddress() {
  const server = createServer().listen(0, "127.0.0.1");
  await once(server, "listening");
  const address = "127.0.0.1:" + server.address().port;
  await new Promise((resolve) => server.close(resolve));
  return address;
}

function bucket(grant) {
  const signer = {
    sign: (...args) => prepareStorageRequest(grant, ...args),
    cursor: (...args) => createCursor(grant, ...args),
    multipartToken: (...args) => createMultipartToken(grant, ...args),
  };
  const transport = {
    async fetch(url, init) {
      assert.equal(new URL(url).origin, grant.endpoint);
      const response = await fetch(url, {
        ...init,
        duplex: "half",
        signal: AbortSignal.any([init.signal, AbortSignal.timeout(10000)]),
      });
      if (response.status >= 500 || response.status === 403) {
        throw new Error("MinIO request failed: " + response.status);
      }
      return response;
    },
  };
  return createR2Bucket(signer, transport);
}

export async function withMinio(binary, run) {
  const address = await freeAddress();
  const grant = {
    endpoint: "http://" + address,
    addressing_style: "path",
    bucket: "krun-compat",
    region: "us-east-1",
    access_key_id: "compat",
    secret_access_key: randomUUID(),
    cursor_key: randomUUID(),
    bucket_id: "test",
    store_id: "test",
  };
  const directory = await mkdtemp(join(tmpdir(), "krun-compat-"));
  const child = spawn(resolve(binary), ["server", "--quiet", "--address", address, "data"], {
    cwd: directory,
    stdio: ["ignore", "ignore", "inherit"],
    env: {
      HOME: directory,
      MINIO_BROWSER: "off",
      MINIO_UPDATE: "off",
      MINIO_ROOT_USER: grant.access_key_id,
      MINIO_ROOT_PASSWORD: grant.secret_access_key,
    },
  });
  const stopped = new Promise((resolve) => child.once("close", resolve));
  try {
    await once(child, "spawn");
    for (let attempt = 0; ; attempt++) {
      assert.ok(attempt < 100 && child.exitCode === null, "MinIO did not start");
      const health = await fetch(grant.endpoint + "/minio/health/ready", {
        signal: AbortSignal.timeout(1000),
      }).catch(() => null);
      if (health?.ok) {
        break;
      }
      await delay(100);
    }
    const { url, headers } = await signRequest(grant, "PUT", "");
    // The readiness endpoint can turn green before the object API accepts
    // writes. Retry only fixture creation, never a compatibility operation.
    for (let attempt = 0; ; attempt++) {
      const created = await fetch(url, {
        redirect: "error",
        method: "PUT",
        headers,
        signal: AbortSignal.timeout(10000),
      });
      await created.body?.cancel();
      if (created.status !== 503 || attempt >= 4) {
        assert.equal(created.status, 200, "MinIO bucket creation failed");
        break;
      }
      await delay(100 * (attempt + 1));
    }
    await run((line) => bucket({ ...grant, prefix: "compat/" + line + "/" }));
    assert.ok(child.exitCode === null && child.signalCode === null, "MinIO exited during the test");
  } finally {
    child.kill();
    const timeout = setTimeout(() => child.kill("SIGKILL"), 5000);
    await stopped;
    clearTimeout(timeout);
    await rm(directory, { recursive: true, force: true });
  }
}
