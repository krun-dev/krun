import assert from "node:assert/strict";
import test from "node:test";
import { loadRuntimeSource } from "./entry-source.mjs";

const runtimeSource = loadRuntimeSource();

function loadRuntimeEntry(tag) {
  return import(
    "data:text/javascript;base64," + Buffer.from(runtimeSource + `\n// ${tag}`).toString("base64")
  );
}

const epoch = "11111111111111111111111111111111";

function baseEnv({ loaderGet, platformFetch, poolFetch } = {}) {
  const version = {
    id: "ver_err_1",
    organization_id: "org_1",
    worker_id: "wrk_1",
    environment: "production",
    artifact_id: "art_1",
    archive_sha256: "0".repeat(64),
  };
  const route = {
    host: "app.example.test",
    enabled: true,
    version: version.id,
    worker_id: version.worker_id,
    environment: version.environment,
    script_name: "demo",
  };
  const bundle = {
    handle: "a".repeat(64),
    config_epoch: epoch,
    target_generation: 1,
    route,
    versions: { [version.id]: version },
  };
  const head = {
    config_epoch: epoch,
    config_current: true,
    config_sync_healthy: true,
    config_fresh: true,
    confirmed_unix_millis: Date.now(),
    verify_millis: 5000,
  };

  return {
    POD_UID: "pod-uid-1",
    RUNTIME_POOL: "default",
    MANAGEMENT_TOKEN: "mgmt-secret",
    RUNTIME_TOKEN: "runtime-secret",
    POOL_COORDINATOR: {
      async fetch(input) {
        const target = typeof input === "string" ? input : input.url;
        if (poolFetch) {
          const override = await poolFetch(target);
          if (override) return override;
        }
        if (target.endsWith("/config/head")) {
          return new Response(JSON.stringify(head), { status: 200 });
        }
        if (target.includes("/config/resolve")) {
          return new Response(JSON.stringify(bundle), { status: 200 });
        }
        return new Response(null, { status: 404 });
      },
    },
    PLATFORM: {
      async fetch(input) {
        const target = typeof input === "string" ? input : input.url;
        if (platformFetch) {
          const override = await platformFetch(target);
          if (override) return override;
        }
        if (target.includes("/assets")) {
          return new Response(JSON.stringify({ files: [], config: null }), { status: 200 });
        }
        return new Response(JSON.stringify({}), { status: 200 });
      },
    },
    LOADER: {
      get:
        loaderGet ??
        (() => ({
          getEntrypoint() {
            return {
              async fetch() {
                throw new Error("boom from user code");
              },
            };
          },
        })),
    },
  };
}

function captureConsoleErrors(fn) {
  const logs = [];
  const original = console.error;
  console.error = (...args) => logs.push(args);
  return Promise.resolve()
    .then(fn)
    .then(
      (result) => {
        console.error = original;
        return { result, logs };
      },
      (error) => {
        console.error = original;
        throw error;
      },
    );
}

test("user Worker uncaught exception returns CF-compatible 500 (code 1101) with user error source", async () => {
  const mod = await loadRuntimeEntry("cf-user-exception");
  const env = baseEnv();
  const serving = new mod.Private(env, {});

  const { result: response, logs } = await captureConsoleErrors(() =>
    serving.fetch(new Request("https://app.example.test/api/crash?secret=1")),
  );

  assert.equal(response.status, 500);
  assert.equal(response.headers.get("x-krun-error-source"), "user");
  assert.equal(response.headers.get("x-krun-error-code"), "WORKER_EXCEPTION");
  assert.equal(response.headers.get("x-krun-version"), "ver_err_1");
  assert.equal(response.headers.get("x-krun-pod"), "pod-uid-1");
  assert.deepEqual(await response.json(), {
    error: "Worker threw exception",
    code: "WORKER_EXCEPTION",
    cf_code: 1101,
  });

  assert.equal(logs.length, 1);
  const parsed = JSON.parse(logs[0][0]);
  assert.equal(parsed.event, "worker_request_failed");
  assert.equal(parsed.error_source, "user");
  assert.equal(parsed.error_code, "WORKER_EXCEPTION");
  assert.equal(parsed.cf_error_code, 1101);
  assert.equal(parsed.phase, "worker_fetch");
  assert.equal(parsed.worker_id, "wrk_1");
  assert.equal(parsed.version_id, "ver_err_1");
  assert.equal(parsed.path, "/api/crash");
  assert.equal(parsed.message, "boom from user code");

  const metrics = await (
    await new mod.Metrics(env, {}).fetch(new Request("http://runtime/metrics"))
  ).text();
  assert.match(metrics, /^krun_worker_errors_total\{source="user",code="WORKER_EXCEPTION"\} 1$/m);
});

