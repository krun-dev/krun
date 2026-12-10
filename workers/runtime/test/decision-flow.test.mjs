import { fixtureRead, readObjectURL } from "./read-grant.mjs";
// Executes the real workers/runtime/entry.js decision flow in Node with stubbed
// bindings (PLATFORM, LOADER, fetch). Not a substitute for kind e2e, but it runs
// the actual shipped code rather than a re-implementation.
import { writeFileSync, mkdtempSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, dirname } from "node:path";
import { fileURLToPath } from "node:url";
import { gzipSync } from "node:zlib";
import assert from "node:assert/strict";
import { fixtureConfigEpoch, loadRuntimeSource } from "./entry-source.mjs";
const here = dirname(fileURLToPath(import.meta.url));
const patched = loadRuntimeSource();
const tmp = join(mkdtempSync(join(tmpdir(), "krun-entry-")), "entry.mjs");
writeFileSync(tmp, patched);
// workerd gives each isolate a single env, so entry.js caches the snapshot at
// module scope. Each scenario needs a fresh module instance to model that.
let instance = 0;
const freshEntry = () => import(tmp + "?v=" + Date.now() + "-" + instance++);
const entry = await freshEntry();
const encoder = new TextEncoder();
async function digest(bytes) {
  const raw = typeof bytes === "string" ? encoder.encode(bytes) : bytes;
  return [...new Uint8Array(await crypto.subtle.digest("SHA-256", raw))]
    .map((x) => x.toString(16).padStart(2, "0"))
    .join("");
}
function tarFile(name, bytes) {
  bytes = Buffer.from(bytes);
  const header = Buffer.alloc(512);
  let base = name;
  let prefix = "";
  if (Buffer.byteLength(base, "utf8") > 100) {
    const parts = name.split("/");
    while (parts.length > 1 && Buffer.byteLength(parts.join("/"), "utf8") > 100) {
      prefix += (prefix ? "/" : "") + parts.shift();
    }
    base = parts.join("/");
  }
  if (Buffer.byteLength(base, "utf8") > 100 || Buffer.byteLength(prefix, "utf8") > 155) {
    throw new Error("test path exceeds ustar");
  }
  header.write(base, 0, 100, "utf8");
  if (prefix) {
    header.write(prefix, 345, 155, "utf8");
  }
  const octal = (offset, length, value) =>
    header.write(value.toString(8).padStart(length - 1, "0") + "\0", offset, length, "ascii");
  octal(100, 8, 0o644);
  octal(108, 8, 0);
  octal(116, 8, 0);
  octal(124, 12, bytes.length);
  octal(136, 12, 0);
  header.fill(32, 148, 156);
  header[156] = 48;
  header.write("ustar\0", 257, 6, "ascii");
  header.write("00", 263, 2, "ascii");
  const sum = header.reduce((value, byte) => value + byte, 0);
  header.write(sum.toString(8).padStart(6, "0") + "\0 ", 148, 8, "ascii");
  return Buffer.concat([header, bytes, Buffer.alloc((512 - (bytes.length % 512)) % 512)]);
}
function artifactArchive(manifest, moduleFiles, assetFiles = {}) {
  const parts = [tarFile("manifest.json", JSON.stringify(manifest))];
  for (const [name, bytes] of Object.entries(moduleFiles)) {
    parts.push(tarFile("modules/" + name, bytes));
  }
  for (const [name, bytes] of Object.entries(assetFiles)) {
    parts.push(tarFile("assets/" + name, bytes));
  }
  return new Uint8Array(gzipSync(Buffer.concat([...parts, Buffer.alloc(1024)])));
}
const version = {
  id: "rel_test",
  worker_id: "svc",
  organization_id: "org",
  environment: "production",
  artifact_id: "art",
  archive_sha256: "a".repeat(64),
  module_sha256: "b".repeat(64),
  variables: {},
  pool: "default",
};
const files = {
  "index.html": "<!doctype html><title>root</title>",
  "about.html": "<!doctype html><h1>about</h1>",
  "docs.html": "<!doctype html><h1>docs</h1>",
  "assets/app-0123abcd.js": 'console.log("hashed")',
  LICENSE: "runtime fixture license",
};
const meta = {};
for (const [name, text] of Object.entries(files)) {
  meta[name] = {
    sha256: await digest(text),
    size: text.length,
    type: name.endsWith(".js")
      ? "application/javascript; charset=utf-8"
      : name.endsWith(".html")
        ? "text/html; charset=utf-8"
        : "application/octet-stream",
  };
}
const config = {
  directory: "public",
  run_worker_first: ["/api/*", "!/api/docs/*"],
  not_found_handling: "single-page-application",
  html_handling: "auto-trailing-slash",
};
const downloads = [];
const configObjects = new Map();
const artifactObjects = new Map();
globalThis.fetch = async (url) => {
  const raw = readObjectURL(url instanceof Request ? url.url : String(url)).href;
  if (raw.startsWith("http://config.test/")) {
    const key = raw.replace("http://config.test/", "");
    downloads.push("config:" + key);
    if (!configObjects.has(key)) {
      return new Response("missing", { status: 404 });
    }
    return new Response(configObjects.get(key), { status: 200 });
  }
  if (raw.startsWith("http://artifacts.test/")) {
    const key = raw.replace("http://artifacts.test/", "");
    if (!artifactObjects.has(key)) {
      return new Response("missing", { status: 404 });
    }
    return new Response(artifactObjects.get(key), { status: 200 });
  }
  const key = raw.replace("http://assets.test/", "");
  downloads.push(key);
  if (!(key in files)) {
    return new Response("missing", { status: 404 });
  }
  return new Response(files[key], {
    status: 200,
    headers: {
      "content-length": String(meta[key].size),
      "content-type": meta[key].type,
      "x-amz-meta-krun-sha256": meta[key].sha256,
    },
  });
};
function platformFor(manifestConfig, fileList, rel, options = {}) {
  const changes = options.changes || [];
  let route = {
    host: "w-test.workers.test",
    path: "/",
    enabled: true,
    version: rel.id,
    ...(options.expires ? { expires_at: options.expires } : {}),
    ...options.route,
  };
  let revision = options.revision || 1;
  const versions = new Map([[rel.id, rel], ...Object.entries(options.versions || {})]);
  return {
    async fetch(request) {
      const url = new URL(request.url);
      const path = url.pathname.replace("/api/internal/workers", "");
      if (path === "/config/snapshot") {
        return Response.json({
          pool: "default",
          config_epoch: fixtureConfigEpoch,
          config_revision: revision,
          lazy_routes: true,
          routes: [],
          versions: {},
        });
      }
      if (path.startsWith("/config/routes/")) {
        const override = options.routeLookup?.();
        return Response.json({
          pool: "default",
          config_epoch: fixtureConfigEpoch,
          config_revision: revision,
          routes: options.managedRoutes ? [] : [override?.route ?? route],
          managed_routes: options.managedRoutes,
          versions: override?.versions ?? Object.fromEntries(versions),
        });
      }
      if (path.startsWith("/config/changes")) {
        if (changes.length) {
          const batch = changes.shift();
          revision = batch.to;
          for (const op of batch.ops) {
            if (op.type === "version_put") {
              versions.set(op.version.id, op.version);
            }
            if (op.type === "route_upsert") {
              route = op.route;
            }
          }
          return Response.json({ ...batch, config_epoch: fixtureConfigEpoch });
        }
        return new Response(null, {
          status: 204,
          headers: { "x-krun-config-epoch": fixtureConfigEpoch },
        });
      }
      if (path === "/version-overrides/authorize") {
        return options.authorizeOverride(await request.json());
      }
      if (path === "/ack") {
        return Response.json({ ok: true });
      }
      if (path === "/versions/" + rel.id + "/hyperdrive-direct" && options.hyperdrive) {
        return Response.json(options.hyperdrive);
      }
      if (path === "/artifacts/" + rel.artifact_id && options.artifact) {
        return Response.json(options.artifact);
      }
      const assetMatch = path.match(/^\/versions\/([^/]+)\/assets$/);
      if (assetMatch) {
        const id = decodeURIComponent(assetMatch[1]);
        const assets = options.versionAssets?.[id];
        return Response.json({
          version_id: id,
          config: assets?.config ?? (id === rel.id ? manifestConfig : null),
          files: assets?.files ?? (id === rel.id ? fileList : []),
          storage: fixtureRead("http://assets.test/index.html").storage,
        });
      }
      if (path === "/versions/" + rel.id + "/assets/credentials") {
        return Response.json(fixtureRead("http://assets.test/index.html").storage);
      }

      return new Response("not found", { status: 404 });
    },
  };
}
function makeEnv(manifestConfig, fileList, relId = version.id, options = {}) {
  const rel = { ...version, ...(options.version || {}), id: relId };
  const workerResponses = [];
  const env = {
    POD_NAME: "pod",
    POD_UID: "uid",
    RUNTIME_TOKEN: "t",
    MANAGEMENT_TOKEN: "m",
    ASSETS_CACHE_MAX: "1048576",
    PLATFORM: platformFor(manifestConfig, fileList, rel, options),
  };
  let loaded;
  env.LOADER = {
    get(key, factory) {
      if (options.exerciseLoader && !loaded) {
        loaded = Promise.resolve().then(factory);
      }
      env.__loaderKey = key;
      env.__loaderConfig = loaded;
      return {
        getEntrypoint() {
          return {
            async ping() {
              if (loaded) {
                await loaded;
              }
              return { ok: true };
            },
            async fetch(request) {
              if (loaded) {
                await loaded;
              }
              workerResponses.push(new URL(request.url).pathname);
              if (options.workerResponse) {
                return options.workerResponse(request, key, workerResponses.length);
              }
              return Response.json({ worker: true, path: new URL(request.url).pathname });
            },
          };
        },
      };
    },
  };
  env.__workerResponses = workerResponses;
  return env;
}
async function call(handler, path, headers = {}) {
  return handler.fetch(new Request("http://w-test.workers.test" + path, { headers }));
}
const fileList = Object.entries(meta).map(([path, m]) => ({
  path,
  sha256: m.sha256,
  size_bytes: m.size,
  content_type: m.type,
}));
const env = makeEnv(config, fileList);
const handler = new entry.Private(env, {});
let failures = 0;
async function check(name, run) {
  try {
    await run();
    console.log("  ok  " + name);
  } catch (e) {
    failures++;
    console.log("  FAIL " + name + " :: " + e.stack);
  }
}
await check(
  "shared host dispatches to one Worker and preserves the request URL and response",
  async () => {
    const host = "shop.apps.test";
    const web = { ...version, id: "rel-web", worker_id: "web" };
    const api = { ...version, id: "rel-api", worker_id: "api" };
    const rule = (target, path, enabled = true) => ({
      host,
      match: "prefix",
      path,
      worker_id: target.worker_id,
      environment: "production",
      enabled,
      version: target.id,
    });
    const managedEnv = makeEnv(null, [], web.id, {
      version: web,
      versions: { [api.id]: api },
      managedRoutes: [rule(web, "/"), rule(api, "/api"), rule(api, "/api/paused", false)],
      workerResponse: (request) =>
        Response.json(
          { url: request.url, gatewayRoute: request.headers.get("x-krun-route") },
          { status: new URL(request.url).pathname.endsWith("/missing") ? 404 : 200 },
        ),
    });
    const handler = new (await freshEntry()).Private(managedEnv, {});
    const invoke = (path, gatewayRoute) =>
      handler.fetch(
        new Request("https://" + host + path, {
          headers: gatewayRoute ? { "x-krun-route": gatewayRoute } : {},
        }),
      );
    const original = "/api/orders?limit=1";
    const result = await invoke(original, "api:prefix:/api");
    assert.equal(result.headers.get("x-krun-version"), api.id);
    const served = await result.json();
    assert.equal(served.url, "https://" + host + original);
    assert.equal(served.gatewayRoute, null);
    assert.equal((await invoke(original, "previous-worker:prefix:/api")).status, 404);
    assert.equal((await invoke(original, "web:prefix:/")).status, 404);
    const fallback = await invoke("/apix");
    assert.equal(fallback.headers.get("x-krun-version"), web.id);
    const missing = await invoke("/api/missing");
    assert.equal(missing.status, 404);
    assert.equal(missing.headers.get("x-krun-version"), api.id);
    assert.equal((await invoke("/api/paused")).status, 410);
    assert.equal((await invoke("/api%2fpaused")).status, 400);
    assert.deepEqual(managedEnv.__workerResponses, ["/api/orders", "/apix", "/api/missing"]);
  },
);

