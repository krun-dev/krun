import { fetchConfiguration } from "./storage.js";
import {
  normalizePath,
  compileRules,
  assetDecision,
  applyHeaders,
  assetResponse,
  immutableAssetName,
  workerFirst,
} from "./assets.js";
import { WorkerEntrypoint } from "cloudflare:workers";
import { prepareStorageRequest, createCursor, createMultipartToken } from "./storage/signer.js";
import { cacheRequest, createCacheStorage } from "./cache.js";
import { signRequest } from "./storage/signature.js";
import { serviceCall, serviceRequest } from "./service.js";

// Only completed plain data is cached across workerd requests. Each signing call gets
// its own request context; no request-owned I/O object or promise is retained.
const storageGrants = new Map();

const durationBuckets = [0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60];
const requestsByStatusClass = { "1xx": 0, "2xx": 0, "3xx": 0, "4xx": 0, "5xx": 0, other: 0 };
const requestDuration = durationHistogram();
const bundleLoadDuration = { success: durationHistogram(), error: durationHistogram() };
const versionRequests = new Map();
const versionMetricsIdleMs = 60 * 60 * 1000;
const versionMetricsMax = 4096;

function durationHistogram() {
  return { buckets: durationBuckets.map(() => 0), count: 0, sum: 0 };
}

function observeDuration(histogram, seconds) {
  histogram.count++;
  histogram.sum += seconds;
  for (let i = 0; i < durationBuckets.length; i++) {
    if (seconds <= durationBuckets[i]) {
      histogram.buckets[i]++;
      break;
    }
  }
}

function recordRequestMetrics(version, statusClass, startedAt) {
  const seconds = (performance.now() - startedAt) / 1000;
  requestsByStatusClass[statusClass]++;
  observeDuration(requestDuration, seconds);

  const metrics = workerVersionMetrics(version);
  if (!metrics) return;
  if (statusClass === "5xx") {
    metrics.errors5xx++;
  } else {
    metrics.non5xx++;
  }
  observeDuration(metrics.duration, seconds);
  metrics.lastSeen = Date.now();
  lruPut(versionRequests, version.id, metrics, versionMetricsMax);
}

function workerVersionLabels(version) {
  if (!version.organization_id || !version.worker_id || !version.environment) return null;
  return [
    `organization_id=${metricLabel(version.organization_id)}`,
    `worker_id=${metricLabel(version.worker_id)}`,
    `environment=${metricLabel(version.environment)}`,
    `version_id=${metricLabel(version.id)}`,
  ].join(",");
}

function workerVersionMetrics(version) {
  const existing = versionRequests.get(version.id);
  if (existing) return existing;
  const labels = workerVersionLabels(version);
  if (!labels) return null;
  return {
    labels,
    non5xx: 0,
    errors5xx: 0,
    duration: durationHistogram(),
    cpuSeconds: null,
    lastSeen: 0,
  };
}

function workerMemorySamples(env) {
  const memoryByVersion = new Map();
  const isolateSamples = env?.LOADER?.getMemoryUsage?.() ?? [];
  for (const { id, bytes } of isolateSamples) {
    const entry = loadedWorkers.get(id);
    if (!entry || entry.retirementProbe || !Number.isSafeInteger(bytes) || bytes <= 0) continue;

    const labels = workerVersionLabels(entry.metricVersion);
    if (labels) memoryByVersion.set(labels, (memoryByVersion.get(labels) ?? 0) + bytes);
  }
  return Array.from(
    memoryByVersion,
    ([labels, bytes]) => `krun_worker_version_v8_memory_bytes{${labels}} ${bytes}`,
  );
}

function recordWorkerCpu(version, milliseconds) {
  if (!Number.isFinite(milliseconds) || milliseconds <= 0) return;
  const metrics = workerVersionMetrics(version);
  if (!metrics) return;
  metrics.cpuSeconds = (metrics.cpuSeconds ?? 0) + milliseconds / 1000;
  metrics.lastSeen = Date.now();
  lruPut(versionRequests, version.id, metrics, versionMetricsMax);
}

function metricLabel(value) {
  return '"' + value.replaceAll("\\", "\\\\").replaceAll("\n", "\\n").replaceAll('"', '\\"') + '"';
}

function histogramSamples(name, histogram, labels = "") {
  const samples = [];
  const prefix = labels ? labels + "," : "";
  const suffix = labels ? `{${labels}}` : "";
  let cumulative = 0;
  for (const [i, limit] of durationBuckets.entries()) {
    cumulative += histogram.buckets[i];
    samples.push(`${name}_bucket{${prefix}le="${limit}"} ${cumulative}`);
  }
  samples.push(
    `${name}_bucket{${prefix}le="+Inf"} ${histogram.count}`,
    `${name}_count${suffix} ${histogram.count}`,
    `${name}_sum${suffix} ${histogram.sum}`,
  );
  return samples;
}

export class Metrics extends WorkerEntrypoint {
  fetch(request) {
    if (request.method !== "GET" || new URL(request.url).pathname !== "/metrics") {
      return json({ error: "not found" }, 404);
    }

    const samples = [
      ...configMetricSamples(this.env),
      "# TYPE krun_worker_log_records_dropped_total counter",
      `krun_worker_log_records_dropped_total ${droppedLogRecords}`,
      "# HELP krun_execution_slot_loaded Number of Loader entries tracked by the serving runtime.",
      "# TYPE krun_execution_slot_loaded gauge",
      `krun_execution_slot_loaded ${loadedWorkers.size}`,
      "# HELP krun_worker_requests_total Completed HTTP dispatches to business Workers.",
      "# TYPE krun_worker_requests_total counter",
    ];
    for (const [statusClass, count] of Object.entries(requestsByStatusClass)) {
      samples.push(`krun_worker_requests_total{status_class="${statusClass}"} ${count}`);
    }
    samples.push(
      "# HELP krun_worker_request_duration_seconds Business Worker HTTP dispatch time to response.",
      "# TYPE krun_worker_request_duration_seconds histogram",
      ...histogramSamples("krun_worker_request_duration_seconds", requestDuration),
      "# HELP krun_worker_bundle_load_duration_seconds Time spent preparing a serving Worker bundle on a loader cache miss.",
      "# TYPE krun_worker_bundle_load_duration_seconds histogram",
    );
    for (const [outcome, histogram] of Object.entries(bundleLoadDuration)) {
      samples.push(
        ...histogramSamples(
          "krun_worker_bundle_load_duration_seconds",
          histogram,
          `outcome="${outcome}"`,
        ),
      );
    }
    samples.push(
      "# HELP krun_worker_version_requests_total Completed HTTP dispatches by Worker version and outcome.",
      "# TYPE krun_worker_version_requests_total counter",
      "# HELP krun_worker_version_request_duration_seconds HTTP dispatch time to response by Worker version.",
      "# TYPE krun_worker_version_request_duration_seconds histogram",
      "# HELP krun_worker_version_cpu_seconds_total CPU time attributed to completed Worker invocations.",
      "# TYPE krun_worker_version_cpu_seconds_total counter",
      "# HELP krun_worker_version_v8_memory_bytes Last sampled V8 heap and external memory of named serving isolates in the Loader.",
      "# TYPE krun_worker_version_v8_memory_bytes gauge",
      ...workerMemorySamples(this.env),
    );
    const cutoff = Date.now() - versionMetricsIdleMs;
    for (const [id, metrics] of versionRequests) {
      if (metrics.lastSeen < cutoff) {
        versionRequests.delete(id);
        continue;
      }
      const { labels } = metrics;
      if (metrics.cpuSeconds !== null) {
        samples.push(`krun_worker_version_cpu_seconds_total{${labels}} ${metrics.cpuSeconds}`);
      }
      samples.push(
        `krun_worker_version_requests_total{${labels},outcome="non_5xx"} ${metrics.non5xx}`,
        `krun_worker_version_requests_total{${labels},outcome="5xx"} ${metrics.errors5xx}`,
        ...histogramSamples(
          "krun_worker_version_request_duration_seconds",
          metrics.duration,
          labels,
        ),
      );
    }
    return new Response(samples.join("\n") + "\n", {
      headers: { "content-type": "text/plain; version=0.0.4; charset=utf-8" },
    });
  }
}

async function storageGrant(env, props) {
  if (env.VALIDATOR_ONLY === "true" || props.validation === true) {
    throw new Error("Storage access is unavailable during validation");
  }
  const epoch = props.config_epoch;
  requireConfigView(epoch);
  const key = view.epoch + "\0" + props.version_id + "\0" + props.binding + "\0" + props.bucket_id;
  const cached = storageGrants.get(key);
  if (
    cached &&
    cached.bucket_id === props.bucket_id &&
    Date.parse(cached.lease_until) > Date.now() + 5000 &&
    (!cached.expires_at || Date.parse(cached.expires_at) > Date.now() + 120000)
  ) {
    return cached;
  }
  storageGrants.delete(key);
  const grant = await platform(
    env,
    "/versions/" +
      encodeURIComponent(props.version_id) +
      "/bindings/" +
      encodeURIComponent(props.binding) +
      "/credentials",
    { method: "POST" },
  );
  requireConfigView(epoch);
  if (
    grant.version_id !== props.version_id ||
    grant.binding !== props.binding ||
    grant.bucket_id !== props.bucket_id ||
    !grant.secret_access_key ||
    Date.parse(grant.lease_until) <= Date.now()
  ) {
    throw new Error("Storage grant mismatch");
  }
  lruPut(storageGrants, key, grant, 1024);
  return grant;
}
export class VersionStorage extends WorkerEntrypoint {
  async fetch(request) {
    if (request.method !== "POST" || !request.body) {
      return json({ error: "Invalid signing request" }, 400);
    }
    const reader = request.body.getReader();
    const chunks = [];
    let size = 0;
    try {
      for (;;) {
        const { done, value } = await reader.read();
        if (done) {
          break;
        }
        size += value.byteLength;
        if (size > 32768) {
          await reader.cancel();
          return json({ error: "Signing request is too large" }, 413);
        }
        chunks.push(value);
      }
      const bytes = new Uint8Array(size);
      let offset = 0;
      for (const chunk of chunks) {
        bytes.set(chunk, offset);
        offset += chunk.byteLength;
      }
      const args = JSON.parse(new TextDecoder().decode(bytes));
      const action = new URL(request.url).pathname;
      if (action === "/sign") {
        return json(await this.sign(args.operation, args.key, args.options));
      }
      if (action === "/cursor") {
        return json(await this.cursor(args.token, args.options));
      }
      if (action === "/multipart-token") {
        return json(
          await createMultipartToken(
            await storageGrant(this.env, this.ctx.props),
            args.key,
            args.uploadId,
            args.version,
          ),
        );
      }
      return json({ error: "Unknown signing operation" }, 400);
    } catch (error) {
      const invalid = error instanceof TypeError || error instanceof SyntaxError;
      return json(
        {
          type: invalid ? "TypeError" : "Error",
          error: invalid ? "Invalid storage signing options" : "Storage signer unavailable",
        },
        invalid ? 400 : 503,
      );
    } finally {
      reader.releaseLock();
    }
  }
  async sign(operation, key, options) {
    return prepareStorageRequest(
      await storageGrant(this.env, this.ctx.props),
      operation,
      key,
      options,
    );
  }
  async cursor(token, options) {
    return createCursor(await storageGrant(this.env, this.ctx.props), token, options);
  }
}
export class StorageDisabled extends WorkerEntrypoint {
  fetch() {
    throw new Error("Storage access is unavailable during validation");
  }
}

export class VersionCache extends WorkerEntrypoint {
  fetch(request) {
    const scope = this.ctx.props.namespace;
    if (typeof scope !== "string" || !scope || scope.length > 1024) {
      return new Response(null, { status: 400 });
    }
    return cacheRequest(scope, request);
  }
}

// workerd's HTTP disconnect does not reliably invoke a JS stream's cancel
// callback. The trusted entrypoint observes its incoming signal explicitly and
// cancels the RPC body reader, which aborts the child's storage request.
function storageResponse(request, response) {
  if (!response.body) {
    return new Response(null, response);
  }
  const reader = response.body.getReader();
  let stopped = false;
  const stop = () => {
    if (stopped) {
      return;
    }
    stopped = true;
    request.signal.removeEventListener("abort", stop);
    reader.cancel().catch(() => {});
  };
  request.signal.addEventListener("abort", stop, { once: true });
  if (request.signal.aborted) {
    stop();
  }
  const stream = new ReadableStream({
    async pull(controller) {
      try {
        const result = await reader.read();
        if (result.done) {
          request.signal.removeEventListener("abort", stop);
          controller.close();
        } else {
          controller.enqueue(result.value);
        }
      } catch (error) {
        controller.error(error);
      }
    },
    cancel() {
      stop();
    },
  });
  return new Response(stream, response);
}

// Bootstrap reads the configuration revision. Routes load on demand, and a
// long-poll applies incremental updates to the cached routes.
let view = { epoch: "", revision: 0, headRevision: null, routes: new Map(), versions: new Map() };
const versionRefs = new Map();
const routeDescriptors = new WeakMap();
const routeVersions = new Map();
const routeFlights = new Map();
const routeMisses = new Map();
const ROUTE_CACHE_MAX = 4096;
// Sync age affects observability and retirement, not admission of known traffic.
const CONFIG_FRESHNESS_MS = 60_000;
const CONFIG_ACK_MAX_STALE_MS = 10_000;
const agentBundles = new Map();
let agentBundleBytes = 0;
let lastAgentProof = 0;
let lastAgentCurrent = false;
let usingResourceProtocol = false;
let agentFreshnessMillis = 5000;

function resourceProtocol(env) {
  return env.CONFIG_PROTOCOL === "2";
}