test("user Worker resource limit error returns CF-compatible 503 (code 1102) with user error source", async () => {
  const mod = await loadRuntimeEntry("cf-resource-limit");
  const env = baseEnv({
    loaderGet: () => ({
      getEntrypoint() {
        return {
          async fetch() {
            throw new Error("Worker exceeded CPU time limit");
          },
        };
      },
    }),
  });
  const serving = new mod.Private(env, {});

  const { result: response } = await captureConsoleErrors(() =>
    serving.fetch(new Request("https://app.example.test/heavy")),
  );

  assert.equal(response.status, 503);
  assert.equal(response.headers.get("x-krun-error-source"), "user");
  assert.equal(response.headers.get("x-krun-error-code"), "WORKER_RESOURCE_LIMIT");
  assert.deepEqual(await response.json(), {
    error: "Worker exceeded resource limits",
    code: "WORKER_RESOURCE_LIMIT",
    cf_code: 1102,
  });
});

test("platform artifact failure during bundle load returns 503 with platform error source", async () => {
  const mod = await loadRuntimeEntry("cf-platform-artifact");
  const env = baseEnv({
    loaderGet: (_key, load) => ({
      getEntrypoint() {
        return {
          async fetch() {
            await load();
            return new Response("ok");
          },
        };
      },
    }),
    platformFetch: async (url) => {
      if (String(url).includes("/artifacts/")) {
        return new Response("upstream down", { status: 503 });
      }
      return null;
    },
  });
  const serving = new mod.Private(env, {});

  const { result: response, logs } = await captureConsoleErrors(() =>
    serving.fetch(new Request("https://app.example.test/api/data")),
  );

  assert.equal(response.status, 503);
  assert.equal(response.headers.get("x-krun-error-source"), "platform");
  assert.equal(response.headers.get("x-krun-error-code"), "PLATFORM_DEPENDENCY_UNAVAILABLE");
  assert.deepEqual(await response.json(), {
    error: "runtime unavailable",
    code: "PLATFORM_DEPENDENCY_UNAVAILABLE",
  });

  const parsed = JSON.parse(logs[0][0]);
  assert.equal(parsed.event, "runtime_request_failed");
  assert.equal(parsed.error_source, "platform");
  assert.equal(parsed.error_code, "PLATFORM_DEPENDENCY_UNAVAILABLE");
});

test("Management /validate distinguishes platform dependency errors from user candidate errors", async () => {
  const mod = await loadRuntimeEntry("cf-validate-classification");
  const candidate = {
    id: "ver_val_1",
    organization_id: "org_1",
    worker_id: "wrk_1",
    environment: "production",
    artifact_id: "art_1",
    archive_sha256: "0".repeat(64),
  };

  // 1. Platform dependency error (artifact download failed) -> DEPENDENCY_UNAVAILABLE
  const depEnv = baseEnv({
    loaderGet: (_key, load) => ({
      getEntrypoint() {
        return {
          async ping() {
            await load();
          },
        };
      },
    }),
  });
  const mgmtDep = new mod.Management(depEnv, {});
  const { result: depResp } = await captureConsoleErrors(() =>
    mgmtDep.fetch(
      new Request("http://runtime:8083/validate", {
        method: "POST",
        headers: {
          authorization: "Bearer mgmt-secret",
          "content-type": "application/json",
        },
        body: JSON.stringify({
          version: candidate,
          artifact: {
            storage: { invalid: true },
            object_key: "bundle.tar.gz",
            size: 10,
            archive_sha256: "0".repeat(64),
          },
        }),
      }),
    ),
  );
  assert.equal(depResp.status, 503);
  assert.deepEqual(await depResp.json(), {
    code: "DEPENDENCY_UNAVAILABLE",
    error_source: "platform",
    error_code: "ARTIFACT_UNAVAILABLE",
    error: "runtime validation failed",
  });

  // 2. User Worker code failure during validation ping -> CANDIDATE_INVALID
  const userEnv = baseEnv({
    loaderGet: () => ({
      getEntrypoint() {
        return {
          async ping() {
            throw new SyntaxError("Unexpected token in user worker");
          },
        };
      },
    }),
  });
  const mgmtUser = new mod.Management(userEnv, {});
  const { result: userResp } = await captureConsoleErrors(() =>
    mgmtUser.fetch(
      new Request("http://runtime:8083/validate", {
        method: "POST",
        headers: {
          authorization: "Bearer mgmt-secret",
          "content-type": "application/json",
        },
        body: JSON.stringify({
          version: candidate,
          artifact: {
            storage: { invalid: true },
            object_key: "bundle.tar.gz",
            size: 10,
            archive_sha256: "0".repeat(64),
          },
        }),
      }),
    ),
  );
  assert.equal(userResp.status, 503);
  assert.deepEqual(await userResp.json(), {
    code: "CANDIDATE_INVALID",
    error_source: "user",
    error_code: "CANDIDATE_INVALID",
    error: "runtime validation failed",
  });
});