await check("run_worker_first positive hits the worker", async () => {
  const r = await call(handler, "/api/hello");
  assert.equal(r.status, 200);
  assert.equal((await r.json()).worker, true);
});
await check("negated pattern skips the worker and serves the asset", async () => {
  const r = await call(handler, "/api/docs/docs");
  assert.equal(r.status, 200, "expected asset path, got " + r.status);
});
await check("/ serves index.html", async () => {
  const r = await call(handler, "/");
  assert.equal(r.status, 200);
  assert.match(await r.text(), /<title>root<\/title>/);
  assert.equal(r.headers.get("content-type"), "text/html; charset=utf-8");
});
await check("/about serves about.html", async () => {
  const r = await call(handler, "/about");
  assert.equal(r.status, 200);
  assert.match(await r.text(), /about page|about<\/h1>/);
});
await check("/about.html redirects 307 to /about", async () => {
  const r = await call(handler, "/about.html");
  assert.equal(r.status, 307);
  assert.equal(r.headers.get("location"), "/about");
});
await check("navigation miss falls back to SPA shell with 200", async () => {
  const r = await call(handler, "/dashboard", { "sec-fetch-mode": "navigate" });
  assert.equal(r.status, 200);
  assert.match(await r.text(), /<title>root<\/title>/);
});
await check("non-navigation miss goes to the worker", async () => {
  const r = await call(handler, "/dashboard");
  assert.equal(r.status, 200);
  assert.equal((await r.json()).worker, true);
});
await check("asset response carries ETag and 304 on revalidation", async () => {
  const first = await call(handler, "/");
  const etag = first.headers.get("etag");
  assert.ok(etag, "missing etag");
  const second = await call(handler, "/", { "if-none-match": etag });
  assert.equal(second.status, 304);
});
await check("response advertises version and pod identity", async () => {
  const r = await call(handler, "/");
  assert.equal(r.headers.get("x-krun-version"), version.id);
  assert.equal(r.headers.get("x-krun-pod"), "uid");
});
await check("hashed asset gets immutable caching", async () => {
  const r = await call(handler, "/assets/app-0123abcd.js");
  assert.equal(r.status, 200);
  assert.match(r.headers.get("cache-control") || "", /immutable/);
});
await check("extensionless asset is opaque and disables content sniffing", async () => {
  const r = await call(handler, "/LICENSE");
  assert.equal(r.status, 200);
  assert.equal(await r.text(), "runtime fixture license");
  assert.equal(r.headers.get("content-type"), "application/octet-stream");
  assert.equal(r.headers.get("x-content-type-options"), "nosniff");
});
await check("asset bytes are cached in the LRU (single download)", async () => {
  const before = downloads.filter((d) => d === "index.html").length;
  await call(handler, "/");
  const after = downloads.filter((d) => d === "index.html").length;
  assert.equal(after, before, "index.html was re-downloaded");
});
await check(
  "one manifest grant serves different cold files without per-file platform calls",
  async () => {
    const mod = await freshEntry();
    const local = makeEnv(config, fileList);
    const original = local.PLATFORM.fetch;
    const calls = [];
    local.PLATFORM.fetch = async (request) => {
      calls.push(new URL(request.url).pathname);
      return original(request);
    };
    const entry = new mod.Private(local, {});
    for (const path of ["/", "/about", "/LICENSE"]) {
      const response = await call(entry, path);
      assert.equal(response.status, 200);
      await response.text();
    }
    assert.equal(calls.filter((path) => path.endsWith("/assets")).length, 1);
    assert.equal(calls.filter((path) => path.includes("/assets/")).length, 0);
  },
);
await check("expired grants renew only on cache misses and renewal fails closed", async () => {
  const mod = await freshEntry();
  const local = makeEnv(config, fileList);
  const original = local.PLATFORM.fetch;
  let renewals = 0;
  let unavailable = false;
  local.PLATFORM.fetch = async (request) => {
    const path = new URL(request.url).pathname;
    if (path.endsWith("/assets/credentials")) {
      renewals++;
      assert.equal(request.method, "POST");
      if (unavailable) {
        return new Response(null, { status: 503 });
      }
      const grant = await (await original(request)).json();
      grant.lease_until = new Date(Date.now() + 10000).toISOString();
      return Response.json(grant);
    }
    if (path.endsWith("/assets")) {
      const manifest = await (await original(request)).json();
      manifest.storage.lease_until = new Date(Date.now() + 10000).toISOString();
      return Response.json(manifest);
    }
    return original(request);
  };
  const entry = new mod.Private(local, {});
  assert.equal((await call(entry, "/")).status, 200);
  const now = Date.now;
  try {
    Date.now = () => now() + 11000;
    assert.equal((await call(entry, "/")).status, 200);
    assert.equal(renewals, 0, "cached bytes should not renew a grant");
    assert.equal((await call(entry, "/about")).status, 200);
    assert.equal(renewals, 1);
    Date.now = () => now() + 22000;
    unavailable = true;
    assert.equal((await call(entry, "/LICENSE")).status, 503);
    assert.equal(renewals, 2);
    assert.equal((await call(entry, "/about")).status, 200);
  } finally {
    Date.now = now;
  }
});
await check("services without assets forward everything to the worker", async () => {
  const plainEnv = makeEnv(null, [], "rel_plain");
  const plainEntry = await freshEntry();
  const plain = new plainEntry.Private(plainEnv, {});
  const r = await call(plain, "/");
  assert.equal(r.status, 200);
  assert.equal((await r.json()).worker, true);
});
await check(
  "runtime metrics count only dispatched requests and report loader failures",
  async () => {
    const metricsEntry = await freshEntry();
    const metricsEnv = makeEnv(config, fileList, "rel_metrics", { exerciseLoader: true });
    const serving = new metricsEntry.Private(metricsEnv, {});
    assert.equal((await call(serving, "/about")).status, 200);
    assert.equal((await call(serving, "/api/load")).status, 503);

    const metrics = new metricsEntry.Metrics(metricsEnv, {});
    const scrape = await call(metrics, "/metrics");
    assert.equal(scrape.status, 200);
    assert.match(scrape.headers.get("content-type"), /^text\/plain; version=0\.0\.4/);
    const samples = await scrape.text();
    assert.match(samples, /^krun_worker_requests_total\{status_class="2xx"\} 0$/m);
    assert.match(samples, /^krun_worker_requests_total\{status_class="5xx"\} 1$/m);
    assert.match(samples, /^krun_worker_request_duration_seconds_bucket\{le="\+Inf"\} 1$/m);
    assert.ok(
      samples.includes(
        'krun_worker_version_requests_total{organization_id="org",worker_id="svc",environment="production",version_id="rel_metrics",outcome="5xx"} 1',
      ),
    );
    assert.ok(
      samples.includes(
        'krun_worker_version_request_duration_seconds_count{organization_id="org",worker_id="svc",environment="production",version_id="rel_metrics"} 1',
      ),
    );
    assert.match(samples, /^krun_worker_bundle_load_duration_seconds_count\{outcome="error"\} 1$/m);
    assert.equal((await call(metrics, "/validate")).status, 404);
  },
);
await check(
  "CPU metrics accumulate completed Worker invocations without rounding or double counting",
  async () => {
    const mod = await freshEntry();
    const local = makeEnv(null, [], "rel_cpu");
    const ctx = { exports: { IsolateActivity: () => ({}) } };
    const serving = new mod.Private(local, ctx);
    assert.equal((await call(serving, "/api/cpu")).status, 200);
    const beforeOutcome = await (await call(new mod.Metrics(local, {}), "/metrics")).text();
    assert.doesNotMatch(beforeOutcome, /^krun_worker_version_cpu_seconds_total\{/m);
    const tail = new mod.IsolateActivity(local, { props: { key: local.__loaderKey } });
    const complete = tail.tailStream({ event: { entrypoint: "default" } });
    complete({ event: { type: "outcome", cpuTime: 0.125 } });
    complete({ event: { type: "outcome", cpuTime: 99 } });
    const second = tail.tailStream({ event: { entrypoint: "default" } });
    second({ event: { type: "outcome", cpuTime: 2.5 } });
    const invalid = tail.tailStream({ event: { entrypoint: "default" } });
    invalid({ event: { type: "outcome", cpuTime: NaN } });
    const samples = await (await call(new mod.Metrics(local, {}), "/metrics")).text();
    assert.match(samples, /^# TYPE krun_worker_version_cpu_seconds_total counter$/m);
    assert.match(
      samples,
      /^krun_worker_version_cpu_seconds_total\{organization_id="org",worker_id="svc",environment="production",version_id="rel_cpu"\} 0\.002625$/m,
    );
  },
);

for (const protocol of ["events", "otlp"]) {
  await check(
    `Worker log export (${protocol}) preserves scope and tolerates collector failures`,
    async () => {
      const mod = await freshEntry();
      const local = makeEnv(null, [], version.id);
      const sends = [];
      const destination = {
        async fetch(url, options) {
          sends.push({
            url,
            authorization: options.headers.authorization,
            contentType: options.headers["content-type"],
            streamFields: options.headers["VL-Stream-Fields"],
            body: options.body,
          });
          if (sends.length === 2) throw new Error("receiver unavailable");
          return new Response(null, { status: 202 });
        },
      };
      if (protocol === "otlp") {
        local.LOG_OTLP = destination;
      } else {
        local.LOG_RECEIVER = destination;
        local.LOG_INGEST_TOKEN = "test-log-ingest";
      }
      const serving = new mod.Private(local, { exports: { IsolateActivity: () => ({}) } });
      assert.equal((await call(serving, "/api/logs")).status, 200);
      const background = [];
      const tail = new mod.IsolateActivity(local, {
        props: { key: local.__loaderKey },
        waitUntil(promise) {
          background.push(promise);
        },
      });
      const timestamp = new Date();
      const onset = {
        timestamp,
        event: {
          entrypoint: "default",
          info: {
            type: "fetch",
            method: "GET",
            url: "https://worker.example.test/api/logs?token=omit-me",
          },
        },
      };
      const levels = ["debug", "log", "info", "warn", "error"];
      const capture = tail.tailStream(onset);
      for (const level of levels) {
        capture({ timestamp, event: { type: "log", level, message: [`probe-${level}`] } });
      }
      capture({
        timestamp,
        event: { type: "exception", name: "Error", message: "background", stack: "worker.js:8" },
      });
      capture({ timestamp, event: { type: "outcome", cpuTime: 1, outcome: "ok" } });
      await Promise.all(background);
      assert.equal(sends.length, 1);
      if (protocol === "otlp") {
        assert.equal(sends[0].url, "http://logs/insert/opentelemetry/v1/logs");
        assert.equal(sends[0].authorization, undefined);
        assert.equal(sends[0].streamFields, "component,organization,worker");
        assert.equal(sends[0].contentType, "application/x-protobuf");
        assert.ok(sends[0].body instanceof Uint8Array);
        const encoded = Buffer.from(sends[0].body);
        for (const rawField of [
          "organization",
          version.organization_id,
          "worker",
          version.worker_id,
          "environment",
          version.environment,
          "version",
          version.id,
          "probe-debug",
          "probe-warn",
          "worker.js:8",
          "https://worker.example.test/api/logs",
        ]) {
          assert.ok(encoded.includes(rawField), `OTLP missing ${rawField}`);
        }
        assert.ok(!encoded.includes("omit-me"));
      } else {
        assert.equal(sends[0].url, "http://logs/events");
        assert.equal(sends[0].authorization, "Bearer test-log-ingest");
        const [trace] = JSON.parse(sends[0].body);
        assert.equal(trace.organizationId, version.organization_id);
        assert.equal(trace.scriptName, version.worker_id);
        assert.equal(trace.scriptVersion.id, version.id);
        assert.equal(trace.event.request.url, "https://worker.example.test/api/logs");
        assert.deepEqual(
          trace.logs.map((log) => log.level),
          levels,
        );
        assert.equal(trace.outcome, "ok");
        assert.equal(trace.exceptions[0].stack, "worker.js:8");
      }

      const next = tail.tailStream(onset);
      next({ timestamp, event: { type: "log", level: "info", message: ["during outage"] } });
      next({ timestamp, event: { type: "outcome", cpuTime: 2, outcome: "ok" } });
      await Promise.all(background);
      assert.equal(sends.length, 2);
      assert.equal((await call(serving, "/api/logs")).status, 200);
      const metrics = await (await call(new mod.Metrics(local, {}), "/metrics")).text();
      assert.match(metrics, /^krun_worker_log_records_dropped_total 1$/m);
      assert.match(metrics, /krun_worker_version_cpu_seconds_total\{.*\} 0\.003/);
    },
  );
}

await check("CPU metrics remain separate across rollout versions", async () => {
  const mod = await freshEntry();
  const cpuCandidate = { ...version, id: "rel_cpu_candidate" };
  const local = makeEnv(null, [], version.id, {
    route: { candidate_version: cpuCandidate.id, candidate_weight: 50000 },
    versions: { [cpuCandidate.id]: cpuCandidate },
  });
  const serving = new mod.Private(local, { exports: { IsolateActivity: () => ({}) } });
  const loaderKeys = new Map();
  for (let n = 0; n < 50 && loaderKeys.size < 2; n++) {
    const response = await call(serving, "/api/cpu", { "Krun-Workers-Version-Key": `cpu-${n}` });
    assert.equal(response.status, 200);
    loaderKeys.set(response.headers.get("x-krun-version"), local.__loaderKey);
  }
  assert.equal(loaderKeys.size, 2);
  for (const [id, milliseconds] of [
    [version.id, 1],
    [cpuCandidate.id, 3],
  ]) {
    const tail = new mod.IsolateActivity(local, { props: { key: loaderKeys.get(id) } });
    tail.tailStream({ event: { entrypoint: "default" } })({
      event: { type: "outcome", cpuTime: milliseconds },
    });
  }
  const samples = await (await call(new mod.Metrics(local, {}), "/metrics")).text();
  for (const [id, seconds] of [
    [version.id, 0.001],
    [cpuCandidate.id, 0.003],
  ]) {
    assert.ok(
      samples.includes(
        `krun_worker_version_cpu_seconds_total{organization_id="org",worker_id="svc",environment="production",version_id="${id}"} ${seconds}`,
      ),
    );
  }
});

await check("memory gauge follows the current Loader snapshot by version", async () => {
  const mod = await freshEntry();
  const local = makeEnv(null, [], "rel_memory");
  const serving = new mod.Private(local, {});
  assert.equal((await call(serving, "/api/hello")).status, 200);

  let snapshot = [
    { id: local.__loaderKey, bytes: 8 * 1024 * 1024 },
    { id: "unknown-or-validation-key", bytes: 4 * 1024 * 1024 },
  ];
  local.LOADER.getMemoryUsage = () => snapshot;

  const metrics = new mod.Metrics(local, {});
  const scrape = async () => {
    const response = await call(metrics, "/metrics");
    assert.equal(response.status, 200);
    return (await response.text())
      .split("\n")
      .filter((line) => line.startsWith("krun_worker_version_v8_memory_bytes{"));
  };
  assert.deepEqual(await scrape(), [
    'krun_worker_version_v8_memory_bytes{organization_id="org",worker_id="svc",environment="production",version_id="rel_memory"} 8388608',
  ]);
  snapshot = [];
  assert.deepEqual(await scrape(), [], "an unloaded isolate must disappear on the next scrape");
});

await check("non-navigation miss without SPA config goes to the worker", async () => {
  const noSpaEnv = makeEnv({ ...config, not_found_handling: "none" }, fileList, "rel_nospa");
  const noSpaEntry = await freshEntry();
  const noSpa = new noSpaEntry.Private(noSpaEnv, {});
  const r = await call(noSpa, "/nowhere", { "sec-fetch-mode": "navigate" });
  assert.equal(r.status, 200);
  assert.equal((await r.json()).worker, true);
});
await check("incremental op switches the route without a snapshot refetch", async () => {
  const plain = { ...version, id: "rel_plain" };
  const changes = [
    {
      from: 1,
      to: 2,
      ops: [
        { type: "version_put", version: plain },
        {
          type: "route_upsert",
          host: "w-test.workers.test",
          route: { host: "w-test.workers.test", path: "/", enabled: true, version: "rel_plain" },
        },
      ],
    },
  ];
  const incEnv = makeEnv(null, [], version.id, { changes });
  const incEntry = await freshEntry();
  const inc = new incEntry.Private(incEnv, {});
  let switched = false;
  for (let i = 0; i < 60; i++) {
    const r = await call(inc, "/");
    if (r.headers.get("x-krun-version") === "rel_plain") {
      assert.equal((await r.json()).worker, true);
      switched = true;
      break;
    }
    await new Promise((resolve) => setTimeout(resolve, 20));
  }
  assert.ok(switched, "route never switched to rel_plain");
  const samples = await (await call(new incEntry.Metrics(incEnv, {}), "/metrics")).text();
  assert.match(
    samples,
    /^krun_worker_version_requests_total\{[^}]*version_id="rel_test",outcome="non_5xx"\} [1-9][0-9]*$/m,
  );
  assert.match(
    samples,
    /^krun_worker_version_requests_total\{[^}]*version_id="rel_plain",outcome="non_5xx"\} 1$/m,
  );
});
await check(
  "bootstrap reads a compact head without downloading a whole-pool snapshot",
  async () => {
    const relId = "rel_oss";
    configObjects.set(
      "latest.json",
      encoder.encode(
        JSON.stringify({
          config_epoch: fixtureConfigEpoch,
          config_revision: 7,
          lazy_routes: true,
          snapshot: "",
          ops_floor: 1,
        }),
      ),
    );
    const env = makeEnv(null, [], relId);
    env.CONFIG_BASE = "http://config.test";
    const module = await freshEntry();
    const handler = new module.Private(env, {});
    const response = await call(handler, "/");
    assert.equal(response.status, 200);
    assert.equal((await response.json()).worker, true);
    assert.equal(response.headers.get("x-krun-version"), relId);
    assert(!downloads.includes("config:latest.json"));
    assert(!downloads.some((key) => key.startsWith("config:snapshots/")));
  },
);
await check("STS checkpoint fallback signs with the pool session", async () => {
  const env = makeEnv(null, []);
  const prefix = "objects/private/config/pools/default/epochs/" + fixtureConfigEpoch + "/";
  env.CONFIG_BASE = "http://config.test/private/config/pools/default";
  env.CONFIG_STORAGE_STS = "1";
  const shard = (await digest("w-test.workers.test")).slice(0, 2);
  const snapshot = "shards/" + shard + "/1.json.gz";
  const latest = "shards/" + shard + "/latest.json";
  const raw = gzipSync(
    JSON.stringify({
      pool: "default",
      config_epoch: fixtureConfigEpoch,
      config_revision: 1,
      routes: [{ host: "w-test.workers.test", path: "/", enabled: true, version: version.id }],
      versions: { [version.id]: version },
    }),
  );
  configObjects.set(prefix.slice("objects/".length) + snapshot, raw);
  configObjects.set(
    prefix.slice("objects/".length) + latest,
    JSON.stringify({
      config_epoch: fixtureConfigEpoch,
      config_revision: 1,
      snapshot,
      sha256: await digest(raw),
    }),
  );

  const platformFetch = env.PLATFORM.fetch;
  env.PLATFORM.fetch = async (request) => {
    const url = new URL(request.url);
    if (url.pathname.endsWith("/config/credentials")) {
      assert.equal(request.method, "POST");
      assert.equal(url.searchParams.get("epoch"), fixtureConfigEpoch);
      return Response.json({
        ...fixtureRead("http://config.test/index.html").storage,
        prefix,
      });
    }
    if (url.pathname.includes("/config/routes/")) {
      return new Response(null, { status: 503 });
    }
    return platformFetch(request);
  };

  const originalFetch = globalThis.fetch;
  const signedReads = [];
  globalThis.fetch = async (input) => {
    const url = new URL(input instanceof Request ? input.url : input);
    if (url.hostname === "config.test") {
      assert.equal(url.searchParams.get("X-Amz-Security-Token"), "fixture-session");
      assert.ok(url.searchParams.has("X-Amz-Signature"));
      signedReads.push(url.pathname);
    }
    return originalFetch(input);
  };
  try {
    const mod = await freshEntry();
    const response = await call(new mod.Private(env, {}), "/");
    assert.equal(response.status, 200);
    assert.deepEqual(signedReads, [
      "/runtime-fixture/" + prefix + latest,
      "/runtime-fixture/" + prefix + snapshot,
    ]);
  } finally {
    globalThis.fetch = originalFetch;
    configObjects.delete(prefix.slice("objects/".length) + latest);
    configObjects.delete(prefix.slice("objects/".length) + snapshot);
  }
});
for (const pool of [undefined, "internal-a", "office-a", "public-a"]) {
  await check(`cold bootstrap requires the control plane for ${pool || "default"}`, async () => {
    configObjects.set(
      "latest.json",
      encoder.encode(
        JSON.stringify({ config_epoch: fixtureConfigEpoch, config_revision: 7, lazy_routes: true }),
      ),
    );
    const env = makeEnv(null, []);
    env.CONFIG_BASE = "http://config.test";
    env.RUNTIME_POOL = pool;
    let snapshotCalls = 0;
    env.PLATFORM = {
      async fetch(request) {
        if (new URL(request.url).pathname.endsWith("/config/snapshot")) {
          snapshotCalls++;
        }
        return new Response("unavailable", { status: 503 });
      },
    };
    const module = await freshEntry();
    const response = await new module.Management(env, {}).fetch(new Request("http://pod/ready"));
    assert.equal(response.status, 503);
    assert.equal(snapshotCalls, 1);
  });
}
await check("configuration metrics distinguish applied revision from accepted ACK", async () => {
  const env = makeEnv(null, []);
  const platform = env.PLATFORM.fetch;
  let nextPoll;
  let releasePoll;
  env.PLATFORM.fetch = async (request) => {
    if (new URL(request.url).pathname.endsWith("/config/changes")) {
      return new Promise((resolve) => {
        releasePoll = resolve;
        nextPoll();
      });
    }
    return platform(request);
  };
  const poll = () => new Promise((resolve) => (nextPoll = resolve));
  const mod = await freshEntry();
  const metrics = new mod.Metrics(env, {});
  const read = async () => (await call(metrics, "/metrics")).text();
  assert.match(await read(), /^krun_runtime_config_converged 0$/m);

  const firstPoll = poll();
  assert.equal((await call(new mod.Management(env, {}), "/ready")).status, 200);
  await firstPoll;
  const synchronized = await read();
  assert.match(synchronized, /^krun_runtime_config_ack_current 1$/m);
  assert.match(synchronized, /^krun_runtime_config_converged 1$/m);

  const secondPoll = poll();
  releasePoll(
    Response.json({
      config_epoch: fixtureConfigEpoch,
      config_head_revision: 4,
      from: 1,
      to: 2,
      ops: [],
    }),
  );
  await secondPoll;
  const catchingUp = await read();
  assert.match(catchingUp, /^krun_runtime_config_fresh 1$/m);
  assert.match(catchingUp, /^krun_runtime_config_revision_lag 2$/m);
  assert.match(catchingUp, /^krun_runtime_config_converged 0$/m);

  const thirdPoll = poll();
  releasePoll(
    Response.json({
      config_epoch: fixtureConfigEpoch,
      config_head_revision: 4,
      from: 2,
      to: 4,
      ops: [],
    }),
  );
  await thirdPoll;
  const awaitingACK = await read();
  assert.match(awaitingACK, /^krun_runtime_config_revision_lag 0$/m);
  assert.match(awaitingACK, /^krun_runtime_config_ack_current 0$/m);
  assert.match(awaitingACK, /^krun_runtime_config_converged 0$/m);
});
await check("warm traffic survives a prolonged outage while config metrics go stale", async () => {
  const env = makeEnv(null, []);
  const original = env.PLATFORM.fetch;
  let connected = true;
  const binding = { version_id: version.id, binding: "BUCKET", bucket_id: "bucket-test" };
  const grant = { ...fixtureRead("http://assets.test/index.html").storage, ...binding };
  env.PLATFORM.fetch = async (request) => {
    if (!connected) {
      return new Response("unavailable", { status: 503 });
    }
    if (new URL(request.url).pathname.endsWith("/bindings/BUCKET/credentials")) {
      return Response.json(grant);
    }
    return original(request);
  };

  const mod = await freshEntry();
  const handler = new mod.Private(env, {});
  assert.equal((await call(handler, "/")).status, 200);
  const signer = new mod.VersionStorage(env, {
    props: { ...binding, config_epoch: fixtureConfigEpoch },
  });
  assert.equal((await signer.sign("head", "fixture.txt")).method, "HEAD");
  connected = false;
  await new Promise((resolve) => setTimeout(resolve, 5));
  const originalNow = performance.now;
  const disconnectedAt = performance.now();
  try {
    performance.now = () => disconnectedAt + 59000;
    assert.equal((await call(handler, "/")).status, 200);
    performance.now = () => disconnectedAt + 3_600_000;
    assert.equal((await call(handler, "/")).status, 200);
    const ready = await call(new mod.Management(env, {}), "/ready");
    assert.equal(ready.status, 200);
    assert.equal((await ready.json()).config_fresh, false);
    assert.equal((await signer.sign("head", "fixture.txt")).method, "HEAD");
    const previousEpochSigner = new mod.VersionStorage(env, {
      props: { ...binding, config_epoch: "c".repeat(32) },
    });
    await assert.rejects(
      previousEpochSigner.sign("head", "fixture.txt"),
      /configuration epoch changed/,
    );
    const wallClock = Date.now;
    try {
      Date.now = () => Date.parse(grant.lease_until) + 1000;
      await assert.rejects(signer.sign("head", "fixture.txt"), /platform 503/);
    } finally {
      Date.now = wallClock;
    }
    const metrics = await (await call(new mod.Metrics(env, {}), "/metrics")).text();
    assert.match(metrics, /^krun_runtime_config_fresh 0$/m);
    assert.match(metrics, /^krun_runtime_config_converged 0$/m);
  } finally {
    performance.now = originalNow;
  }
});
await check("a definitive control-plane denial fences warm routes", async () => {
  const env = makeEnv(null, []);
  const mod = await freshEntry();
  const handler = new mod.Private(env, {});
  assert.equal((await call(handler, "/")).status, 200);
  env.PLATFORM.fetch = async () => new Response("forbidden", { status: 403 });
  assert.equal((await handler.fetch(new Request("http://uncached.workers.test/"))).status, 503);
  assert.equal((await call(handler, "/")).status, 503);
  assert.equal((await call(new mod.Management(env, {}), "/ready")).status, 503);
});
for (const endpoint of ["/config/changes", "/ack"]) {
  for (const status of [401, 403]) {
    await check(`${endpoint} ${status} fences cached traffic without a cold lookup`, async () => {
      const env = makeEnv(null, []);
      const platform = env.PLATFORM.fetch;
      let release;
      let entered;
      let denied = false;
      const pending = new Promise((resolve) => (entered = resolve));
      env.PLATFORM.fetch = async (request) => {
        if (denied) {
          return new Response(null, { status });
        }
        if (new URL(request.url).pathname.endsWith(endpoint)) {
          entered();
          return new Promise((resolve) => (release = resolve));
        }
        return platform(request);
      };
      const mod = await freshEntry();
      const handler = new mod.Private(env, {});
      assert.equal((await call(handler, "/")).status, 200);
      await pending;
      denied = true;
      release(new Response(null, { status }));
      let response;
      for (let i = 0; i < 50; i++) {
        response = await call(handler, "/");
        if (response.status === 503) {
          break;
        }
        await new Promise((resolve) => setTimeout(resolve, 5));
      }
      assert.equal(response.status, 503);
      assert.equal((await call(new mod.Management(env, {}), "/ready")).status, 503);
    });
  }
}
await check("recovery applies a disable and the restriction survives another outage", async () => {
  const env = makeEnv(null, []);
  const platform = env.PLATFORM.fetch;
  let release;
  let entered;
  let applied;
  let polls = 0;
  const pending = new Promise((resolve) => (entered = resolve));
  const recovered = new Promise((resolve) => (applied = resolve));
  env.PLATFORM.fetch = async (request) => {
    if (new URL(request.url).pathname.endsWith("/config/changes")) {
      polls++;
      if (polls === 1) {
        entered();
        return new Promise((resolve) => (release = resolve));
      }
      applied();
      return new Promise(() => {});
    }
    return platform(request);
  };
  const mod = await freshEntry();
  const handler = new mod.Private(env, {});
  assert.equal((await call(handler, "/")).status, 200);
  await pending;
  const originalNow = performance.now;
  let now = performance.now() + 3_600_000;
  try {
    performance.now = () => now;
    assert.equal((await call(handler, "/")).status, 200);
    release(
      Response.json({
        config_epoch: fixtureConfigEpoch,
        config_head_revision: 2,
        from: 1,
        to: 2,
        ops: [
          {
            type: "route_upsert",
            host: "w-test.workers.test",
            route: { host: "w-test.workers.test", version: version.id, enabled: false },
          },
        ],
      }),
    );
    await recovered;
    assert.equal((await call(handler, "/")).status, 410);
    now += 3_600_000;
    assert.equal((await call(handler, "/")).status, 410);
    const ready = await call(new mod.Management(env, {}), "/ready");
    assert.equal(ready.status, 200);
    assert.equal((await ready.json()).config_fresh, false);
  } finally {
    performance.now = originalNow;
  }
});
await check("a cached deployment still expires during a control-plane outage", async () => {
  const expires = new Date(Date.now() + 60_000).toISOString();
  const env = makeEnv(null, [], version.id, { expires });
  const mod = await freshEntry();
  const handler = new mod.Private(env, {});
  assert.equal((await call(handler, "/")).status, 200);
  env.PLATFORM.fetch = async () => new Response(null, { status: 503 });
  const originalNow = Date.now;
  try {
    Date.now = () => Date.parse(expires) + 1;
    assert.equal((await call(handler, "/")).status, 410);
  } finally {
    Date.now = originalNow;
  }
});
await check("a route miss in a new epoch fences pending traffic and static grants", async () => {
  const env = makeEnv(null, []);
  const platform = env.PLATFORM.fetch;
  const nextEpoch = "b".repeat(32);
  env.STATIC_DOMAINS = JSON.stringify({ "static.workers.test": "pub" });
  let epoch = fixtureConfigEpoch;
  let enteredManifest;
  let releaseManifest;
  const manifestStarted = new Promise((resolve) => (enteredManifest = resolve));
  const manifestBlocked = new Promise((resolve) => (releaseManifest = resolve));
  env.PLATFORM.fetch = async (request) => {
    const { pathname, searchParams } = new URL(request.url);
    if (pathname.endsWith("/config/snapshot")) {
      return Response.json({
        pool: "default",
        config_epoch: epoch,
        config_revision: 1,
        lazy_routes: true,
      });
    }
    if (pathname.endsWith("/config/changes")) {
      return new Response(null, {
        status: 204,
        headers: { "x-krun-config-epoch": searchParams.get("epoch") },
      });
    }
    if (pathname.endsWith("/config/routes/removed.workers.test")) {
      return new Response(null, {
        status: 404,
        headers: { "x-krun-config-epoch": epoch, "x-krun-config-revision": "1" },
      });
    }
    if (pathname.includes("/static-assets/")) {
      return epoch === fixtureConfigEpoch
        ? Response.json(fixtureRead("http://assets.test/index.html").storage)
        : new Response(null, { status: 404 });
    }
    if (pathname.endsWith("/assets")) {
      enteredManifest();
      await manifestBlocked;
    }
    return platform(request);
  };

  const mod = await freshEntry();
  const handler = new mod.Private(env, {});
  const staticURL = "http://static.workers.test/org/svc/" + "a".repeat(64) + "/index.html";
  const removedURL = "http://removed.workers.test/";
  assert.equal((await handler.fetch(new Request(staticURL))).status, 200);
  const pending = call(handler, "/");
  await manifestStarted;
  epoch = nextEpoch;
  try {
    assert.equal((await handler.fetch(new Request(removedURL))).status, 503);
    const ready = await call(new mod.Management(env, {}), "/ready");
    assert.equal((await ready.json()).config_epoch, nextEpoch);
    assert.equal((await handler.fetch(new Request(removedURL))).status, 404);
    assert.equal((await handler.fetch(new Request(staticURL))).status, 404);
  } finally {
    releaseManifest();
  }
  assert.equal((await pending).status, 503);
  assert.deepEqual(env.__workerResponses, []);
});
await check(
  "non-default pool bootstraps with the control plane when storage is unavailable",
  async () => {
    configObjects.delete("latest.json");
    const env = makeEnv(null, []);
    env.CONFIG_BASE = "http://config.test";
    env.RUNTIME_POOL = "internal-a";
    let snapshotCalls = 0;
    env.PLATFORM = {
      async fetch(request) {
        if (new URL(request.url).pathname.endsWith("/config/snapshot")) {
          snapshotCalls++;
          return Response.json({
            pool: "internal-a",
            config_epoch: fixtureConfigEpoch,
            config_revision: 8,
            lazy_routes: true,
          });
        }
        return new Response("unavailable", { status: 503 });
      },
    };
    const module = await freshEntry();
    const response = await new module.Management(env, {}).fetch(new Request("http://pod/ready"));
    assert.equal(response.status, 200);
    const ready = await response.json();
    assert.equal(ready.pool, "internal-a");
    assert.equal(ready.revision, 8);
    assert.equal(snapshotCalls, 1);
  },
);
await check("readiness starts the follow loop for an idle Pod", async () => {
  const plain = { ...version, id: "rel_idle" };
  const changes = [
    {
      from: 1,
      to: 2,
      ops: [
        { type: "version_put", version: plain },
        {
          type: "route_upsert",
          host: "w-test.workers.test",
          route: { host: "w-test.workers.test", path: "/", enabled: true, version: "rel_idle" },
        },
      ],
    },
  ];
  const idleEnv = makeEnv(null, [], version.id, { changes });
  const idleEntry = await freshEntry();
  const management = new idleEntry.Management(idleEnv, {});
  const ready = await management.fetch(new Request("http://pod/ready"));
  assert.equal(ready.status, 200);
  const priv = new idleEntry.Private(idleEnv, {});
  let switched = false;
  for (let i = 0; i < 60; i++) {
    const r = await call(priv, "/");
    if (r.headers.get("x-krun-version") === "rel_idle") {
      switched = true;
      break;
    }
    await new Promise((resolve) => setTimeout(resolve, 20));
  }
  assert.ok(switched, "idle Pod never applied the incremental revision");
});
await check("isolated validator readiness does not follow or ack serving config", async () => {
  let platformCalls = 0;
  const validatorEnv = makeEnv(null, [], version.id);
  validatorEnv.VALIDATOR_ONLY = "true";
  validatorEnv.PLATFORM = {
    async fetch() {
      platformCalls++;
      throw new Error("validator must not read serving config");
    },
  };
  const validatorEntry = await freshEntry();
  const management = new validatorEntry.Management(validatorEnv, {});
  const ready = await management.fetch(new Request("http://validator/ready"));
  assert.equal(ready.status, 200);
  assert.equal((await ready.json()).role, "validator");
  await new Promise((resolve) => setTimeout(resolve, 20));
  assert.equal(platformCalls, 0);
});
await check(
  "profile v2 loads typed modules, compatibility config and an isolated assets binding",
  async () => {
    const nestedName = "nested/".repeat(20) + "message.txt";
    const moduleFiles = {
      "index.js": 'export default {fetch(){return new Response("ok")}}',
      // Module type is declared by Wrangler rules, not inferred from extension.
      "helper.js": "module.exports = {value: 1};",
      "message.html": "hello",
      "blob.dat": new Uint8Array([1, 2, 3]),
      "module.payload": new Uint8Array([0, 97, 115, 109, 1, 0, 0, 0]),
      "index.metadata": '{"version":3}',
      [nestedName]: "nested module",
    };
    const types = {
      "index.js": "esm",
      "helper.js": "commonjs",
      "message.html": "text",
      "blob.dat": "data",
      "module.payload": "wasm",
      "index.metadata": "source-map",
      [nestedName]: "text",
    };
    const modules = [];
    for (const [name, value] of Object.entries(moduleFiles)) {
      const bytes = typeof value === "string" ? encoder.encode(value) : value;
      modules.push({
        name,
        path: "modules/" + name,
        type: types[name],
        sha256: await digest(bytes),
        size_bytes: bytes.length,
      });
    }
    const manifestConfig = { ...config, binding: "ASSETS" };
    const assetManifestFiles = fileList.map((file) => ({
      path: file.path,
      sha256: file.sha256,
      size_bytes: file.size_bytes,
      content_type: file.content_type,
    }));
    const manifest = {
      schema_version: 2,
      profile: "workerd-bundle-v2",
      compatibility_date: "2026-09-28",
      compatibility_flags: ["nodejs_compat"],
      main_module: "index.js",
      modules,
      assets: { ...manifestConfig, files: assetManifestFiles },
    };
    const archive = artifactArchive(manifest, moduleFiles, files);
    artifactObjects.set("v2.tar.gz", archive);
    const v2Version = {
      ...version,
      profile: manifest.profile,
      compatibility_date: manifest.compatibility_date,
      compatibility_flags: manifest.compatibility_flags,
      module_sha256: modules[0].sha256,
      archive_sha256: await digest(archive),
      variables: { MODE: "test" },
    };
    const artifact = {
      artifact_id: "art",
      archive_sha256: v2Version.archive_sha256,
      size: archive.length,
      ...fixtureRead("http://artifacts.test/v2.tar.gz"),
    };
    const v2Env = makeEnv(manifestConfig, fileList, "rel_v2", {
      exerciseLoader: true,
      version: v2Version,
      artifact,
    });
    v2Env.STORAGE_ACCESS_KEY = "private-access";
    v2Env.STORAGE_SECRET_KEY = "private-secret";
    v2Env.STORAGE_REGION = "cn-beijing";
    const v2Entry = await freshEntry();
    const ctx = {
      exports: { VersionAssets: ({ props }) => new v2Entry.VersionAssets(v2Env, { props }) },
    };
    const v2 = new v2Entry.Private(v2Env, ctx);
    const response = await call(v2, "/api/load");
    assert.equal(response.status, 200);
    assert.equal((await call(v2, "/api/load")).status, 200);
    const scrape = await call(new v2Entry.Metrics(v2Env, {}), "/metrics");
    assert.match(
      await scrape.text(),
      /^krun_worker_bundle_load_duration_seconds_count\{outcome="success"\} 1$/m,
    );
    const loaded = await v2Env.__loaderConfig;
    assert.ok(v2Env.__loaderKey.startsWith("org/svc/production/rel_v2/"));
    assert.match(v2Env.__loaderKey, /workerd-bundle-v2\/\d+$/);
    assert.equal(loaded.compatibilityDate, "2026-09-28");
    assert.deepEqual(loaded.compatibilityFlags, ["nodejs_compat"]);
    assert.equal(loaded.modules["index.js"].js, moduleFiles["index.js"]);
    assert.equal(loaded.modules["helper.js"].cjs, moduleFiles["helper.js"]);
    assert.equal(loaded.modules["message.html"].text, "hello");
    assert.equal(loaded.modules[nestedName].text, "nested module");
    assert.deepEqual([...new Uint8Array(loaded.modules["blob.dat"].data)], [1, 2, 3]);
    assert.ok(loaded.modules["module.payload"].wasm instanceof ArrayBuffer);
    assert.equal(loaded.modules["index.metadata"], undefined);
    assert.equal(Object.getPrototypeOf(loaded.env), Object.prototype);
    assert.equal(loaded.env.MODE, "test");
    assert.equal(loaded.env.KRUN_WORKER_ID, v2Version.worker_id);
    assert.equal(loaded.env.KRUN_SERVICE_ID, undefined);
    assert.equal(loaded.env.RUNTIME_TOKEN, undefined);
    assert.equal(loaded.env.STORAGE_ACCESS_KEY, undefined);
    assert.equal(loaded.env.STORAGE_SECRET_KEY, undefined);
    assert.equal(loaded.env.STORAGE_REGION, undefined);
    assert.equal(loaded.env.storage, undefined);
    assert.equal(loaded.env.secret_access_key, undefined);
    assert.equal(loaded.env.session_token, undefined);
    assert.ok(loaded.env.ASSETS, "ASSETS binding missing");
    const asset = await loaded.env.ASSETS.fetch(new Request("https://assets.local/about"));
    assert.equal(asset.status, 200);
    assert.match(await asset.text(), /about/);
  },
);
await check(
  "private external static origin validates paths, hashes bytes and caches without leaking credentials",
  async () => {
    const env = makeEnv(null, []);
    const mod = await freshEntry();
    const digest = "a".repeat(64);
    env.STATIC_DOMAINS = JSON.stringify({ "static.workers.test": "int" });
    const platform = env.PLATFORM.fetch;
    env.PLATFORM = {
      fetch: async (request) => {
        assert.equal(request.headers.get("authorization"), "Bearer t");
        if (!new URL(request.url).pathname.endsWith("/credentials")) {
          return platform(request);
        }
        assert.equal(request.method, "POST");
        return Response.json(fixtureRead("http://assets.test/index.html").storage);
      },
    };
    const entry = new mod.Private(env, {});
    const url = "http://static.workers.test/org/svc/" + digest + "/index.html";
    let response = await entry.fetch(new Request(url));
    assert.equal(response.status, 200);
    assert.match(await response.text(), /root/);
    const etag = response.headers.get("etag");
    response = await entry.fetch(new Request(url, { method: "HEAD" }));
    assert.equal(await response.text(), "");
    response = await entry.fetch(new Request(url, { headers: { "if-none-match": etag } }));
    assert.equal(response.status, 304);
    assert.equal(
      (await entry.fetch(new Request("http://static.workers.test/v1/private/code"))).status,
      403,
    );
    assert.equal(
      (
        await entry.fetch(
          new Request("http://static.workers.test/org/svc/" + digest + "/missing.txt"),
        )
      ).status,
      404,
    );
    env.PLATFORM.fetch = async () => {
      throw Error("control unavailable");
    };
    response = await entry.fetch(new Request(url));
    assert.equal(response.status, 200);
    assert.match(await response.text(), /root/);
  },
);
await check("both asset routes reject corrupt bytes and can retry the download", async () => {
  const env = makeEnv(config, fileList);
  const mod = await freshEntry();
  const platform = env.PLATFORM.fetch;
  env.STATIC_DOMAINS = JSON.stringify({ "static.workers.test": "int" });
  env.PLATFORM.fetch = async (request) => {
    if (new URL(request.url).pathname.includes("/static-assets/")) {
      return Response.json(fixtureRead("http://assets.test/index.html").storage);
    }
    return platform(request);
  };
  const entry = new mod.Private(env, {});
  const urls = [
    "http://w-test.workers.test/",
    "http://static.workers.test/org/svc/" + "a".repeat(64) + "/index.html",
  ];
  const original = files["index.html"];
  try {
    files["index.html"] = original.replace("root", "oops");
    for (const url of urls) {
      assert.equal((await entry.fetch(new Request(url))).status, 503);
    }
  } finally {
    files["index.html"] = original;
  }
  for (const url of urls) {
    const response = await entry.fetch(new Request(url));
    assert.equal(response.status, 200);
    assert.equal(await response.text(), original);
  }
});
await check("prototype-magic asset binding names are rejected before WorkerLoader", async () => {
  const module = 'export default {fetch(){return new Response("ok")}}';
  const moduleDigest = await digest(module);
  const magicConfig = { ...config, binding: "__proto__", not_found_handling: "none" };
  const manifest = {
    schema_version: 2,
    profile: "workerd-bundle-v2",
    compatibility_date: "2026-09-28",
    compatibility_flags: [],
    main_module: "index.js",
    modules: [
      {
        name: "index.js",
        path: "modules/index.js",
        type: "esm",
        sha256: moduleDigest,
        size_bytes: module.length,
      },
    ],
    assets: {
      ...magicConfig,
      files: [
        {
          path: "index.html",
          sha256: meta["index.html"].sha256,
          size_bytes: meta["index.html"].size,
          content_type: meta["index.html"].type,
        },
      ],
    },
  };
  const archive = artifactArchive(
    manifest,
    { "index.js": module },
    { "index.html": files["index.html"] },
  );
  artifactObjects.set("magic-binding.tar.gz", archive);
  const magicVersion = {
    ...version,
    id: "rel_magic",
    profile: manifest.profile,
    compatibility_date: manifest.compatibility_date,
    compatibility_flags: [],
    module_sha256: moduleDigest,
    archive_sha256: await digest(archive),
    variables: { MODE: "magic" },
  };
  const artifact = {
    artifact_id: "art",
    archive_sha256: magicVersion.archive_sha256,
    size: archive.length,
    ...fixtureRead("http://artifacts.test/magic-binding.tar.gz"),
  };
  const magicEnv = makeEnv(magicConfig, [fileList[0]], magicVersion.id, {
    exerciseLoader: true,
    version: magicVersion,
    artifact,
  });
  const magicEntry = await freshEntry();
  const ctx = {
    exports: { VersionAssets: ({ props }) => new magicEntry.VersionAssets(magicEnv, { props }) },
  };
  const response = await call(new magicEntry.Private(magicEnv, ctx), "/api/load");
  assert.equal(response.status, 503);
});
await check("asset binding cannot replace variables or reserved platform bindings", async () => {
  const module = 'export default {fetch(){return new Response("ok")}}';
  const moduleDigest = await digest(module);
  const manifest = {
    schema_version: 2,
    profile: "workerd-bundle-v2",
    compatibility_date: "2026-09-28",
    compatibility_flags: [],
    main_module: "index.js",
    modules: [
      {
        name: "index.js",
        path: "modules/index.js",
        type: "esm",
        sha256: moduleDigest,
        size_bytes: module.length,
      },
    ],
  };
  // Add an asset binding to the current artifact format.
  manifest.schema_version = 2;
  manifest.assets = {
    directory: "public",
    binding: "ASSETS",
    run_worker_first: ["/api/*"],
    not_found_handling: "none",
    html_handling: "none",
    files: [
      {
        path: "index.html",
        sha256: meta["index.html"].sha256,
        size_bytes: meta["index.html"].size,
        content_type: meta["index.html"].type,
      },
    ],
  };
  const archive = artifactArchive(
    manifest,
    { "index.js": module },
    { "index.html": files["index.html"] },
  );
  artifactObjects.set("collision.tar.gz", archive);
  const collisionVersion = {
    ...version,
    profile: manifest.profile,
    compatibility_date: manifest.compatibility_date,
    compatibility_flags: [],
    module_sha256: moduleDigest,
    archive_sha256: await digest(archive),
    variables: { ASSETS: "attacker" },
  };
  const artifact = {
    artifact_id: "art",
    archive_sha256: collisionVersion.archive_sha256,
    size: archive.length,
    ...fixtureRead("http://artifacts.test/collision.tar.gz"),
  };
  const collisionEnv = makeEnv(manifest.assets, [fileList[0]], "rel_collision", {
    exerciseLoader: true,
    version: collisionVersion,
    artifact,
  });
  const collisionEntry = await freshEntry();
  const ctx = {
    exports: {
      VersionAssets: ({ props }) => new collisionEntry.VersionAssets(collisionEnv, { props }),
    },
  };
  const response = await call(new collisionEntry.Private(collisionEnv, ctx), "/api/load");
  assert.equal(response.status, 503);
});
await check(
  "serving pools pass public egress to the child without exposing the binding",
  async () => {
    const source = `export default {
    fetch() {
      return new Response("ok");
    }
  };`;
    const moduleDigest = await digest(source);
    const manifest = {
      schema_version: 2,
      profile: "workerd-bundle-v2",
      compatibility_date: "2026-09-28",
      compatibility_flags: [],
      main_module: "index.js",
      modules: [
        {
          name: "index.js",
          path: "modules/index.js",
          type: "esm",
          sha256: moduleDigest,
          size_bytes: source.length,
        },
      ],
    };
    const archive = artifactArchive(manifest, { "index.js": source });
    const descriptor = {
      ...version,
      id: "rel_egress",
      profile: manifest.profile,
      compatibility_date: manifest.compatibility_date,
      compatibility_flags: manifest.compatibility_flags,
      module_sha256: moduleDigest,
      archive_sha256: await digest(archive),
    };
    artifactObjects.set("egress.tar.gz", archive);
    const artifact = {
      artifact_id: descriptor.artifact_id,
      archive_sha256: descriptor.archive_sha256,
      size: archive.length,
      ...fixtureRead("http://artifacts.test/egress.tar.gz"),
    };
    const publicEgress = { fetch() {} };
    const hyperdriveEgress = { fetch() {} };
    const originDSN =
      "postgresql://fixture:fixture@database.example.test:5432/orders?sslmode=verify-full";
    for (const mode of ["serving", "closed", "validation", "hyperdrive"]) {
      const hasDatabase = mode === "hyperdrive" || mode === "validation";
      const candidate = {
        ...descriptor,
        ...(hasDatabase ? { hyperdrive_bindings: { DB: "config-id" } } : {}),
      };
      const env = makeEnv(null, [], descriptor.id, {
        artifact,
        exerciseLoader: true,
        version: candidate,
        hyperdrive: { DB: originDSN },
      });
      if (hasDatabase) {
        env.HYPERDRIVE_DIRECT_EGRESS = hyperdriveEgress;
      }
      if (mode !== "closed") {
        env.PUBLIC_EGRESS = publicEgress;
      }
      const entry = await freshEntry();
      const response =
        mode === "validation"
          ? await new entry.Management(env, {}).fetch(
              new Request("http://pod/validate", {
                method: "POST",
                headers: { authorization: "Bearer m", "content-type": "application/json" },
                body: JSON.stringify({ version: candidate, artifact }),
              }),
            )
          : await call(new entry.Private(env, {}), "/api/egress");
      assert.equal(response.status, 200, mode);
      const child = await env.__loaderConfig;
      const expected =
        mode === "hyperdrive" ? hyperdriveEgress : mode === "serving" ? publicEgress : null;
      assert.equal(child.globalOutbound, expected, mode);
      assert.equal(Object.hasOwn(child.env, "PUBLIC_EGRESS"), false, mode);
      assert.equal(Object.hasOwn(child.env, "HYPERDRIVE_DIRECT_EGRESS"), false, mode);
      if (mode === "hyperdrive") {
        assert.equal(child.env.DB.connectionString, originDSN);
      } else if (mode === "validation") {
        assert.match(child.env.DB.connectionString, /invalid\.example/);
      }
    }
  },
);
await check("candidate validation rejects undeclared artifact entries", async () => {
  const module = 'export default {fetch(){return new Response("ok")}}';
  const moduleDigest = await digest(module);
  const manifest = {
    schema_version: 2,
    profile: "workerd-bundle-v2",
    compatibility_date: "2026-09-28",
    compatibility_flags: [],
    main_module: "index.js",
    modules: [
      {
        name: "index.js",
        path: "modules/index.js",
        type: "esm",
        sha256: moduleDigest,
        size_bytes: module.length,
      },
    ],
  };
  const parts = [
    tarFile("manifest.json", JSON.stringify(manifest)),
    tarFile("modules/index.js", module),
    tarFile("modules/undeclared.js", "bad"),
    Buffer.alloc(1024),
  ];
  const archive = new Uint8Array(gzipSync(Buffer.concat(parts)));
  artifactObjects.set("invalid.tar.gz", archive);
  const invalidVersion = {
    ...version,
    profile: manifest.profile,
    compatibility_date: manifest.compatibility_date,
    compatibility_flags: [],
    module_sha256: moduleDigest,
    archive_sha256: await digest(archive),
  };
  const invalidArtifact = {
    artifact_id: "art",
    archive_sha256: invalidVersion.archive_sha256,
    size: archive.length,
    ...fixtureRead("http://artifacts.test/invalid.tar.gz"),
  };
  const invalidEnv = makeEnv(null, [], "rel_invalid", {
    exerciseLoader: true,
    version: invalidVersion,
  });
  const invalidEntry = await freshEntry();
  const management = new invalidEntry.Management(invalidEnv, { exports: {} });
  const response = await management.fetch(
    new Request("http://pod/validate", {
      method: "POST",
      headers: { authorization: "Bearer m", "content-type": "application/json" },
      body: JSON.stringify({ version: invalidVersion, artifact: invalidArtifact }),
    }),
  );
  assert.equal(response.status, 503);
});
await check("candidate validation rejects malformed typed module payloads", async () => {
  const main = 'export default {fetch(){return new Response("ok")}}';
  const mainDigest = await digest(main);
  const malformed = [
    { key: "bad-wasm", name: "parser.payload", type: "wasm", bytes: new Uint8Array([1, 2, 3, 4]) },
    { key: "bad-map", name: "index.metadata", type: "source-map", bytes: "not-json" },
    { key: "bad-name", name: "bad\nname.js", type: "esm", bytes: "export default 1" },
  ];
  for (const item of malformed) {
    const bytes = typeof item.bytes === "string" ? encoder.encode(item.bytes) : item.bytes;
    const manifest = {
      schema_version: 2,
      profile: "workerd-bundle-v2",
      compatibility_date: "2026-09-28",
      compatibility_flags: [],
      main_module: "index.js",
      modules: [
        {
          name: "index.js",
          path: "modules/index.js",
          type: "esm",
          sha256: mainDigest,
          size_bytes: main.length,
        },
        {
          name: item.name,
          path: "modules/" + item.name,
          type: item.type,
          sha256: await digest(bytes),
          size_bytes: bytes.length,
        },
      ],
    };
    const archive = artifactArchive(manifest, { "index.js": main, [item.name]: bytes });
    artifactObjects.set(item.key + ".tar.gz", archive);
    const invalidVersion = {
      ...version,
      id: "rel_" + item.key,
      profile: manifest.profile,
      compatibility_date: manifest.compatibility_date,
      compatibility_flags: [],
      module_sha256: mainDigest,
      archive_sha256: await digest(archive),
    };
    const invalidArtifact = {
      artifact_id: "art",
      archive_sha256: invalidVersion.archive_sha256,
      size: archive.length,
      ...fixtureRead("http://artifacts.test/" + item.key + ".tar.gz"),
    };
    const invalidEnv = makeEnv(null, [], invalidVersion.id, {
      exerciseLoader: true,
      version: invalidVersion,
    });
    const invalidEntry = await freshEntry();
    const management = new invalidEntry.Management(invalidEnv, { exports: {} });
    const response = await management.fetch(
      new Request("http://pod/validate", {
        method: "POST",
        headers: { authorization: "Bearer m", "content-type": "application/json" },
        body: JSON.stringify({ version: invalidVersion, artifact: invalidArtifact }),
      }),
    );
    assert.equal(response.status, 503, item.key + " was accepted");
  }
});
await check("expired deployment URLs stop before delayed route cleanup", async () => {
  const isolated = await freshEntry();
  const env = makeEnv(null, [], version.id, { expires: new Date(Date.now() - 1000).toISOString() });
  const response = await new isolated.Private(env, {}).fetch(
    new Request("http://w-test.workers.test/"),
  );
  assert.equal(response.status, 410);
  assert.equal(env.__workerResponses.length, 0);
});
const candidate = { ...version, id: "rel_candidate" };