async function agentJSON(env, path, headers = {}) {
  const response = await env.POOL_COORDINATOR.fetch("http://pool-coordinator/config/" + path, {
    headers: { ...headers, authorization: `Bearer ${env.MANAGEMENT_TOKEN}` },
    signal: AbortSignal.timeout(3500),
  });
  if (!response.ok) {
    throw Object.assign(new Error("configuration agent " + response.status), {
      status: response.status,
    });
  }
  return response.json();
}

function applyAgentHead(head) {
  usingResourceProtocol = true;
  if (
    Number.isSafeInteger(head.verify_millis) &&
    head.verify_millis >= 100 &&
    head.verify_millis <= 60000
  ) {
    agentFreshnessMillis = head.verify_millis;
  }
  if (!viewLoaded || head.config_epoch !== view.epoch) {
    applyConfigHead(head);
    agentBundles.clear();
    agentBundleBytes = 0;
    lastAgentProof = 0;
  }
  lastAgentCurrent = head.config_current === true;
  configSyncHealthy = head.config_sync_healthy === true && head.config_fresh === true;
  if (
    Number.isSafeInteger(head.confirmed_unix_millis) &&
    head.confirmed_unix_millis > lastAgentProof
  ) {
    lastAgentProof = head.confirmed_unix_millis;
    lastSync = performance.now() - Math.max(0, Date.now() - lastAgentProof);
  }
}

async function resolveAgentRoute(env, host, url, request) {
  const handle = request?.headers.get("x-krun-config-handle");
  let bundle = handle && agentBundles.get(handle);
  if (!bundle) {
    const data =
      handle && /^[a-f0-9]{64}$/.test(handle)
        ? await agentJSON(env, "bundle/" + handle)
        : await agentJSON(env, "resolve", {
            "x-krun-host": host,
            "x-krun-path": url?.pathname || "/",
          });
    if (data.route?.host !== host || !data.handle || !/^[a-f0-9]{32}$/.test(data.config_epoch)) {
      throw new Error("invalid local configuration bundle");
    }
    if (data.config_epoch !== view.epoch) {
      applyAgentHead(await agentJSON(env, "head"));
      if (data.config_epoch !== view.epoch) throw new Error("local configuration epoch changed");
    }
    const descriptors = routeVersionDescriptors(data.route, (id) => data.versions?.[id]);
    data.route.config_generation = data.target_generation;
    routeDescriptors.set(data.route, descriptors);
    bundle = {
      route: data.route,
      epoch: data.config_epoch,
      bytes: encoder.encode(JSON.stringify(data)).length,
    };
    if (!agentBundles.has(data.handle)) {
      agentBundles.set(data.handle, bundle);
      agentBundleBytes += bundle.bytes;
    }
    while (agentBundles.size > 1024 || agentBundleBytes > 16 * 1024 * 1024) {
      const key = agentBundles.keys().next().value;
      agentBundleBytes -= agentBundles.get(key).bytes;
      agentBundles.delete(key);
    }
  }
  if (bundle.epoch !== view.epoch) throw new Error("local configuration epoch mismatch");
  return bundle.route;
}

async function followAgent(env) {
  while (true) {
    lastLoop = Date.now();
    try {
      applyAgentHead(await agentJSON(env, "head"));
    } catch {
      configSyncHealthy = false;
    }
    await sleep(1000);
  }
}
let viewLoaded = false;
let booting = null;
let started = false;
let lastSync = 0;
let configSyncHealthy = false;
let lastAcceptedAck = null;
let lastLoop = 0;
const servingWorkers = new Map();
const loadedWorkers = new Map();
let nextWorkerInstance = 0;
let nextRetirementCheck = 0;
let retirementCheckStarted = 0;
const RETIRE_IDLE_MS = 5 * 60 * 1000;
const RETIRE_CHECK_MS = 5_000;
const RETIRE_CHECK_TIMEOUT_MS = 30_000;
const RETIRE_SCAN_LIMIT = 32;
const RETIRE_BATCH_LIMIT = 4;
const RETIRE_MODULE = "__krun_retirement__.mjs";
const RETIRE_WRAPPER = "__krun_serving_entry__.mjs";
const RETIRE_MARKER = "krun isolate abort requested";
function retirementSource(entry) {
  return `
import { WorkerEntrypoint, abortIsolate } from "cloudflare:workers";
const log = console.log.bind(console);
const RuntimeResponse = Response;
let observable = true;
export function disableRetirement() {
  observable = false;
}
export class ${entry.retirementEntrypoint} extends WorkerEntrypoint {
  fetch(request) {
    if (this.ctx.props.token !== ${JSON.stringify(entry.retirementToken)}) {
      return new RuntimeResponse(null, { status: 403 });
    }
    if (!observable) {
      return new RuntimeResponse(null, { status: 409 });
    }
    if (request.method === "HEAD") {
      return new RuntimeResponse(null, { status: 204 });
    }
    try {
      log(${JSON.stringify(RETIRE_MARKER)});
    } finally {
      abortIsolate("krun isolate retirement");
    }
  }
}
`;
}
const encoder = new TextEncoder();
const decoder = new TextDecoder();
const strictDecoder = new TextDecoder("utf-8", { fatal: true });

const json = (value, status = 200) => Response.json(value, { status });

const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

const sha256 = async (raw) =>
  [
    ...new Uint8Array(
      await crypto.subtle.digest("SHA-256", typeof raw === "string" ? encoder.encode(raw) : raw),
    ),
  ]
    .map((x) => x.toString(16).padStart(2, "0"))
    .join("");

// The bundle profile is manifest.json + one or more modules/* entries
// (+ assets/ in schema 2). Return every regular file so the manifest verifier
// can reject undeclared payloads rather than silently ignoring them.
function untar(raw) {
  const files = new Map();
  let off = 0;

  while (off + 512 <= raw.length) {
    const header = raw.subarray(off, off + 512);
    const base = decoder.decode(header.subarray(0, 100)).replace(/\0.*$/, "");
    const prefix = decoder.decode(header.subarray(345, 500)).replace(/\0.*$/, "");
    const name = prefix ? prefix + "/" + base : base;
    const sizeField = decoder
      .decode(header.subarray(124, 136))
      .replace(/[\0 ].*$/, "")
      .trim();
    const size = parseInt(sizeField, 8) || 0;
    const type = header[156];

    if (!name) {
      break;
    }

    const end = off + 512 + size;
    const next = off + 512 + Math.ceil(size / 512) * 512;

    if (type !== 48 || size < 0 || end > raw.length || next > raw.length || files.has(name)) {
      throw new Error("invalid artifact entry");
    }

    if (name !== "manifest.json" && !name.startsWith("modules/") && !name.startsWith("assets/")) {
      throw new Error("unsupported artifact entry");
    }

    files.set(name, raw.subarray(off + 512, end));
    off = next;
  }

  return files;
}

const portableUSTAR = (name) => {
  const bytes = encoder.encode(name).length;

  if (bytes <= 100) {
    return true;
  }

  if (bytes > 256) {
    return false;
  }

  for (let index = name.lastIndexOf("/"); index >= 0; index = name.lastIndexOf("/", index - 1)) {
    if (
      encoder.encode(name.slice(0, index)).length <= 155 &&
      encoder.encode(name.slice(index + 1)).length <= 100
    ) {
      return true;
    }
  }

  return false;
};

const safeModuleName = (name, maxBytes = 240, prefix = "modules/") =>
  typeof name === "string" &&
  name !== "" &&
  encoder.encode(name).length <= maxBytes &&
  !name.startsWith("/") &&
  !name.startsWith("../") &&
  !name.includes("\\") &&
  !name.split("/").some((part) => part === "" || part === "." || part === "..") &&
  ![...name].some((char) => {
    const code = char.codePointAt(0);

    return code < 0x20 || code === 0x7f;
  }) &&
  portableUSTAR(prefix + name);

const sameStrings = (a, b) =>
  Array.isArray(a) && Array.isArray(b) && a.length === b.length && a.every((v, i) => v === b[i]);

const exactKeys = (value, keys) =>
  value &&
  typeof value === "object" &&
  !Array.isArray(value) &&
  Object.keys(value).every((key) => keys.includes(key));

const bytesBuffer = (bytes) => bytes.slice().buffer;

async function loadArtifact(archive, descriptor) {
  const files = untar(await gunzip(archive));
  const manifestBytes = files.get("manifest.json");

  if (!manifestBytes) {
    throw new Error("artifact manifest missing");
  }

  let manifest;

  try {
    manifest = JSON.parse(strictDecoder.decode(manifestBytes));
  } catch {
    throw new Error("artifact manifest invalid");
  }

  if (
    !exactKeys(manifest, [
      "schema_version",
      "profile",
      "compatibility_date",
      "compatibility_flags",
      "main_module",
      "modules",
      "assets",
    ]) ||
    manifest.schema_version !== 2 ||
    manifest.profile !== "workerd-bundle-v2" ||
    typeof manifest.compatibility_date !== "string" ||
    !/^\d{4}-\d{2}-\d{2}$/.test(manifest.compatibility_date) ||
    manifest.compatibility_date < "2021-11-02" ||
    manifest.compatibility_date > "2026-09-28" ||
    (manifest.compatibility_flags !== undefined &&
      (!Array.isArray(manifest.compatibility_flags) ||
        manifest.compatibility_flags.length > 32 ||
        manifest.compatibility_flags.some(
          (flag) => typeof flag !== "string" || !/^[a-z][a-z0-9_]{0,63}$/.test(flag),
        ) ||
        new Set(manifest.compatibility_flags).size !== manifest.compatibility_flags.length)) ||
    !safeModuleName(manifest.main_module) ||
    !Array.isArray(manifest.modules) ||
    manifest.modules.length === 0 ||
    manifest.modules.length > 512
  ) {
    throw new Error("artifact manifest unsupported");
  }

  manifest.compatibility_flags = manifest.compatibility_flags || [];

  if (
    descriptor.profile !== manifest.profile ||
    descriptor.compatibility_date !== manifest.compatibility_date ||
    !sameStrings(descriptor.compatibility_flags || [], manifest.compatibility_flags)
  ) {
    throw new Error("artifact compatibility mismatch");
  }

  const allowedTypes = new Set(["esm", "commonjs", "wasm", "text", "data", "source-map"]);
  const modules = {};
  const declared = new Set(["manifest.json"]);
  let mainDigest = "";
  let total = 0;

  for (const module of manifest.modules) {
    if (
      !exactKeys(module, ["name", "path", "type", "sha256", "size_bytes"]) ||
      !safeModuleName(module.name) ||
      module.path !== "modules/" + module.name ||
      !allowedTypes.has(module.type) ||
      typeof module.sha256 !== "string" ||
      !/^[0-9a-f]{64}$/.test(module.sha256) ||
      !Number.isInteger(module.size_bytes) ||
      module.size_bytes < 0 ||
      module.size_bytes > 2 * 1024 * 1024 ||
      declared.has(module.path)
    ) {
      throw new Error("artifact module metadata invalid");
    }

    const bytes = files.get(module.path);

    if (!bytes || bytes.length !== module.size_bytes || (await sha256(bytes)) !== module.sha256) {
      throw new Error("artifact module mismatch");
    }

    declared.add(module.path);
    total += bytes.length;

    if (total > 8 * 1024 * 1024) {
      throw new Error("artifact modules too large");
    }

    if (module.name === manifest.main_module) {
      if (module.type !== "esm" && module.type !== "commonjs") {
        throw new Error("artifact main module type invalid");
      }

      mainDigest = module.sha256;
    }

    try {
      if (module.type === "esm") {
        modules[module.name] = { js: strictDecoder.decode(bytes) };
      } else if (module.type === "commonjs") {
        modules[module.name] = { cjs: strictDecoder.decode(bytes) };
      } else if (module.type === "text") {
        modules[module.name] = { text: strictDecoder.decode(bytes) };
      } else if (module.type === "data") {
        modules[module.name] = { data: bytesBuffer(bytes) };
      } else if (module.type === "wasm") {
        if (
          bytes.length < 8 ||
          bytes[0] !== 0 ||
          bytes[1] !== 97 ||
          bytes[2] !== 115 ||
          bytes[3] !== 109
        ) {
          throw new Error("artifact wasm module invalid");
        }

        modules[module.name] = { wasm: bytesBuffer(bytes) };
      } else if (module.type === "source-map") {
        // Source maps are integrity-checked archive metadata, not Loader modules.
        JSON.parse(strictDecoder.decode(bytes));
      }
    } catch {
      throw new Error("artifact text module invalid");
    }
  }

  if (!mainDigest || mainDigest !== descriptor.module_sha256) {
    throw new Error("artifact main module mismatch");
  }

  if (manifest.assets !== undefined) {
    const assets = manifest.assets;

    if (
      !exactKeys(assets, [
        "directory",
        "binding",
        "run_worker_first",
        "not_found_handling",
        "html_handling",
        "base_path",
        "_headers",
        "_redirects",
        "files",
      ]) ||
      !Array.isArray(assets.files)
    ) {
      throw new Error("artifact assets invalid");
    }

    for (const file of assets.files) {
      if (
        !exactKeys(file, ["path", "sha256", "size_bytes", "content_type"]) ||
        !safeModuleName(file.path, 240, "assets/") ||
        typeof file.sha256 !== "string" ||
        typeof file.content_type !== "string" ||
        !Number.isInteger(file.size_bytes)
      ) {
        throw new Error("artifact asset metadata invalid");
      }

      const archivePath = "assets/" + file.path;
      const bytes = files.get(archivePath);

      if (
        declared.has(archivePath) ||
        !bytes ||
        bytes.length !== file.size_bytes ||
        (await sha256(bytes)) !== file.sha256
      ) {
        throw new Error("artifact asset mismatch");
      }

      declared.add(archivePath);
    }
  }

  if (files.size !== declared.size || [...files.keys()].some((name) => !declared.has(name))) {
    throw new Error("artifact contains undeclared entries");
  }

  return { manifest, modules };
}