await check("a 50 percent rollout honors both version keys with krun precedence", async () => {
  const mod = await freshEntry();
  const options = {
    route: { candidate_version: candidate.id, candidate_weight: 50000 },
    versions: { [candidate.id]: candidate },
  };
  const first = new mod.Private(makeEnv(null, [], version.id, options), {});
  const keysByVersion = new Map();
  for (let n = 0; n < 24; n++) {
    const key = `test-user-${n}`;
    const response = await call(first, "/api/test", { "Krun-Workers-Version-Key": key });
    assert.equal(response.status, 200);
    const selected = response.headers.get("x-krun-version");
    keysByVersion.set(selected, key);
    const cloudflare = await call(first, "/api/test", { "Cloudflare-Workers-Version-Key": key });
    assert.equal(cloudflare.headers.get("x-krun-version"), selected);
  }
  assert.equal(keysByVersion.size, 2);
  const headers = {
    "Krun-Workers-Version-Key": keysByVersion.get(candidate.id),
    "Cloudflare-Workers-Version-Key": keysByVersion.get(version.id),
  };
  const secondMod = await freshEntry();
  const second = new secondMod.Private(makeEnv(null, [], version.id, options), {});
  assert.equal(
    (await call(second, "/api/test", headers)).headers.get("x-krun-version"),
    candidate.id,
  );
});

await check("a cached route adopts a candidate and promotes it through deltas", async () => {
  const mod = await freshEntry();
  const changes = [];
  const options = { changes };
  const handler = new mod.Private(makeEnv(null, [], version.id, options), {});
  const host = "w-test.workers.test";
  assert.equal((await call(handler, "/api/test")).headers.get("x-krun-version"), version.id);
  changes.push({
    from: 1,
    to: 2,
    ops: [
      { type: "version_put", version: candidate },
      {
        type: "route_upsert",
        host,
        route: {
          host,
          enabled: true,
          version: version.id,
          candidate_version: candidate.id,
          candidate_weight: 100000,
        },
      },
    ],
  });
  let response;
  for (let n = 0; n < 100; n++) {
    response = await call(handler, "/api/test");
    if (response.headers.get("x-krun-version") === candidate.id) {
      break;
    }
    await new Promise((resolve) => setTimeout(resolve, 5));
  }
  assert.equal(response.headers.get("x-krun-version"), candidate.id);
});

await check("production overrides authorize a 0 percent candidate and bypass cache", async () => {
  const mod = await freshEntry();
  const seen = [];
  const env = makeEnv(null, [], version.id, {
    route: {
      script_name: "fixture",
      public: true,
      candidate_version: candidate.id,
      candidate_weight: 0,
    },
    versions: { [candidate.id]: candidate },
    authorizeOverride({ host, credential }) {
      seen.push({ host, credential });
      return credential === "Bearer verify-key"
        ? Response.json({ allowed: true })
        : new Response(null, { status: 403 });
    },
    workerResponse(request, _key, calls) {
      return Response.json(
        {
          calls,
          authorization: request.headers.get("authorization"),
          krunVersionKey: request.headers.get("krun-workers-version-key"),
          cloudflareVersionKey: request.headers.get("cloudflare-workers-version-key"),
          override: request.headers.get("cloudflare-workers-version-overrides"),
          verify: request.headers.get("krun-workers-verify-authorization"),
        },
        { headers: { "cache-control": "public, s-maxage=60" } },
      );
    },
  });
  const handler = new mod.Private(env, {});
  const ordinary = await call(handler, "/api/cache");
  assert.equal(ordinary.headers.get("x-krun-version"), version.id);
  assert.equal((await ordinary.json()).calls, 1);

  const override = { "Cloudflare-Workers-Version-Overrides": `fixture="${candidate.id}"` };
  const denied = await call(handler, "/api/cache", override);
  assert.equal(denied.status, 403);
  const allowed = await call(handler, "/api/cache", {
    ...override,
    "Krun-Workers-Verify-Authorization": "Bearer verify-key",
    authorization: "Bearer application-key",
    "Krun-Workers-Version-Key": "preferred",
    "Cloudflare-Workers-Version-Key": "ignored",
  });
  assert.equal(allowed.headers.get("x-krun-version"), candidate.id);
  assert.equal(allowed.headers.get("cache-control"), "private, no-store");
  assert.deepEqual(await allowed.json(), {
    calls: 2,
    authorization: "Bearer application-key",
    krunVersionKey: null,
    cloudflareVersionKey: "preferred",
    override: null,
    verify: null,
  });
  assert.deepEqual(seen.at(-1), {
    host: "w-test.workers.test",
    credential: "Bearer verify-key",
  });
  const cached = await call(handler, "/api/cache");
  assert.equal((await cached.json()).calls, 1);
});