async function platformResponse(env, path, init = {}, timeout = 2000) {
  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), timeout);
  const headers = new Headers(init.headers);
  headers.set("authorization", `Bearer ${env.RUNTIME_TOKEN}`);
  headers.set("x-runtime-pool", env.RUNTIME_POOL || "default");
  if (resourceProtocol(env)) headers.set("x-krun-config-protocol", "2");

  if (init.body) {
    headers.set("content-type", "application/json");
  }

  try {
    return await env.PLATFORM.fetch(
      new Request("http://platform/api/internal/workers" + path, {
        ...init,
        headers,
        signal: controller.signal,
      }),
    );
  } finally {
    clearTimeout(timer);
  }
}

async function platform(env, path, init = {}) {
  const response = await platformResponse(env, path, init);

  if (!response.ok) {
    throw Object.assign(new Error("platform " + response.status), { status: response.status });
  }

  return response.json();
}

// Refresh during normal polling so the object store can still serve a
// checkpoint when a route lookup temporarily cannot reach the control plane.
async function checkpointGrant(env, refreshBefore = 5000) {
  const epoch = view.epoch;
  const key = epoch + "\0checkpoints";
  const cached = readGrants.get(key);
  if (usableReadGrant(cached) && Date.parse(cached.lease_until) > Date.now() + refreshBefore) {
    return cached;
  }
  const grant = await platform(env, "/config/credentials?epoch=" + encodeURIComponent(epoch), {
    method: "POST",
  });
  if (view.epoch !== epoch || !usableReadGrant(grant)) {
    throw new Error("Checkpoint read grant unavailable");
  }
  lruPut(readGrants, key, grant, 1024);
  return grant;
}

async function fetchCheckpoint(env, url, timeout) {
  if (env.CONFIG_STORAGE_STS !== "1") {
    return fetchConfiguration(env, url, timeout);
  }
  const epoch = view.epoch;
  const base = env.CONFIG_BASE + "/epochs/" + epoch + "/";
  if (!url.startsWith(base)) {
    throw new Error("configuration URL outside checkpoint scope");
  }
  const name = url.slice(base.length);
  if (!/^shards\/[a-f0-9]{2}\/(latest\.json|[0-9]+\.json\.gz)$/.test(name)) {
    throw new Error("invalid checkpoint object name");
  }
  const grant = await checkpointGrant(env);
  if (epoch !== view.epoch) {
    throw new Error("checkpoint epoch changed");
  }
  const signed = await signRequest(grant, "GET", grant.prefix + name);
  return fetch(signed.url, {
    method: signed.method,
    headers: signed.headers,
    redirect: "manual",
    signal: AbortSignal.timeout(timeout),
  });
}

async function requestJSON(env, url, timeout) {
  const response = await fetchCheckpoint(env, url, timeout);

  if (!response.ok) {
    throw new Error("config " + response.status);
  }

  return response.json();
}

async function requestBytes(env, url, timeout) {
  const response = await fetchCheckpoint(env, url, timeout);

  if (!response.ok) {
    throw new Error("config " + response.status);
  }

  return new Uint8Array(await response.arrayBuffer());
}

async function gunzip(raw) {
  return new Uint8Array(
    await new Response(
      new Blob([raw]).stream().pipeThrough(new DecompressionStream("gzip")),
    ).arrayBuffer(),
  );
}

function applyConfigHead(head, pool) {
  if (head?.lazy_routes !== true) {
    throw new Error("unsupported config head");
  }

  if (pool && head.pool && head.pool !== pool) {
    throw new Error("snapshot pool mismatch");
  }
  if (
    !/^[0-9a-f]{32}$/.test(head.config_epoch) ||
    !Number.isSafeInteger(head.config_revision) ||
    head.config_revision < 0
  ) {
    throw new Error("invalid config cursor");
  }

  if (head.config_epoch !== view.epoch) {
    for (const entry of servingWorkers.values()) {
      entry.assetManifest = null;
    }
    servingWorkers.clear();
    storageGrants.clear();
    readGrants.clear();
    manifests.clear();
  }
  view = {
    epoch: head.config_epoch,
    revision: head.config_revision,
    headRevision: head.config_revision,
    routes: new Map(),
    versions: new Map(),
  };
  versionRefs.clear();
  routeVersions.clear();
  routeMisses.clear();
  viewLoaded = true;
  markConfigSynced();
  lastAcceptedAck = null;

  return view;
}

function invalidateConfig() {
  viewLoaded = false;
  lastSync = 0;
  configSyncHealthy = false;
}

function markConfigSynced() {
  lastSync = performance.now();
  configSyncHealthy = true;
}

function configDenied(status) {
  return status === 401 || status === 403;
}

function configFresh(now) {
  return (
    viewLoaded &&
    (!usingResourceProtocol || configSyncHealthy) &&
    now - lastSync < (usingResourceProtocol ? agentFreshnessMillis : CONFIG_FRESHNESS_MS)
  );
}

function configMetricSamples(env) {
  const now = performance.now();
  const fresh = configFresh(now);
  const lag = view.headRevision === null ? null : view.headRevision - view.revision;
  const currentACK =
    !resourceProtocol(env) &&
    viewLoaded &&
    lastAcceptedAck?.revision === view.revision &&
    now - lastAcceptedAck.time <= CONFIG_ACK_MAX_STALE_MS;
  const converged = resourceProtocol(env)
    ? fresh && lastAgentCurrent
    : fresh && lag === 0 && currentACK;
  const samples = [
    "# HELP krun_runtime_config_fresh Whether the local configuration is within the freshness threshold.",
    "# TYPE krun_runtime_config_fresh gauge",
    `krun_runtime_config_fresh ${Number(fresh)}`,
    "# HELP krun_runtime_config_ack_current Whether the control plane recently accepted an ACK for the applied revision.",
    "# TYPE krun_runtime_config_ack_current gauge",
    `krun_runtime_config_ack_current ${Number(currentACK)}`,
    "# HELP krun_runtime_config_converged Whether the subscribed configuration is fresh and acknowledged; v1 also requires the global head.",
    "# TYPE krun_runtime_config_converged gauge",
    `krun_runtime_config_converged ${Number(converged)}`,
  ];
  if (viewLoaded) {
    samples.push(
      "# HELP krun_runtime_config_sync_age_seconds Time since the last successful configuration sync.",
      "# TYPE krun_runtime_config_sync_age_seconds gauge",
      `krun_runtime_config_sync_age_seconds ${(now - lastSync) / 1000}`,
    );
  }
  if (fresh && lag !== null) {
    samples.push(
      "# HELP krun_runtime_config_revision_lag Revisions remaining to the head last reported by the configuration feed.",
      "# TYPE krun_runtime_config_revision_lag gauge",
      `krun_runtime_config_revision_lag ${lag}`,
    );
  }
  return samples;
}

function requireConfigView(epoch = view.epoch) {
  // Transport failures retain the last confirmed view. Only an explicit reset,
  // epoch mismatch or configuration authorization denial fences that view.
  if (!viewLoaded) {
    throw new Error("platform configuration is unconfirmed");
  }
  if (view.epoch !== epoch) {
    throw new Error("platform configuration epoch changed");
  }
}

async function bootstrapFromControl(env) {
  if (resourceProtocol(env)) {
    const head = await agentJSON(env, "head");
    applyAgentHead(head);
    return view;
  }
  const head = await platform(env, "/config/snapshot");

  return applyConfigHead(head, env.RUNTIME_POOL || "default");
}

function ensureBootstrap(env) {
  if (viewLoaded) {
    return Promise.resolve(view);
  }

  if (!booting) {
    booting = bootstrapFromControl(env).finally(() => {
      booting = null;
    });
  }

  return booting;
}

function routeVersionIDs(route) {
  const ids = [route.version, route.candidate_version];
  for (const retained of route.retained_versions || []) {
    ids.push(retained.version_id);
  }
  return [...new Set(ids.filter(Boolean))];
}

function routeVersionDescriptors(route, getVersion) {
  if (
    route.candidate_version &&
    (!route.version ||
      route.version === route.candidate_version ||
      !Number.isSafeInteger(route.candidate_weight ?? 0) ||
      (route.candidate_weight ?? 0) < 0 ||
      (route.candidate_weight ?? 0) > 100000)
  ) {
    throw new Error("invalid version split");
  }
  const descriptors = new Map();
  for (const id of routeVersionIDs(route)) {
    const version = getVersion(id);
    if (
      version?.id !== id ||
      (route.worker_id && version.worker_id !== route.worker_id) ||
      (route.environment && version.environment !== route.environment)
    ) {
      throw new Error("route descriptor missing or invalid");
    }
    descriptors.set(id, version);
  }
  return descriptors;
}

function referenceRoute(route, descriptors) {
  routeDescriptors.set(route, descriptors);
  for (const [id, version] of descriptors) {
    view.versions.set(id, version);
    versionRefs.set(id, (versionRefs.get(id) || 0) + 1);
  }
}

function unreferenceRoute(route) {
  for (const id of routeVersionIDs(route)) {
    const count = (versionRefs.get(id) || 0) - 1;
    if (count > 0) {
      versionRefs.set(id, count);
    } else {
      versionRefs.delete(id);
      view.versions.delete(id);
    }
  }
}

function applyBatch(batch) {
  if (batch.config_epoch !== view.epoch) {
    return false;
  }
  if (!viewLoaded || Number(batch.from) !== view.revision) {
    return false;
  }
  const revision = Number(batch.to);
  const headRevision = batch.config_head_revision ?? null;
  if (
    !Number.isSafeInteger(revision) ||
    revision <= view.revision ||
    (headRevision !== null && (!Number.isSafeInteger(headRevision) || headRevision < revision))
  ) {
    return false;
  }

  // Resolve descriptors before changing indexes, so a malformed batch cannot
  // leave a partial view or alter any descriptor held by an in-flight request.
  const ops = batch.ops || [];
  const supplied = new Map();
  const updates = new Map();
  for (const op of ops) {
    if (op.type === "version_put" && op.version?.id) {
      supplied.set(op.version.id, op.version);
    } else if (
      (op.type !== "route_upsert" && op.type !== "route_delete") ||
      !op.host ||
      (op.type === "route_upsert" &&
        (op.route?.host !== op.host ||
          (op.route.match ? op.route.match + ":" + op.route.path : "") !== (op.route_key || "")))
    ) {
      throw new Error("invalid config op " + op.type);
    }
  }

  for (const op of ops) {
    if (op.type === "version_put") {
      continue;
    }
    const host = op.host.toLowerCase();
    if (!view.routes.has(host) || (routeVersions.get(host) || 0) > revision) {
      continue;
    }
    if (!op.route_key && op.type === "route_upsert") {
      updates.set(
        op,
        routeVersionDescriptors(op.route, (id) => supplied.get(id) || view.versions.get(id)),
      );
    }
  }

  for (const op of ops) {
    if (op.type === "version_put") {
      if (versionRefs.has(op.version.id)) {
        view.versions.set(op.version.id, op.version);
      }
      continue;
    }
    const host = op.host.toLowerCase();
    const old = view.routes.get(host);
    routeMisses.delete(host);
    if (!old || (routeVersions.get(host) || 0) > revision) {
      continue;
    }
    if (op.route_key) {
      // Reload the complete host at one revision, including unchanged paths.
      forgetRoute(host);
      continue;
    }
    unreferenceRoute(old);
    if (op.type === "route_delete") {
      view.routes.delete(host);
      routeVersions.delete(host);
    } else {
      view.routes.set(host, op.route);
      routeVersions.set(host, revision);
      referenceRoute(op.route, updates.get(op));
    }
  }

  view.revision = revision;
  view.headRevision = headRevision;
  markConfigSynced();

  return true;
}

function forgetRoute(host) {
  const route = view.routes.get(host);
  view.routes.delete(host);
  routeVersions.delete(host);

  for (const entry of Array.isArray(route) ? route : route ? [route] : []) {
    unreferenceRoute(entry);
  }
}

function matchManagedPath(routes, url) {
  const raw = url.pathname;
  if (/\/\/|%(?![0-9a-f]{2})|%(?:2f|5c|25|0[0-9a-f]|1[0-9a-f]|7f)/i.test(raw)) {
    return { invalidPath: true };
  }
  const path = raw.replace(/%([0-9a-f]{2})/gi, (escape, hex) => {
    const character = String.fromCharCode(parseInt(hex, 16));
    return /^[a-z0-9._~-]$/i.test(character) ? character : escape.toUpperCase();
  });
  if (path.split("/").some((segment) => segment === "." || segment === "..")) {
    return { invalidPath: true };
  }
  let best = null;
  for (const route of routes) {
    if (route.match === "exact" && path === route.path) {
      return route;
    }
    if (
      route.match === "prefix" &&
      (route.path === "/" || path === route.path || path.startsWith(route.path + "/")) &&
      (!best || route.path.length > best.path.length)
    ) {
      best = route;
    }
  }
  return best;
}

async function resolveRoute(env, host, url, request) {
  if (resourceProtocol(env)) return resolveAgentRoute(env, host, url, request);
  const routes = await resolveHostRoutes(env, host);
  if (!Array.isArray(routes)) {
    return routes;
  }
  return url ? matchManagedPath(routes, url) : null;
}

async function resolveHostRoutes(env, host) {
  const cached = view.routes.get(host);

  if (cached) {
    view.routes.delete(host);
    view.routes.set(host, cached);

    return cached;
  }

  if ((routeMisses.get(host) || 0) > Date.now()) {
    return null;
  }

  const epoch = view.epoch;
  return coalesce(routeFlights, epoch + "\0" + host, async () => {
    for (let attempt = 0; attempt < 3; attempt++) {
      if (!viewLoaded || view.epoch !== epoch) {
        throw new Error("route lookup epoch changed");
      }
      const before = view;
      const revision = before.revision;
      let snapshot;
      let fromStorage = false;

      try {
        const response = await platformResponse(
          env,
          "/config/routes/" + encodeURIComponent(host),
          {},
          2000,
        );

        if (configDenied(response.status) && before === view) {
          invalidateConfig();
          throw new Error("route lookup authorization rejected");
        }

        if (response.status === 404) {
          if (before !== view || revision !== view.revision || !viewLoaded) {
            continue;
          }
          if (response.headers.get("x-krun-config-epoch") !== epoch) {
            invalidateConfig();
            throw new Error("route lookup epoch mismatch");
          }
          const reported = response.headers.get("x-krun-config-revision");
          if (
            reported === null ||
            !Number.isSafeInteger(Number(reported)) ||
            Number(reported) < revision
          ) {
            throw new Error("route lookup revision is stale");
          }
          lruPut(routeMisses, host, Date.now() + 2000, 1024);

          return null;
        }

        if (!response.ok) {
          throw new Error("route lookup " + response.status);
        }

        snapshot = await response.json();
      } catch (e) {
        if (!env.CONFIG_BASE || before !== view || !viewLoaded) {
          throw e;
        }

        const shard = (await sha256(host)).slice(0, 2);
        const prefix = env.CONFIG_BASE + "/epochs/" + epoch + "/";
        let latest;

        try {
          latest = await requestJSON(env, prefix + "shards/" + shard + "/latest.json", 2000);
        } catch {
          throw e;
        }

        const expected = "shards/" + shard + "/" + latest.config_revision + ".json.gz";
        if (
          latest.config_epoch !== epoch ||
          !Number.isSafeInteger(latest.config_revision) ||
          latest.config_revision < revision ||
          latest.snapshot !== expected
        ) {
          throw new Error("route shard cursor mismatch");
        }
        const raw = await requestBytes(env, prefix + expected, 5000);

        if ((await sha256(raw)) !== latest.sha256) {
          throw new Error("route shard digest mismatch");
        }

        snapshot = JSON.parse(decoder.decode(await gunzip(raw)));
        if (snapshot.config_revision !== latest.config_revision) {
          throw new Error("route shard revision mismatch");
        }
        fromStorage = true;
      }

      if (snapshot.pool !== (env.RUNTIME_POOL || "default")) {
        throw new Error("route lookup pool mismatch");
      }

      if (before !== view || revision !== view.revision || !viewLoaded) {
        continue;
      }
      if (snapshot.config_epoch !== epoch || view.epoch !== epoch) {
        if (!fromStorage && view.epoch === epoch) {
          invalidateConfig();
        }
        throw new Error("route lookup epoch mismatch");
      }
      if (!Number.isSafeInteger(snapshot.config_revision) || snapshot.config_revision < revision) {
        throw new Error("route lookup revision is stale");
      }

      const routes = [...(snapshot.routes || []), ...(snapshot.managed_routes || [])].filter(
        (route) => route.host === host,
      );

      if (routes.length === 0) {
        lruPut(routeMisses, host, Date.now() + 2000, 1024);

        return null;
      }

      const managed = routes.every(
        (route) =>
          (route.match === "exact" || route.match === "prefix") && route.path?.startsWith("/"),
      );
      if (!managed && (routes.length !== 1 || routes[0].match)) {
        throw new Error("invalid host route set");
      }
      const descriptors = routes.map((route) =>
        routeVersionDescriptors(route, (id) => snapshot.versions?.[id]),
      );
      const value = managed ? routes : routes[0];

      forgetRoute(host);
      view.routes.set(host, value);
      routeVersions.set(host, snapshot.config_revision);
      routes.forEach((route, index) => referenceRoute(route, descriptors[index]));

      while (view.routes.size > ROUTE_CACHE_MAX) {
        forgetRoute(view.routes.keys().next().value);
      }

      return value;
    }

    throw new Error("route changed during cold lookup");
  });
}

async function sendAck(env) {
  const acknowledged = view;
  const revision = acknowledged.revision;
  try {
    if (env.POOL_SLOT && env.POOL_SLOT !== "krun-unassigned-slot") {
      const grant = await env.POOL_COORDINATOR.fetch("http://pool-coordinator/ack", {
        headers: {
          authorization: `Bearer ${env.MANAGEMENT_TOKEN}`,
          "x-krun-config-epoch": acknowledged.epoch,
          "x-krun-config-revision": String(revision),
        },
        signal: AbortSignal.timeout(1000),
      });
      if (!grant.ok || acknowledged !== view || revision !== view.revision) {
        return;
      }
    }
    await platform(env, "/ack", {
      method: "POST",
      body: JSON.stringify({
        pod: env.POD_NAME,
        pod_uid: env.POD_UID,
        pool: env.RUNTIME_POOL || "default",
        config_epoch: acknowledged.epoch,
        revision,
      }),
    });
    if (viewLoaded && acknowledged === view && revision >= (lastAcceptedAck?.revision ?? 0)) {
      lastAcceptedAck = { revision, time: performance.now() };
    }
  } catch (e) {
    if (acknowledged === view) {
      configSyncHealthy = false;
      if (e.status === 409 || configDenied(e.status)) {
        invalidateConfig();
      }
    }
  }
}

// One long-poll per Pod. 5s waits keep ack heartbeats fresh without the old
// 500ms full-snapshot polling loop.
async function follow(env) {
  let backoff = 1000;
  let lastAck = 0;
  let lastCheckpointCheck = 0;

  while (true) {
    lastLoop = Date.now();

    try {
      await ensureBootstrap(env);

      if (env.CONFIG_STORAGE_STS === "1" && Date.now() - lastCheckpointCheck > 30000) {
        lastCheckpointCheck = Date.now();
        await checkpointGrant(env, 60000).catch(() => {});
      }

      if (Date.now() - lastAck > 5000) {
        await sendAck(env);
        lastAck = Date.now();
        if (!viewLoaded) {
          continue;
        }
      }

      const polled = view;
      const since = polled.revision;
      const response = await platformResponse(
        env,
        `/config/changes?since=${since}&epoch=${polled.epoch}&wait=5s`,
        {},
        30000,
      );
      if (polled !== view || since !== view.revision || !viewLoaded) {
        continue;
      }

      if (response.status === 204) {
        if (response.headers.get("x-krun-config-epoch") !== polled.epoch) {
          invalidateConfig();
          continue;
        }
        polled.headRevision = polled.revision;
        markConfigSynced();
        await sleep(250);
        backoff = 1000;
        continue;
      }

      if (response.status === 409) {
        invalidateConfig();
        await ensureBootstrap(env);
        lastAck = 0;
        backoff = 1000;
        continue;
      }

      if (!response.ok) {
        if (configDenied(response.status)) {
          invalidateConfig();
        }
        throw new Error("config changes " + response.status);
      }

      const batch = await response.json();
      if (polled !== view || since !== view.revision || !viewLoaded) {
        continue;
      }

      let applied = false;
      try {
        applied = applyBatch(batch);
      } catch (e) {
        invalidateConfig();
        throw e;
      }

      if (!applied) {
        invalidateConfig();
        await ensureBootstrap(env);
      }

      backoff = 1000;
    } catch (e) {
      configSyncHealthy = false;
      await sleep(backoff);
      backoff = Math.min(backoff * 2, 15000);
    }
  }
}

function ensureStarted(env, ctx) {
  usingResourceProtocol = resourceProtocol(env);
  // A cancelled waitUntil callback may never run follow()'s finally; restart a
  // loop that has made no progress for two minutes.
  if (started && Date.now() - lastLoop < 120000) {
    return;
  }

  started = true;
  const loop = (resourceProtocol(env) ? followAgent(env) : follow(env)).finally(() => {
    started = false;
  });

  if (ctx && typeof ctx.waitUntil === "function") {
    ctx.waitUntil(loop);
  }
}

// Only completed grants are retained across requests. The cloud session can
// outlive this local authorization lease; renew through Go before new reads.
const readGrants = new Map();

function usableReadGrant(grant) {
  return (
    grant &&
    grant.access_key_id &&
    grant.secret_access_key &&
    Date.parse(grant.lease_until) > Date.now() + 5000 &&
    (!grant.expires_at || Date.parse(grant.expires_at) > Date.now() + 120000)
  );
}

async function readGrant(env, key, endpoint, initial) {
  key = view.epoch + "\0" + key;
  const cached = readGrants.get(key);
  if (usableReadGrant(cached)) {
    lruPut(readGrants, key, cached, 1024);
    return cached;
  }
  readGrants.delete(key);
  const grant = usableReadGrant(initial)
    ? initial
    : await platform(env, endpoint, { method: "POST" });
  if (!usableReadGrant(grant)) {
    throw new Error("Runtime read grant unavailable");
  }
  lruPut(readGrants, key, grant, 1024);
  return grant;
}

async function signedRead(grant, name, method = "GET") {
  if (
    !usableReadGrant(grant) ||
    !safeModuleName(name, 240, "assets/") ||
    (method !== "GET" && method !== "HEAD") ||
    typeof grant.prefix !== "string" ||
    !grant.prefix.endsWith("/") ||
    grant.prefix
      .split("/")
      .slice(0, -1)
      .some((part) => !part || part === "." || part === "..")
  ) {
    throw new Error("Invalid runtime read scope");
  }
  const signed = await signRequest(grant, method, grant.prefix + name, {
    "response-content-encoding": "identity",
  });
  return fetch(signed.url, {
    method: signed.method,
    headers: signed.headers,
    redirect: "manual",
    signal: AbortSignal.timeout(15000),
  });
}

// Asset manifests are immutable per version; skip re-fetching them per request.
const manifests = new Map();
const manifestFlights = new Map();
const assetFlights = new Map();

function lruPut(cache, key, value, max) {
  cache.delete(key);
  cache.set(key, value);

  while (cache.size > max) {
    cache.delete(cache.keys().next().value);
  }
}

function coalesce(cache, key, load) {
  if (cache.has(key)) {
    return cache.get(key);
  }

  const flight = Promise.resolve()
    .then(load)
    .finally(() => cache.delete(key));
  cache.set(key, flight);

  return flight;
}

async function assetManifest(env, version) {
  // A loaded isolate may need its routing manifest after the shared LRU evicts it.
  const loaded = servingWorkers.get(version.id)?.assetManifest;
  if (loaded) {
    return loaded;
  }

  const key = view.epoch + "\0" + version.id;
  const cached = manifests.get(key);

  if (cached) {
    lruPut(manifests, key, cached, 512);

    return cached;
  }

  return coalesce(manifestFlights, key, async () => {
    const m = await platform(env, "/versions/" + encodeURIComponent(version.id) + "/assets");
    // Build the path index once per immutable manifest, including ASSETS binding.
    m.index = new Map((m.files || []).map((file) => ["/" + file.path, file.path]));
    m.rules = compileRules(m.config || {});
    m.metadata = new Map((m.files || []).map((file) => [file.path, file]));
    lruPut(manifests, key, m, 512);

    return m;
  });
}

// Per-file lazy loading from the shared bucket, with a bounded in-memory LRU.
// workerd has no filesystem, so this is the local cache.
const assetCache = new Map();
let assetCacheBytes = 0;

function cacheGet(key) {
  const hit = assetCache.get(key);

  if (hit) {
    assetCache.delete(key);
    assetCache.set(key, hit);
  }

  return hit;
}

function cachePut(env, key, value) {
  const previous = assetCache.get(key);

  if (previous) {
    assetCacheBytes -= previous.bytes.length;
  }

  assetCache.set(key, value);
  assetCacheBytes += value.bytes.length;
  const max = Number(env.ASSETS_CACHE_MAX || 0) || 64 * 1024 * 1024;

  while (assetCacheBytes > max && assetCache.size > 0) {
    const first = assetCache.keys().next().value;
    const old = assetCache.get(first);
    assetCacheBytes -= old.bytes.length;
    assetCache.delete(first);
  }
}

async function readVerifiedAsset(response, metadata, mismatchMessage) {
  const bytes = new Uint8Array(await response.arrayBuffer());

  if (bytes.length !== metadata.size_bytes || (await sha256(bytes)) !== metadata.sha256) {
    throw new Error(mismatchMessage);
  }

  return { bytes, content_type: metadata.content_type, digest: metadata.sha256 };
}

async function assetBytes(env, version, path, manifest) {
  const key = version.id + "\0" + path;
  const hit = cacheGet(key);

  if (hit) {
    return hit;
  }

  return coalesce(assetFlights, key, async () => {
    const meta = manifest.metadata.get(path);
    if (!meta) {
      throw new Error("Asset metadata unavailable");
    }
    const grant = await readGrant(
      env,
      "version/" + version.id,
      "/versions/" + encodeURIComponent(version.id) + "/assets/credentials",
      manifest.storage,
    );
    const response = await signedRead(grant, path);

    if (!response.ok) {
      throw new Error("asset download failed (" + response.status + ")");
    }

    const value = await readVerifiedAsset(response, meta, "asset mismatch");
    cachePut(env, key, value);

    return value;
  });
}

async function staticAssetResponse(env, version, request, manifest, binding = false, hit) {
  hit ??= assetDecision(request, manifest.config, manifest.index, manifest.rules, binding);

  if (hit.redirect !== undefined) {
    return new Response(null, { status: hit.status || 307, headers: { location: hit.redirect } });
  }

  if (hit.file) {
    const value = await assetBytes(env, version, manifest.index.get(hit.file), manifest);

    return applyHeaders(
      assetResponse(request, hit.file, value, hit.status),
      request,
      manifest.rules,
    );
  }

  if (hit.status) {
    return new Response(null, { status: hit.status });
  }

  return null;
}