await check("public responses cache independently per version and vary header", async () => {
  const mod = await freshEntry();
  const env = makeEnv(null, [], version.id, {
    route: { public: true, candidate_version: candidate.id, candidate_weight: 50000 },
    versions: { [candidate.id]: candidate },
    workerResponse(_request, _key, calls) {
      return Response.json(
        { calls },
        {
          headers: { "cache-control": "public, s-maxage=60", vary: "Accept-Language" },
        },
      );
    },
  });
  const handler = new mod.Private(env, {});
  const keys = new Map();
  for (let n = 0; n < 24 && keys.size !== 2; n++) {
    const key = `cache-user-${n}`;
    const response = await call(handler, "/discover", { "Krun-Workers-Version-Key": key });
    keys.set(response.headers.get("x-krun-version"), key);
    await response.body.cancel();
  }
  assert.equal(keys.size, 2);
  const request = async (key, extra = {}) => {
    const response = await call(handler, "/api/version-cache", {
      "Krun-Workers-Version-Key": key,
      ...extra,
    });
    const body = await response.json();
    return { ...body, version: response.headers.get("x-krun-version") };
  };
  const stable = await request(keys.get(version.id), { "accept-language": "en" });
  const canary = await request(keys.get(candidate.id), { "accept-language": "en" });
  assert.notEqual(canary.calls, stable.calls);
  assert.deepEqual(await request(keys.get(version.id), { "accept-language": "en" }), stable);
  assert.deepEqual(await request(keys.get(candidate.id), { "accept-language": "en" }), canary);
  const french = await request(keys.get(version.id), { "accept-language": "fr" });
  assert.notEqual(french.calls, stable.calls);
  const auth = await request(keys.get(version.id), {
    "accept-language": "en",
    authorization: "Bearer private",
  });
  assert.notEqual(auth.calls, stable.calls);
  assert.deepEqual(await request(keys.get(version.id), { "accept-language": "en" }), stable);
});