async function boundAssetResponse(env, version, request) {
  const manifest = await assetManifest(env, version);

  if (!manifest.config) {
    return json({ error: "assets unavailable" }, 404);
  }

  return (
    (await staticAssetResponse(env, version, request, manifest, true)) ||
    json({ error: "asset not found" }, 404)
  );
}

export class VersionAssets extends WorkerEntrypoint {
  async fetch(request) {
    const versionId = this.ctx?.props?.version_id;

    if (typeof versionId !== "string" || versionId === "") {
      return json({ error: "asset binding unavailable" }, 404);
    }

    const epoch = this.ctx.props.config_epoch;
    if (epoch !== undefined) {
      requireConfigView(epoch);
    }
    const response = await boundAssetResponse(this.env, { id: versionId }, request);
    if (epoch !== undefined) {
      requireConfigView(epoch);
    }
    return response;
  }
}
const bindingName = /^[A-Za-z_][A-Za-z0-9_]{0,63}$/;
const reservedBindings = new Set([
  "CONFIG_PROTOCOL",
  "POOL_COORDINATOR",
  "POOL_SLOT",
  "PLATFORM",
  "LOADER",
  "RUNTIME_TOKEN",
  "RUNTIME_POOL",
  "MANAGEMENT_TOKEN",
  "CONFIG_BASE",
  "CONFIG_STORAGE_STS",
  "POD_NAME",
  "POD_UID",
  "ASSETS_CACHE_MAX",
  "STORAGE_ACCESS_KEY",
  "STORAGE_SECRET_KEY",
  "STORAGE_REGION",
  "STATIC_DOMAINS",
]);
const magicBindings = new Set(["__proto__", "prototype", "constructor"]);

function workerKey(version, mode) {
  return `${version.organization_id}/${version.worker_id}/${version.environment}/${version.id}/${mode}/workerd-20261116-krun2/workerd-bundle-v2`;
}

function recordWorkerRequest(version, ctx, manifest) {
  const now = Date.now();
  let entry = servingWorkers.get(version.id);
  if (!entry) {
    const suffix = crypto.randomUUID().replaceAll("-", "");
    entry = {
      version: version.id,
      metricVersion: {
        id: version.id,
        organization_id: version.organization_id,
        worker_id: version.worker_id,
        environment: version.environment,
      },
      key: `${workerKey(version, "serving")}/${++nextWorkerInstance}`,
      retirementEntrypoint: "KrunRetirement" + suffix,
      retirementToken: crypto.randomUUID(),
      observeCompletion: Boolean(ctx?.exports?.IsolateActivity),
      forwarding: 0,
      inFlight: 0,
      sourceFailed: false,
      minute: 0,
      calls: 0,
      lastAccessedAt: now,
      retryAt: 0,
      retirementAllowed: null,
      retirementInspectionRetryAt: 0,
      retirementPending: false,
      retirementProbe: false,
      retirementError: "",
    };
    servingWorkers.set(version.id, entry);
    loadedWorkers.set(entry.key, entry);
  }

  entry.assetManifest = manifest;
  const minute = Math.floor(now / 60_000);
  if (entry.minute !== minute) {
    entry.minute = minute;
    entry.calls = 0;
  }
  entry.calls++;
  entry.forwarding++;
  entry.lastAccessedAt = now;

  return entry;
}

function extractTailHost(onset) {
  const rawUrl = onset?.event?.info?.request?.url ?? onset?.event?.request?.url;
  if (typeof rawUrl !== "string" || !rawUrl) return "";
  try {
    return new URL(rawUrl).hostname.toLowerCase();
  } catch {
    return "";
  }
}

function reportHeavyCpu(env, ctx, host, cpuTime) {
  if (!host || !Number.isFinite(cpuTime) || !env?.POOL_COORDINATOR || !env?.MANAGEMENT_TOKEN) {
    return;
  }
  const threshold = Number(env.POOL_AUTO_COMPUTE_CPU_MS ?? 50);
  if (!Number.isFinite(threshold) || threshold <= 0 || cpuTime < threshold) {
    return;
  }
  const send = env.POOL_COORDINATOR.fetch("http://pool-coordinator/cpu-report", {
    method: "POST",
    headers: {
      authorization: `Bearer ${env.MANAGEMENT_TOKEN}`,
      "x-krun-host": host,
      "x-krun-cpu-ms": String(cpuTime),
    },
    signal: AbortSignal.timeout(500),
  }).catch(() => {});
  if (typeof ctx?.waitUntil === "function") {
    ctx.waitUntil(send);
  }
}

// The queue holds plain data. Each drain uses the Tail invocation's own I/O context.
const pendingWorkerLogs = [];
let sendingWorkerLogs = false;
let workerLogCooldownUntil = 0;
let droppedLogRecords = 0;

function logRecordCount(trace) {
  return trace.logs.length + trace.exceptions.length;
}

function importantWorkerLogs(trace) {
  return trace.exceptions.length > 0 || trace.logs.some((log) => log.level === "error");
}

function enqueueWorkerLogs(env, ctx, trace) {
  if (Date.now() < workerLogCooldownUntil) {
    droppedLogRecords += logRecordCount(trace);
    return;
  }
  if (pendingWorkerLogs.length >= 32) {
    const index = importantWorkerLogs(trace)
      ? pendingWorkerLogs.findIndex((item) => !importantWorkerLogs(item))
      : -1;
    if (index === -1) {
      droppedLogRecords += logRecordCount(trace);
      return;
    }
    droppedLogRecords += logRecordCount(pendingWorkerLogs.splice(index, 1)[0]);
  }
  pendingWorkerLogs.push(trace);
  if (!sendingWorkerLogs) ctx.waitUntil(sendWorkerLogs(env));
}

// The exporter only uses strings, a severity enum and the event timestamp from
// opentelemetry.proto.logs.v1. Keep internal routing data outside the body.
const otlpEncoder = new TextEncoder();
const otlpSeverity = { debug: 5, log: 9, info: 9, warn: 13, error: 17 };

function protoVarint(value) {
  const bytes = [];
  while (value >= 128) {
    bytes.push((value & 127) | 128);
    value >>>= 7;
  }
  bytes.push(value);
  return Uint8Array.from(bytes);
}

function protoJoin(parts) {
  const encoded = new Uint8Array(parts.reduce((size, part) => size + part.length, 0));
  let offset = 0;
  for (const part of parts) {
    encoded.set(part, offset);
    offset += part.length;
  }
  return encoded;
}

function protoBytes(field, value) {
  const bytes = typeof value === "string" ? otlpEncoder.encode(value) : value;
  return protoJoin([protoVarint(field * 8 + 2), protoVarint(bytes.length), bytes]);
}

function otlpAttributes(field, attributes) {
  return Object.entries(attributes)
    .filter(([, value]) => value !== undefined)
    .map(([key, value]) =>
      protoBytes(field, protoJoin([protoBytes(1, key), protoBytes(2, protoBytes(1, value))])),
    );
}

function otlpLogRecord(timestamp, level, message, attributes) {
  const time = new Uint8Array(9);
  time[0] = 9; // LogRecord.time_unix_nano is fixed64 (field 1, wire type 1).
  new DataView(time.buffer).setBigUint64(1, BigInt(timestamp) * 1_000_000n, true);
  return protoBytes(
    2, // ScopeLogs.log_records
    protoJoin([
      time,
      Uint8Array.of(16, otlpSeverity[level] ?? 0), // LogRecord.severity_number
      protoBytes(3, level),
      protoBytes(5, protoBytes(1, message)), // LogRecord.body string_value
      ...otlpAttributes(6, attributes),
    ]),
  );
}

function encodeWorkerOTLP(batch) {
  return protoJoin(
    batch.map((trace) => {
      const resource = protoBytes(
        1,
        protoJoin(
          otlpAttributes(1, {
            "service.name": trace.scriptName,
            component: "worker-business",
            organization: trace.organizationId,
            worker: trace.scriptName,
            environment: trace.environment,
            version: trace.scriptVersion.id,
          }),
        ),
      );
      const request = {
        invocation_outcome: trace.outcome,
        request_url: trace.event.request.url,
        request_method: trace.event.request.method,
      };
      const consoleRecords = trace.logs.map((log) => {
        const message = log.message
          .map((value) => (typeof value === "string" ? value : JSON.stringify(value)))
          .join(" ");
        return otlpLogRecord(log.timestamp, log.level, message, {
          ...request,
          kind: "console",
          level: log.level,
        });
      });
      const exceptionRecords = trace.exceptions.map((error) =>
        otlpLogRecord(error.timestamp, "error", error.message, {
          ...request,
          kind: "exception",
          level: "error",
          exception_name: error.name,
          stack: error.stack,
        }),
      );
      const scope = protoBytes(1, protoBytes(1, "krun.worker.runtime"));
      const scopeLogs = protoBytes(2, protoJoin([scope, ...consoleRecords, ...exceptionRecords]));
      return protoBytes(1, protoJoin([resource, scopeLogs]));
    }),
  );
}

async function sendWorkerLogs(env) {
  sendingWorkerLogs = true;
  const otlp = env.LOG_OTLP;
  try {
    while (pendingWorkerLogs.length) {
      const batch = pendingWorkerLogs.splice(0, 8);
      try {
        const response = await (otlp || env.LOG_RECEIVER).fetch(
          otlp ? "http://logs/insert/opentelemetry/v1/logs" : "http://logs/events",
          {
            method: "POST",
            headers: otlp
              ? {
                  "content-type": "application/x-protobuf",
                  "VL-Stream-Fields": "component,organization,worker",
                }
              : {
                  authorization: `Bearer ${env.LOG_INGEST_TOKEN}`,
                  "content-type": "application/json",
                },
            body: otlp ? encodeWorkerOTLP(batch) : JSON.stringify(batch),
            signal: AbortSignal.timeout(otlp ? 1500 : 250),
          },
        );
        await response.body?.cancel();
        if (!response.ok) throw new Error("log destination rejected batch");
      } catch {
        for (const trace of [...batch, ...pendingWorkerLogs]) {
          droppedLogRecords += logRecordCount(trace);
        }
        pendingWorkerLogs.length = 0;
        workerLogCooldownUntil = Date.now() + 200;
        return;
      }
    }
  } finally {
    sendingWorkerLogs = false;
  }
}

function workerLogTrace(env, onset, version) {
  const info = onset.event.info;
  if (info?.type !== "fetch" || !(env.LOG_OTLP || (env.LOG_RECEIVER && env.LOG_INGEST_TOKEN))) {
    return null;
  }
  if (!URL.canParse(info.url)) return null;
  // Keep request headers, credentials and query strings out of both log sinks.
  const url = new URL(info.url);
  return {
    organizationId: version.organization_id,
    environment: version.environment,
    scriptName: version.worker_id,
    scriptVersion: { id: version.id },
    eventTimestamp: new Date(onset.timestamp).getTime(),
    event: { request: { method: info.method, url: url.origin + url.pathname } },
    logs: [],
    exceptions: [],
  };
}

function captureWorkerLog(trace, event, timestamp) {
  if (event.type === "log") {
    if (trace.logs.length === 16) {
      const index =
        event.level === "error" ? trace.logs.findIndex((log) => log.level !== "error") : -1;
      droppedLogRecords++;
      if (index === -1) return;
      trace.logs.splice(index, 1);
    }
    const message = event.message.slice(0, 8).map((value) => {
      try {
        const text = typeof value === "string" ? value : JSON.stringify(value);
        return text?.length > 512 ? text.slice(0, 512) : value;
      } catch {
        return "[unserializable console argument]";
      }
    });
    trace.logs.push({ level: event.level, message, timestamp: new Date(timestamp).getTime() });
  } else if (event.type === "exception") {
    if (trace.exceptions.length === 4) {
      droppedLogRecords++;
      return;
    }
    trace.exceptions.push({
      name: event.name.slice(0, 128),
      message: event.message.slice(0, 1024),
      stack: event.stack?.slice(0, 2048),
      timestamp: new Date(timestamp).getTime(),
    });
  }
}

// Track workerd invocations, including loopback entrypoints that can
// continue in waitUntil after their calling invocation has completed.
export class IsolateActivity extends WorkerEntrypoint {
  tailStream(onset) {
    const entry = loadedWorkers.get(this.ctx.props.key);
    if (!entry) {
      return;
    }

    if (onset.event.entrypoint === entry.retirementEntrypoint) {
      let abortRequested = false;
      return ({ event }) => {
        if (event.type === "log" && event.message?.[0] === RETIRE_MARKER) {
          abortRequested = true;
        }
        // Terminating the isolate emits an exception after the marker and
        // can end this stream before its final outcome event.
        if (event.type === "exception" && abortRequested) {
          loadedWorkers.delete(entry.key);
          const now = Date.now();
          console.log("krun isolate retired", {
            version_id: entry.version,
            calls_this_minute: entry.minute === Math.floor(now / 60_000) ? entry.calls : 0,
            idle_ms: now - entry.lastAccessedAt,
          });
        }
      };
    }

    const host = extractTailHost(onset);
    const trace = workerLogTrace(this.env, onset, entry.metricVersion);
    entry.inFlight++;
    let completed = false;
    return ({ event, timestamp }) => {
      if (completed) return;
      if (event.type === "outcome") {
        completed = true;
        entry.inFlight--;
        recordWorkerCpu(entry.metricVersion, event.cpuTime);
        reportHeavyCpu(this.env, this.ctx, host, event.cpuTime);
        if (trace && logRecordCount(trace)) {
          trace.outcome = event.outcome;
          enqueueWorkerLogs(this.env, this.ctx, trace);
        }
      } else if (trace) {
        captureWorkerLog(trace, event, timestamp);
      }
    };
  }
}

function canRetireWorker(entry, now) {
  return (
    entry.observeCompletion &&
    (entry.retirementAllowed || entry.sourceFailed) &&
    entry.forwarding === 0 &&
    entry.inFlight === 0 &&
    now - entry.lastAccessedAt >= RETIRE_IDLE_MS &&
    now >= entry.retryAt
  );
}

function retirementEntrypoint(stub, entry) {
  return stub.getEntrypoint(entry.retirementEntrypoint, {
    props: { token: entry.retirementToken },
  });
}

function inspectWorkerRetirement(ctx, stub, entry) {
  if (
    !entry.observeCompletion ||
    entry.retirementAllowed !== null ||
    typeof ctx?.waitUntil !== "function"
  ) {
    return;
  }

  const now = Date.now();
  if (now < entry.retirementInspectionRetryAt) {
    return;
  }

  // Inspect the serving stub in its own request context after the first fetch.
  // workerd omits Tail events for invocations of the named "test" entrypoint.
  entry.retirementInspectionRetryAt = now + RETIRE_CHECK_TIMEOUT_MS;
  ctx.waitUntil(
    (async () => {
      const check = await retirementEntrypoint(stub, entry).fetch("http://retirement/", {
        method: "HEAD",
        signal: AbortSignal.timeout(2_000),
      });
      if (check.status === 204 || check.status === 409) {
        entry.retirementAllowed = check.status === 204;
      } else {
        throw new Error("retirement preflight returned HTTP " + check.status);
      }
    })().catch((error) =>
      console.warn("krun isolate retirement preflight failed", entry.version, error.message),
    ),
  );
}

function scheduleWorkerRetirement(env, ctx) {
  const now = Date.now();
  if (
    !configAllowsRetirement() ||
    typeof ctx?.waitUntil !== "function" ||
    loadedWorkers.size === 0 ||
    now < nextRetirementCheck ||
    (retirementCheckStarted && now - retirementCheckStarted < RETIRE_CHECK_TIMEOUT_MS)
  ) {
    return;
  }

  nextRetirementCheck = now + RETIRE_CHECK_MS;
  // A canceled probe context can leave its JS finally unrun. The deadline
  // lets a later probe replace that sweep without reviving any old Loader key.
  retirementCheckStarted = now;
  ctx.waitUntil(
    retireIdleWorkers(env, ctx, now)
      .catch((error) => console.warn("krun isolate retirement check failed", error.message))
      .finally(() => {
        if (retirementCheckStarted === now) {
          retirementCheckStarted = 0;
        }
      }),
  );
}

function configAllowsRetirement() {
  // A retired isolate would need the control plane to reload its code and secrets.
  return configSyncHealthy && configFresh(performance.now());
}

async function retireIdleWorkers(env, ctx, startedAt) {
  const candidates = [];
  const scans = Math.min(loadedWorkers.size, RETIRE_SCAN_LIMIT);

  for (let i = 0; i < scans; i++) {
    const entry = loadedWorkers.values().next().value;
    loadedWorkers.delete(entry.key);
    loadedWorkers.set(entry.key, entry);
    if (canRetireWorker(entry, startedAt)) {
      candidates.push(entry);
    }
  }

  candidates.sort((a, b) => a.lastAccessedAt - b.lastAccessedAt);
  let attempts = 0;
  for (const entry of candidates) {
    if (
      !configAllowsRetirement() ||
      retirementCheckStarted !== startedAt ||
      attempts >= RETIRE_BATCH_LIMIT
    ) {
      break;
    }
    const now = Date.now();
    if (loadedWorkers.get(entry.key) !== entry || !canRetireWorker(entry, now)) {
      continue;
    }

    // Detach before awaiting retirement so new traffic uses a separate Loader key.
    if (servingWorkers.get(entry.version) === entry) {
      servingWorkers.delete(entry.version);
    }
    entry.assetManifest = null;
    if (entry.sourceFailed) {
      // The Loader rejected before it received code for this key.
      loadedWorkers.delete(entry.key);
      continue;
    }
    if (entry.retirementPending) {
      console.warn("krun isolate retirement unconfirmed", entry.version, entry.retirementError);
    }
    entry.retirementPending = true;
    entry.retryAt = now + 60_000;
    attempts++;
    try {
      // A key may have disappeared on its own. In that case, load only the
      // retirement entrypoint so the check never downloads or runs user code.
      const stub = env.LOADER.get(entry.key, () => {
        entry.retirementProbe = true;
        return {
          compatibilityDate: "2026-09-28",
          mainModule: RETIRE_MODULE,
          modules: { [RETIRE_MODULE]: { js: retirementSource(entry) } },
          allowExperimental: true,
          streamingTails: [ctx.exports.IsolateActivity({ props: { key: entry.key } })],
          globalOutbound: null,
        };
      });
      const response = await retirementEntrypoint(stub, entry).fetch("http://retirement/", {
        signal: AbortSignal.timeout(2_000),
      });
      entry.retirementError = "retirement returned HTTP " + response.status;
    } catch (error) {
      // abortIsolate terminates this invocation. Only its local tail can
      // distinguish a completed abort from a delivery failure.
      entry.retirementError = error.message;
    }
  }
}

function trackWorkerSource(env, ctx, entry, prepare) {
  if (!entry) {
    return prepare;
  }
  return async () => {
    const startedAt = performance.now();
    try {
      const code = await prepareWorkerSource(env, ctx, entry, prepare);
      observeDuration(bundleLoadDuration.success, (performance.now() - startedAt) / 1000);
      return code;
    } catch (error) {
      observeDuration(bundleLoadDuration.error, (performance.now() - startedAt) / 1000);
      entry.sourceFailed = true;
      entry.assetManifest = null;
      throw error;
    }
  };
}

export class VersionService extends WorkerEntrypoint {
  fetch(request) {
    return serviceCall(this.env, this.ctx.props, request);
  }
}

const coldRefusalHeader = "x-krun-lab-cold-miss";

class ColdLoadCapacityError extends Error {}

async function prepareWorkerSource(env, ctx, entry, prepare) {
  if (!entry || !env.POOL_SLOT || env.POOL_SLOT === "krun-unassigned-slot") {
    return prepare();
  }
  const headers = new Headers({
    authorization: `Bearer ${env.MANAGEMENT_TOKEN}`,
    "x-krun-workerd-slot": env.POOL_SLOT,
    "x-krun-workerd-tracked": String(loadedWorkers.size),
  });
  const reservation = await env.POOL_COORDINATOR.fetch("http://pool-coordinator/cold/reserve", {
    method: "POST",
    headers,
    signal: AbortSignal.timeout(1000),
  });
  if (!reservation.ok) {
    entry.coldCapacityDenied = true;
    if (servingWorkers.get(entry.version) === entry) {
      servingWorkers.delete(entry.version);
    }
    loadedWorkers.delete(entry.key);
    throw new Error("workerd cold load capacity unavailable");
  }
  headers.set("x-krun-cold-permit", await reservation.text());
  try {
    return await prepare();
  } finally {
    ctx.waitUntil(
      env.POOL_COORDINATOR.fetch("http://pool-coordinator/cold/release", {
        method: "POST",
        headers,
        signal: AbortSignal.timeout(1000),
      }).catch((error) => console.warn("workerd cold load permit release failed", error.message)),
    );
  }
}

async function worker(env, ctx, d, { artifact, validation, entry, epoch } = {}) {
  const validating = validation !== undefined;
  return env.LOADER.get(
    // Validation and serving must have distinct keys even on the same Pod.
    entry?.key ?? workerKey(d, "validation"),
    trackWorkerSource(env, ctx, entry, async () => {
      // Authorized storage metadata and a scoped read grant are delivered once;
      // both serving and validation sign their own direct S3 download.
      const a =
        artifact || (await platform(env, "/artifacts/" + encodeURIComponent(d.artifact_id)));
      const response = await signedRead(a.storage, a.object_key);

      if (!response.ok) {
        throw new Error("artifact download failed (" + response.status + ")");
      }

      const archive = new Uint8Array(await response.arrayBuffer());

      if (archive.length !== a.size || (await sha256(archive)) !== a.archive_sha256) {
        throw new Error("artifact archive mismatch");
      }

      const loaded = await loadArtifact(archive, d);
      const manifest = loaded.manifest;
      let secrets = {};

      if (d.secret_digest) {
        const payload = validating
          ? validation.secrets
          : await platform(env, "/versions/" + encodeURIComponent(d.id) + "/secrets");

        if (
          !payload ||
          payload.version_id !== d.id ||
          payload.secret_digest !== d.secret_digest ||
          !payload.values ||
          typeof payload.values !== "object"
        ) {
          throw new Error("secret binding mismatch");
        }

        secrets = payload.values;
      }

      // Object spread defines own data properties even for magic names such as
      // `__proto__`; the assets binding below uses defineProperty for the same reason.
      // A normal prototype is required because WorkerLoader structured-clones env.
      const childEnv = {
        ...(d.variables || {}),
        ...secrets,
        KRUN_ENVIRONMENT: d.environment,
        KRUN_WORKER_ID: d.worker_id,
        KRUN_VERSION_ID: d.id,
      };

      for (const binding of Object.keys(d.service_bindings || {})) {
        Object.defineProperty(childEnv, binding, {
          value: ctx.exports.VersionService({ props: { callerVersion: d.id, binding } }),
          enumerable: true,
        });
      }

      let mainModule = manifest.main_module;
      if (typeof env.CACHE_SOURCE === "string" && ctx?.exports?.VersionCache) {
        const reserved = [
          "__krun_cache_entry__.mjs",
          "__krun_cache__/cache.js",
          "__krun_cache__/prelude.js",
        ];
        if (reserved.some((name) => Object.hasOwn(loaded.modules, name))) {
          throw new Error("Reserved cache module name");
        }
        childEnv.KRUN_CACHE = ctx.exports.VersionCache({
          props: {
            namespace: JSON.stringify([
              d.organization_id,
              d.worker_id,
              d.environment,
              validating ? "validation/" + d.id : "serving",
            ]),
          },
        });
        loaded.modules["__krun_cache__/cache.js"] = { js: env.CACHE_SOURCE };
        loaded.modules["__krun_cache__/prelude.js"] = {
          js: `import {env} from 'cloudflare:workers';
import {createCacheStorage} from './cache.js';
Object.defineProperty(globalThis,'caches',{value:createCacheStorage(env.KRUN_CACHE),configurable:false,writable:false});`,
        };
        loaded.modules["__krun_cache_entry__.mjs"] = {
          js: `import './__krun_cache__/prelude.js'; export {default} from ${JSON.stringify("./" + mainModule)}; export * from ${JSON.stringify("./" + mainModule)};`,
        };
        mainModule = "__krun_cache_entry__.mjs";
      }
      if (Object.keys(d.r2_buckets || {}).length) {
        const targets = JSON.parse(env.OBJECT_STORES || "{}");
        for (const [name, binding] of Object.entries(d.r2_buckets)) {
          if (
            !bindingName.test(name) ||
            name.startsWith("KRUN_") ||
            reservedBindings.has(name) ||
            magicBindings.has(name) ||
            Object.hasOwn(childEnv, name) ||
            !ctx?.exports?.VersionStorage
          ) {
            throw new Error("Invalid R2 binding");
          }
          const target = targets[binding.store_id];
          if (!validating && (!target || !env[target.binding])) {
            throw new Error("R2 storage transport is unavailable");
          }
          childEnv[name] = {
            signer: ctx.exports.VersionStorage({
              props: {
                version_id: d.id,
                binding: name,
                bucket_id: binding.bucket_id,
                config_epoch: epoch,
                validation: validating,
              },
            }),
            transport: validating
              ? ctx.exports.StorageDisabled({ props: {} })
              : env[target.binding],
          };
        }
        const reserved = [
          "__krun_r2_entry__.mjs",
          "__krun_r2__/binding.js",
          "__krun_r2__/metadata.js",
          "__krun_r2__/xml.js",
          "__krun_r2__/prelude.js",
        ];
        if (reserved.some((name) => Object.hasOwn(loaded.modules, name))) {
          throw new Error("Reserved storage module name");
        }
        loaded.modules["__krun_r2__/binding.js"] = { js: env.R2_BINDING_SOURCE };
        loaded.modules["__krun_r2__/metadata.js"] = { js: env.R2_METADATA_SOURCE };
        loaded.modules["__krun_r2__/xml.js"] = { js: env.R2_XML_SOURCE };
        loaded.modules["__krun_r2__/prelude.js"] = {
          js: `import {env} from 'cloudflare:workers';
import {createR2Bucket,createStorageSigner} from './binding.js';
for(const name of ${JSON.stringify(Object.keys(d.r2_buckets))}) {
 const capability=env[name];
 Object.defineProperty(env,name,{value:createR2Bucket(createStorageSigner(capability.signer),capability.transport,{legacyListInclude:${JSON.stringify(manifest.compatibility_date < "2022-08-04" && !manifest.compatibility_flags.includes("r2_list_honor_include"))}}),enumerable:true});
}`,
        };
        loaded.modules["__krun_r2_entry__.mjs"] = {
          js: `import './__krun_r2__/prelude.js'; export {default} from ${JSON.stringify("./" + mainModule)}; export * from ${JSON.stringify("./" + mainModule)};`,
        };
        mainModule = "__krun_r2_entry__.mjs";
      }

      const hyperdrive = Object.keys(d.hyperdrive_bindings || {});
      if (hyperdrive.length) {
        if (!validating && !env.HYPERDRIVE_DIRECT_EGRESS) {
          throw new Error("Hyperdrive egress unavailable");
        }
        const connectionStrings = validating
          ? {}
          : await platform(env, "/versions/" + encodeURIComponent(d.id) + "/hyperdrive-direct");
        for (const name of hyperdrive) {
          if (
            !bindingName.test(name) ||
            name.startsWith("KRUN_") ||
            reservedBindings.has(name) ||
            magicBindings.has(name) ||
            Object.hasOwn(childEnv, name)
          ) {
            throw new Error("Hyperdrive binding name conflicts with environment");
          }
          const connectionString = validating
            ? "postgresql://krun:validation@invalid.example:5432/krun?sslmode=verify-full"
            : connectionStrings[name];
          if (
            typeof connectionString !== "string" ||
            !connectionString.startsWith("postgresql://")
          ) {
            throw new Error("Hyperdrive binding unavailable");
          }
          Object.defineProperty(childEnv, name, {
            value: { connectionString },
            enumerable: true,
          });
        }
      }

      if (d.version_metadata) {
        const name = d.version_metadata;

        if (
          !bindingName.test(name) ||
          name.startsWith("KRUN_") ||
          reservedBindings.has(name) ||
          magicBindings.has(name) ||
          Object.hasOwn(childEnv, name)
        ) {
          throw new Error("version metadata binding name conflicts with environment");
        }

        Object.defineProperty(childEnv, name, {
          value: { id: d.id, tag: d.tag || "", timestamp: d.created_at },
          enumerable: true,
          writable: false,
          configurable: false,
        });
      }

      const assetBinding = manifest.assets?.binding;

      if (assetBinding) {
        if (
          !bindingName.test(assetBinding) ||
          assetBinding.startsWith("KRUN_") ||
          reservedBindings.has(assetBinding) ||
          magicBindings.has(assetBinding) ||
          Object.hasOwn(childEnv, assetBinding)
        ) {
          throw new Error("asset binding name conflicts with environment");
        }

        if (!ctx?.exports?.VersionAssets) {
          throw new Error("asset binding factory unavailable");
        }

        Object.defineProperty(childEnv, assetBinding, {
          value: ctx.exports.VersionAssets({ props: { version_id: d.id, config_epoch: epoch } }),
          enumerable: true,
          writable: false,
          configurable: false,
        });
      }

      if (!validating) {
        requireConfigView(epoch);
        let suffix = 0;
        let retirementModule = RETIRE_MODULE;
        let wrapper = RETIRE_WRAPPER;
        while (
          Object.hasOwn(loaded.modules, retirementModule) ||
          Object.hasOwn(loaded.modules, wrapper)
        ) {
          suffix++;
          retirementModule = `__krun_retirement__${suffix}.mjs`;
          wrapper = `__krun_serving_entry__${suffix}.mjs`;
        }
        const main = JSON.stringify("./" + mainModule);
        loaded.modules[retirementModule] = { js: retirementSource(entry) };
        loaded.modules[wrapper] = {
          js: `
import { disableRetirement } from "./${retirementModule}";
import * as app from ${main};
if ("test" in app) {
  disableRetirement();
}
export {${entry.retirementEntrypoint}} from "./${retirementModule}";
export {default} from ${main};
export * from ${main};
`,
        };
        mainModule = wrapper;
      }

      if (entry?.observeCompletion && manifest.compatibility_flags.length) {
        // Streaming tails require allowExperimental. Validate the requested
        // flags first through workerd with experimental flags disabled.
        env.LOADER.load({
          compatibilityDate: manifest.compatibility_date,
          compatibilityFlags: manifest.compatibility_flags,
          mainModule: "compatibility.js",
          modules: { "compatibility.js": { js: "export default {};" } },
          globalOutbound: null,
        });
      }

      return {
        compatibilityDate: manifest.compatibility_date,
        compatibilityFlags: manifest.compatibility_flags,
        mainModule,
        modules: loaded.modules,
        env: childEnv,
        allowExperimental: entry?.observeCompletion,
        streamingTails: entry?.observeCompletion
          ? [ctx.exports.IsolateActivity({ props: { key: entry.key } })]
          : undefined,
        globalOutbound: validating
          ? null
          : hyperdrive.length
            ? env.HYPERDRIVE_DIRECT_EGRESS
            : (env.PUBLIC_EGRESS ?? null),
      };
    }),
  );
}