await check("only non-expired immutable historical assets can be recovered", async () => {
  const mod = await freshEntry();
  const historical = { ...version, id: "rel_historical" };
  const expired = { ...version, id: "rel_expired" };
  const hashed = fileList.find((file) => file.path.endsWith(".js"));
  const env = makeEnv(
    config,
    fileList.filter((file) => file !== hashed),
    version.id,
    {
      route: {
        retained_versions: [
          { version_id: historical.id, expires_at: new Date(Date.now() + 60000).toISOString() },
          { version_id: expired.id, expires_at: new Date(Date.now() - 1000).toISOString() },
        ],
      },
      versions: { [historical.id]: historical, [expired.id]: expired },
      versionAssets: { [historical.id]: { config, files: [hashed] } },
    },
  );
  const handler = new mod.Private(env, {});
  const response = await call(handler, "/" + hashed.path);
  assert.equal(response.status, 200);
  assert.equal(await response.text(), files[hashed.path]);
  assert.equal(response.headers.get("x-krun-version"), version.id);
  assert.equal(response.headers.get("x-krun-asset-version"), historical.id);
  assert.match(response.headers.get("cache-control"), /max-age=0/);
});

await check(
  "lagging snapshots resolve new immutable assets without changing selected code",
  async () => {
    const mod = await freshEntry();
    const host = "w-test.workers.test";
    const hashed = fileList.find((file) => file.path.endsWith(".js"));
    const route = {
      host,
      enabled: true,
      public: true,
      version: version.id,
      worker_id: version.worker_id,
      environment: version.environment,
    };
    let latest;
    const env = makeEnv(
      config,
      fileList.filter((file) => file !== hashed),
      version.id,
      {
        route,
        routeLookup: () => latest,
        versionAssets: { [candidate.id]: { config, files: [hashed] } },
      },
    );
    const handler = new mod.Private(env, {});
    const initial = await call(handler, "/");
    assert.match(await initial.text(), /<title>root<\/title>/);
    latest = {
      route: { ...route, candidate_version: candidate.id, candidate_weight: 50000 },
      versions: { [version.id]: version, [candidate.id]: candidate },
    };
    const retained = await call(handler, "/" + hashed.path, { "sec-fetch-mode": "navigate" });
    assert.equal(await retained.text(), files[hashed.path]);
    assert.equal(retained.headers.get("x-krun-version"), version.id);
    assert.equal(retained.headers.get("x-krun-asset-version"), candidate.id);
    latest.route = {
      ...route,
      retained_versions: [
        {
          version_id: candidate.id,
          expires_at: new Date(Date.now() - 1000).toISOString(),
        },
      ],
    };
    const expired = await call(handler, "/" + hashed.path, {
      "if-none-match": retained.headers.get("etag"),
    });
    assert.equal((await expired.json()).worker, true);
    assert.equal(expired.headers.get("x-krun-asset-version"), null);
  },
);