async function validate(env, ctx, d, artifact, secrets) {
  const stub = await worker(env, ctx, d, { artifact, validation: { secrets } });
  await stub.getEntrypoint("KrunValidation").ping();
}

async function staticDomainResponse(env, request, prefix, epoch) {
  const path = normalizePath(new URL(request.url).pathname);
  const parts = (path || "").slice(1).split("/");
  const [organization, service, digest] = parts;
  const name = parts.slice(3).join("/");

  if (
    !path ||
    parts.length < 4 ||
    !organization ||
    !service ||
    !/^[0-9a-f]{64}$/.test(digest) ||
    !safeModuleName(name, 240, "assets/")
  ) {
    return json({ error: "invalid static asset path" }, 403);
  }

  if (request.method !== "GET" && request.method !== "HEAD") {
    return new Response(null, { status: 405 });
  }

  const key = epoch + "/static/" + prefix + path;
  let value = cacheGet(key);

  if (!value) {
    value = await coalesce(assetFlights, key, async () => {
      const current = cacheGet(key);

      if (current) {
        return current;
      }

      const resource = [organization, service, digest].map(encodeURIComponent).join("/");
      const grant = await readGrant(
        env,
        "static/" + prefix + "/" + resource,
        "/static-assets/" + prefix + "/" + resource + "/credentials",
      ).catch((error) => {
        if (error.status === 404) {
          return null;
        }
        throw error;
      });
      if (!grant) {
        return { missing: true };
      }
      const response = await signedRead(grant, name);
      if (response.status === 404) {
        return { missing: true };
      }
      if (!response.ok) {
        throw new Error("static asset download " + response.status);
      }
      const hash = response.headers.get("x-amz-meta-krun-sha256");
      const size = Number(response.headers.get("content-length"));
      if (
        !/^[0-9a-f]{64}$/.test(hash || "") ||
        !response.headers.has("content-length") ||
        !Number.isSafeInteger(size) ||
        size < 0 ||
        size > 5 * 1024 * 1024
      ) {
        throw new Error("static asset metadata mismatch");
      }
      const meta = {
        size_bytes: size,
        sha256: hash,
        content_type: response.headers.get("content-type") || "application/octet-stream",
      };

      const loaded = await readVerifiedAsset(response, meta, "static asset integrity mismatch");
      cachePut(env, key, loaded);

      return loaded;
    });
  }

  if (value.missing) {
    return json({ error: "static asset not found" }, 404);
  }

  const response = assetResponse(request, name, value);
  response.headers.set("access-control-allow-origin", "*");
  return response;
}

const krunVersionKey = "krun-workers-version-key";
const cloudflareVersionKey = "cloudflare-workers-version-key";
const versionOverrides = "cloudflare-workers-version-overrides";
const verifyAuthorization = "krun-workers-verify-authorization";
const totalVersionWeight = 100000;

function overrideVersion(header, script) {
  if (header === null) {
    return null;
  }
  if (!header || header.length > 4096) return undefined;
  // Overrides are a structured dictionary with quoted version IDs.
  const entry = /\s*([a-z*][a-z0-9_.*-]*)\s*=\s*"((?:[ !#-\[\]-~]|\\["\\])*)"\s*/gy;
  const versions = new Map();
  let position = 0;
  while (position < header.length) {
    entry.lastIndex = position;
    const match = entry.exec(header);
    if (!match || versions.has(match[1])) {
      return undefined;
    }
    versions.set(match[1], match[2].replace(/\\(["\\])/g, "$1"));
    position = entry.lastIndex;
    if (position === header.length) {
      return versions.get(script) ?? null;
    }
    if (header[position++] !== ",") {
      return undefined;
    }
  }
  return undefined;
}

function requestVersionKey(request) {
  return request.headers.get(krunVersionKey) ?? request.headers.get(cloudflareVersionKey);
}

async function selectedVersionID(route, request, override) {
  if (override !== null && (override === route.version || override === route.candidate_version)) {
    return override;
  }
  const weight = route.candidate_weight || 0;
  if (!route.candidate_version || weight === 0) {
    return route.version;
  }
  if (weight === totalVersionWeight) {
    return route.candidate_version;
  }

  const key = requestVersionKey(request);
  let bucket;
  if (key) {
    const identity = route.worker_id || route.host;
    const digest = await sha256(
      JSON.stringify([identity, route.environment, route.version, route.candidate_version, key]),
    );
    bucket = Math.floor((parseInt(digest.slice(0, 8), 16) * totalVersionWeight) / 2 ** 32);
  } else {
    bucket = Math.floor(Math.random() * totalVersionWeight);
  }
  return bucket < weight ? route.candidate_version : route.version;
}

function withoutSharedCache(response) {
  response.headers.set("cache-control", "private, no-store");
  response.headers.delete("cdn-cache-control");
  response.headers.delete("cloudflare-cdn-cache-control");
  response.headers.delete("surrogate-control");
  response.headers.delete("expires");
  return response;
}

function requiresPrivateResponse(request) {
  return (
    request.headers.has("authorization") ||
    request.headers.has("cookie") ||
    request.headers.has(versionOverrides) ||
    request.headers.has(verifyAuthorization)
  );
}

function responseCache(version, epoch, request, headers, route, privateResponse) {
  if (
    route.public !== true ||
    privateResponse ||
    request.method !== "GET" ||
    request.headers.has("upgrade") ||
    request.headers.has("range") ||
    /(?:^|,)\s*(?:no-store|no-cache|max-age\s*=\s*0)(?:\s*[,=]|\s*$)/i.test(
      request.headers.get("cache-control") || "",
    ) ||
    /\bno-cache\b/i.test(request.headers.get("pragma") || "")
  ) {
    return null;
  }
  const namespace = JSON.stringify([
    "ingress-response",
    epoch,
    version.organization_id,
    version.worker_id,
    version.environment,
    version.id,
  ]);
  if ([...headers].length > 100) {
    return null;
  }
  return {
    cache: createCacheStorage({
      fetch(url, init) {
        return cacheRequest(namespace, new Request(url, { ...init, duplex: "half" }));
      },
    }).default,
    key: new Request(request.url, { headers }),
  };
}

function canStoreResponse(response, asset, immutable) {
  const control = response.headers.get("cache-control") || "";
  const sharedAge = /(?:^|,)\s*s-maxage\s*=\s*"?[1-9]\d*"?(?=\s*(?:,|$))/i.test(control);
  const publicAge =
    /(?:^|,)\s*public\s*(?=,|$)/i.test(control) &&
    /(?:^|,)\s*max-age\s*=\s*"?[1-9]\d*"?(?=\s*(?:,|$))/i.test(control);

  return (
    response.status === 200 &&
    !response.headers.has("set-cookie") &&
    !response.headers.has("www-authenticate") &&
    !/(?:^|,)\s*(?:no-store|no-cache|private)(?=\s*[,=]|\s*$)/i.test(control) &&
    (!asset || immutable) &&
    (sharedAge || publicAge)
  );
}

function historicalVersionIDs(route, selected, now) {
  const ids = new Set();
  const weight = route.candidate_weight || 0;
  if (route.candidate_version && weight > 0) {
    ids.add(route.candidate_version);
  }
  if (weight < totalVersionWeight && route.version) {
    ids.add(route.version);
  }
  for (const version of route.retained_versions || []) {
    if (Date.parse(version.expires_at) > now) {
      ids.add(version.version_id);
    }
  }
  ids.delete(selected);
  return ids;
}

async function readHistoricalAsset(env, request, url, versions, descriptors) {
  const matches = [];
  const normalized = normalizePath(url.pathname);
  for (const id of versions) {
    const version = descriptors.get(id);
    if (!version) {
      continue;
    }
    const manifest = await assetManifest(env, version);
    const base = (manifest.config?.base_path || "").replace(/\/$/, "");
    if (base && !normalized.startsWith(base + "/")) {
      continue;
    }
    const file = manifest.index.get(normalized.slice(base.length));
    if (file) {
      matches.push({ version, manifest, file, digest: manifest.metadata.get(file)?.sha256 });
    }
  }
  if (!matches.length || matches.some((hit) => hit.digest !== matches[0].digest)) {
    return null;
  }
  const { version, manifest, file } = matches[0];
  const value = await assetBytes(env, version, file, manifest);
  const response = applyHeaders(assetResponse(request, "/" + file, value), request, manifest.rules);
  withoutSharedCache(response).headers.set("cache-control", "private, max-age=0, must-revalidate");
  response.headers.set("x-krun-asset-version", version.id);
  return response;
}

async function historicalAssetResponse(env, route, selected, request, url, epoch, descriptors) {
  const now = Date.now();
  const local = historicalVersionIDs(route, selected.id, now);
  const response = await readHistoricalAsset(env, request, url, local, descriptors);
  if (response || !route.worker_id || !route.environment || route.expires_at) {
    return response;
  }

  // Another Pod may already serve the new HTML. Resolve only hashed asset
  // misses against the current route without changing this request's selection.
  const latest = await platform(env, "/config/routes/" + encodeURIComponent(route.host));
  requireConfigView(epoch);
  if (
    latest.config_epoch !== epoch ||
    latest.pool !== (env.RUNTIME_POOL || "default") ||
    !Number.isSafeInteger(latest.config_revision) ||
    latest.config_revision < view.revision
  ) {
    return null;
  }
  const matching =
    (route.match ? latest.managed_routes : latest.routes)?.filter(
      (item) => item.host === route.host,
    ) || [];
  const updated = route.match
    ? matchManagedPath(matching, url)
    : matching.find((item) => !item.match);
  if (
    !updated?.enabled ||
    updated.worker_id !== route.worker_id ||
    updated.environment !== route.environment
  ) {
    return null;
  }
  const ids = historicalVersionIDs(updated, selected.id, Date.now());
  for (const id of local) {
    ids.delete(id);
  }
  const updatedDescriptors = routeVersionDescriptors(updated, (id) => latest.versions?.[id]);
  return readHistoricalAsset(env, request, url, ids, updatedDescriptors);
}

async function serveWorkerRequest(
  env,
  ctx,
  request,
  route,
  epoch,
  { directVersion, internalCall = false } = {},
) {
  const url = new URL(request.url);
  let descriptors = routeDescriptors.get(route);
  const override = internalCall
    ? null
    : overrideVersion(request.headers.get(versionOverrides), route.script_name);
  const verification = request.headers.get(verifyAuthorization);
  if (request.headers.has(versionOverrides) && override === undefined) {
    return withoutSharedCache(json({ error: "invalid version override" }, 400));
  }
  if (override !== null) {
    const credential = verification ?? request.headers.get("authorization");
    if (!credential || route.match) {
      return withoutSharedCache(json({ error: "version override denied" }, 403));
    }
    const result = await platformResponse(env, "/version-overrides/authorize", {
      method: "POST",
      body: JSON.stringify({ host: route.host, credential, version: override }),
    });
    const decision = result.ok ? await result.json() : null;
    if (!result.ok || decision?.allowed !== true) {
      const status = result.status >= 500 ? 503 : 403;
      return withoutSharedCache(json({ error: "version override unavailable" }, status));
    }
    requireConfigView(epoch);
    if (decision.route) {
      if (
        decision.config_epoch !== epoch ||
        decision.route.host !== route.host ||
        decision.route.worker_id !== route.worker_id
      ) {
        return withoutSharedCache(json({ error: "version override unavailable" }, 503));
      }
      route = decision.route;
      descriptors = routeVersionDescriptors(route, (id) => decision.versions?.[id]);
    }
    if (override !== route.version && override !== route.candidate_version) {
      return withoutSharedCache(json({ error: "version override unavailable" }, 404));
    }
  }

  const versionID = directVersion?.id || (await selectedVersionID(route, request, override));
  requireConfigView(epoch);
  const d = directVersion || descriptors?.get(versionID);

  if (!d) {
    return json({ error: "environment not published" }, 503);
  }

  const headers = new Headers(request.headers);
  for (const name of [
    "x-krun-version",
    "x-krun-scope",
    "x-forwarded-host",
    "x-internal",
    "x-krun-route",
    "x-krun-config-handle",
    krunVersionKey,
    cloudflareVersionKey,
    versionOverrides,
    verifyAuthorization,
  ]) {
    headers.delete(name);
  }
  if (override !== null && verification === null) {
    headers.delete("authorization");
  }
  const versionKey = requestVersionKey(request);
  if (versionKey) {
    headers.set(cloudflareVersionKey, versionKey);
  }

  const privateResponse = internalCall || requiresPrivateResponse(request);
  const shared = responseCache(d, epoch, request, headers, route, privateResponse);
  if (shared) {
    const cached = await shared.cache.match(shared.key).catch(() => undefined);
    requireConfigView(epoch);
    if (cached) {
      cached.headers.delete(coldRefusalHeader);
      cached.headers.set("x-krun-version", d.id);
      cached.headers.set("x-krun-pod", env.POD_UID);
      return cached;
    }
  }

  const manifest = await assetManifest(env, d);
  requireConfigView(epoch);
  const forward = async () => {
    requireConfigView(epoch);
    const forwarded = new Request(request, { headers, signal: request.signal });
    const entry = recordWorkerRequest(d, ctx, manifest);
    let finished = false;
    const finish = () => {
      if (!finished) {
        finished = true;
        entry.forwarding--;
      }
    };
    request.signal.addEventListener("abort", finish, { once: true });
    const startedAt = performance.now();
    let stub;
    let statusClass = "5xx";
    try {
      stub = await worker(env, ctx, d, { entry, epoch });
      requireConfigView(epoch);
      const response = await stub.getEntrypoint().fetch(forwarded);
      const responseClass = `${Math.floor(response.status / 100)}xx`;
      statusClass = Object.hasOwn(requestsByStatusClass, responseClass) ? responseClass : "other";
      return response;
    } catch (error) {
      if (entry.coldCapacityDenied) {
        throw new ColdLoadCapacityError("workerd cold load capacity unavailable");
      }
      throw error;
    } finally {
      recordRequestMetrics(d, statusClass, startedAt);
      request.signal.removeEventListener("abort", finish);
      finish();
      if (stub) {
        inspectWorkerRetirement(ctx, stub, entry);
      }
    }
  };
  const path = normalizePath(url.pathname);
  const staticRequest = request.method === "GET" || request.method === "HEAD";
  const immutable = staticRequest && immutableAssetName(path || "");
  let response;
  let asset = false;
  const hit = manifest.config
    ? assetDecision(request, manifest.config, manifest.index, manifest.rules)
    : {};
  const fallback = !hit.file || hit.fallback === true;
  if (
    !hit.redirect &&
    fallback &&
    !internalCall &&
    immutable &&
    !request.headers.has(versionOverrides) &&
    !workerFirst(path, manifest.config?.run_worker_first)
  ) {
    response = await historicalAssetResponse(env, route, d, request, url, epoch, descriptors);
    asset = Boolean(response);
  }
  if (!response && manifest.config) {
    response = await staticAssetResponse(env, d, request, manifest, false, hit);
    asset = Boolean(response);
  }
  if (!response) {
    response = await forward();
  }
  requireConfigView(epoch);

  const out = Object.keys(d.r2_buckets || {}).length
    ? storageResponse(request, response)
    : new Response(response.body, response);
  if (
    privateResponse ||
    out.headers.has("set-cookie") ||
    (asset && route.candidate_version && (!immutable || hit.fallback))
  ) {
    withoutSharedCache(out);
  }

  out.headers.delete(coldRefusalHeader);
  if (shared && canStoreResponse(out, asset, immutable && !hit.fallback)) {
    const write = shared.cache.put(shared.key, out.clone()).catch(() => {});
    if (typeof ctx?.waitUntil === "function") {
      ctx.waitUntil(write);
    } else {
      await write;
    }
  }
  out.headers.set("x-krun-version", d.id);
  out.headers.set("x-krun-pod", env.POD_UID);

  return out;
}

export class Private extends WorkerEntrypoint {
  async fetch(request) {
    try {
      const url = new URL(request.url);
      const staticDomains = JSON.parse(this.env.STATIC_DOMAINS || "{}");

      ensureStarted(this.env, this.ctx);
      await ensureBootstrap(this.env);
      requireConfigView();
      let epoch = view.epoch;
      if (Object.hasOwn(staticDomains, url.hostname)) {
        const response = await staticDomainResponse(
          this.env,
          request,
          staticDomains[url.hostname],
          epoch,
        );
        requireConfigView(epoch);
        return response;
      }

      const route = await resolveRoute(this.env, url.hostname.toLowerCase(), url, request);
      if (resourceProtocol(this.env)) epoch = view.epoch;
      requireConfigView(epoch);

      if (route?.invalidPath) {
        return json({ error: "invalid path" }, 400);
      }
      const gatewayRoute = request.headers.get("x-krun-route");
      if (
        !route ||
        (gatewayRoute && gatewayRoute !== route.worker_id + ":" + route.match + ":" + route.path)
      ) {
        return json({ error: "unknown route" }, 404);
      }

      if (route.expires_at && Date.parse(route.expires_at) <= Date.now()) {
        return json({ error: "deployment expired" }, 410);
      }

      if (!route.enabled) {
        return json({ error: "environment disabled" }, 410);
      }

      return await serveWorkerRequest(this.env, this.ctx, request, route, epoch);
    } catch (e) {
      console.error("runtime request failed", e.message);

      const response = json({ error: "runtime unavailable" }, 503);
      if (e instanceof ColdLoadCapacityError) {
        response.headers.set(coldRefusalHeader, "1");
      }
      return request.headers.has(versionOverrides) || request.headers.has(verifyAuthorization)
        ? withoutSharedCache(response)
        : response;
    }
  }
}
export class Management extends WorkerEntrypoint {
  async fetch(request) {
    // The readiness probe starts the follow loop, so an idle Pod still converges
    // and acks new config revisions even when it receives no business traffic.
    const validatorOnly = this.env.VALIDATOR_ONLY === "true";

    if (!validatorOnly) {
      ensureStarted(this.env, this.ctx);
    }

    const path = new URL(request.url).pathname;

    if (
      path !== "/ready" &&
      request.headers.get("authorization") !== `Bearer ${this.env.MANAGEMENT_TOKEN}`
    ) {
      return json({ error: "denied" }, 403);
    }

    try {
      if (path === "/config-probe") {
        if (validatorOnly || !resourceProtocol(this.env))
          return json({ error: "unsupported protocol" }, 409);
        const input = await request.json();
        if (typeof input.host !== "string" || input.host.length > 253)
          return json({ error: "invalid host" }, 400);
        await ensureBootstrap(this.env);
        const route = await resolveRoute(
          this.env,
          input.host,
          new URL("http://" + input.host + (input.path || "/")),
        );
        const epoch = view.epoch;
        requireConfigView(epoch);
        if (
          !route?.enabled ||
          route.worker_id !== input.worker_id ||
          route.environment !== input.environment ||
          !Number.isSafeInteger(route.config_generation) ||
          route.config_generation < input.generation
        ) {
          return json({ error: "configuration pending" }, 409);
        }
        const descriptor = routeDescriptors.get(route)?.get(input.version_id);
        if (!descriptor) return json({ error: "version pending" }, 409);
        const manifest = await assetManifest(this.env, descriptor);
        const entry = recordWorkerRequest(descriptor, this.ctx, manifest);
        try {
          const stub = await worker(this.env, this.ctx, descriptor, { entry, epoch });
          const prepared = await retirementEntrypoint(stub, entry).fetch("http://retirement/", {
            method: "HEAD",
            signal: AbortSignal.timeout(2000),
          });
          if (prepared.status !== 204 && prepared.status !== 409) {
            throw new Error("serving preparation probe failed");
          }
          requireConfigView(epoch);
        } finally {
          entry.forwarding--;
        }
        return json({
          pod_uid: this.env.POD_UID,
          pool: this.env.RUNTIME_POOL || "default",
          config_epoch: epoch,
          config_protocol: 2,
          target_generation: route.config_generation,
          version_id: descriptor.id,
        });
      }
      if (path === "/service-invoke") {
        if (validatorOnly) {
          return json({ error: "denied" }, 403);
        }
        const host = request.headers.get("x-krun-service-host");
        if (!host || host.length > 253) {
          return json({ error: "invalid service host" }, 400);
        }
        await ensureBootstrap(this.env);
        requireConfigView();
        let epoch = view.epoch;
        const route = await resolveRoute(this.env, host);
        if (resourceProtocol(this.env)) epoch = view.epoch;
        requireConfigView(epoch);
        if (!route?.enabled || (route.expires_at && Date.parse(route.expires_at) <= Date.now())) {
          return json({ error: "service target unavailable" }, 404);
        }

        const fixed = request.headers.get("x-krun-service-version");
        let directVersion;
        if (fixed) {
          const local = routeDescriptors.get(route)?.get(fixed);
          directVersion =
            local ||
            (await platform(this.env, "/service-descriptor/" + encodeURIComponent(fixed))).version;
          requireConfigView(epoch);
          if (
            !directVersion ||
            directVersion.id !== fixed ||
            directVersion.worker_id !== route.worker_id ||
            directVersion.environment !== route.environment
          ) {
            return json({ error: "service version unavailable" }, 404);
          }
        }
        const forwarded = serviceRequest(request);
        return await serveWorkerRequest(this.env, this.ctx, forwarded, route, epoch, {
          directVersion,
          internalCall: true,
        });
      }

      if (path === "/validate") {
        const input = await request.json();

        if (!input.version || !input.artifact) {
          return json({ error: "version and artifact required" }, 400);
        }

        // The controller supplies the immutable descriptor and a scoped read
        // grant; cold-load and run the KrunValidation RPC on this member.
        await validate(this.env, this.ctx, input.version, input.artifact, input.secrets);

        return json({
          pod_uid: this.env.POD_UID,
          version_id: input.version.id,
          archive_sha256: input.version.archive_sha256,
        });
      }

      if (path !== "/ready") {
        return json({ error: "not found" }, 404);
      }

      if (validatorOnly) {
        return json({
          status: "ready",
          role: "validator",
          validation_protocol: 1,
          hyperdrive_protocol: 2,
          pod_uid: this.env.POD_UID,
          pool: this.env.RUNTIME_POOL || "default",
        });
      }

      // Readiness means the config view is loaded; versions are lazy-loaded on
      // first request so Pod start does not scale with the number of services.
      await ensureBootstrap(this.env);
      requireConfigView();
      scheduleWorkerRetirement(this.env, this.ctx);

      const response = json({
        status: "ready",
        role: "runtime",
        validation_protocol: 1,
        gradual_release_protocol: 1,
        hyperdrive_protocol: this.env.HYPERDRIVE_DIRECT_EGRESS ? 2 : 0,
        pod_uid: this.env.POD_UID,
        pool: this.env.RUNTIME_POOL || "default",
        config_epoch: view.epoch,
        config_protocol: resourceProtocol(this.env) ? 2 : 1,
        config_fresh: configFresh(performance.now()),
        revision: view.revision,
        stale_ms: performance.now() - lastSync,
      });
      response.headers.set("x-krun-config-epoch", view.epoch);
      response.headers.set("x-krun-config-revision", String(view.revision));
      return response;
    } catch (e) {
      const dependency = String(e.message).startsWith("platform");
      console.error("runtime management failed", e.message);

      return json(
        {
          code: dependency ? "DEPENDENCY_UNAVAILABLE" : "CANDIDATE_INVALID",
          error: "runtime validation failed",
        },
        503,
      );
    }
  }
}
export default {
  fetch() {
    return json({ error: "entrypoint required" }, 404);
  },
};