await check("service receiver requires management auth and checks fixed target scope", async () => {
  const mod = await freshEntry();
  const fixed = { ...version, id: "rel_binding_fixed" };
  const env = makeEnv(null, [], version.id, {
    route: {
      worker_id: version.worker_id,
      environment: version.environment,
      candidate_version: candidate.id,
      candidate_weight: 100000,
    },
    versions: { [candidate.id]: candidate },
    async workerResponse(request) {
      return Response.json({
        url: request.url,
        app: request.headers.get("authorization"),
        body: await request.text(),
      });
    },
  });
  const platform = env.PLATFORM.fetch;
  env.PLATFORM.fetch = (request) => {
    if (request.url.endsWith("/service-descriptor/" + fixed.id)) {
      return Response.json({ version: fixed });
    }
    if (request.url.endsWith("/service-descriptor/other")) {
      return Response.json({ version: { ...fixed, id: "other", worker_id: "another" } });
    }
    return platform(request);
  };
  const handler = new mod.Management(env, {});
  const invoke = (headers = {}) =>
    handler.fetch(
      new Request("http://runtime:8083/service-invoke", {
        method: "PATCH",
        body: "service body",
        headers: {
          "x-krun-service-host": "w-test.workers.test",
          "x-krun-service-url": "https://app.example/path?q=a%2Fb",
          "x-krun-service-app-authorization": "Bearer business",
          ...headers,
        },
      }),
    );

  assert.equal((await invoke()).status, 403);
  const followed = await invoke({ authorization: "Bearer m" });
  assert.equal(followed.status, 200);
  assert.equal(followed.headers.get("x-krun-version"), candidate.id);
  assert.deepEqual(await followed.json(), {
    url: "https://app.example/path?q=a%2Fb",
    app: "Bearer business",
    body: "service body",
  });
  const pinned = await invoke({
    authorization: "Bearer m",
    "x-krun-service-version": fixed.id,
  });
  assert.equal(pinned.status, 200);
  assert.equal(pinned.headers.get("x-krun-version"), fixed.id);
  const mismatch = await invoke({
    authorization: "Bearer m",
    "x-krun-service-version": "other",
  });
  assert.equal(mismatch.status, 404);
});

console.log(failures === 0 ? "ALL RUNTIME CHECKS PASSED" : failures + " CHECK(S) FAILED");
process.exit(failures === 0 ? 0 : 1);
