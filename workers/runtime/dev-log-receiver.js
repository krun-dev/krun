import { createHmac, timingSafeEqual } from "node:crypto";
import { createServer } from "node:http";

const port = Number(process.env.RECEIVER_PORT);
const ingestToken = process.env.LOG_INGEST_TOKEN;
const buildKey = process.env.LOG_BUILD_SIGNING_KEY;
if (!ingestToken) throw new Error("Log receiver requires an ingest token");
const streamFields = "?_stream_fields=component,organization,worker";
const storage = new URL("/insert/jsonline" + streamFields, process.env.VICTORIA_URL);
const stats = {
  accepted: 0,
  written: 0,
  writeErrors: 0,
};
const pending = [];
let exporting = false;

function json(res, status, result, message) {
  res.writeHead(status, { "content-type": "application/json" });
  res.end(
    JSON.stringify({
      success: status < 400,
      errors: message ? [{ code: 10000, message }] : [],
      messages: [],
      result,
    }),
  );
}

function historical(trace) {
  const common = {
    component: "worker-business",
    organization: trace.organizationId,
    environment: trace.environment,
    worker: trace.scriptName,
    version: trace.scriptVersion.id,
    invocation_outcome: trace.outcome,
    request_url: trace.event.request.url,
    request_method: trace.event.request.method,
  };
  return [
    ...trace.logs.map((log) => ({
      ...common,
      _time: log.timestamp,
      _msg: log.message
        .map((value) => (typeof value === "string" ? value : JSON.stringify(value)))
        .join(" "),
      kind: "console",
      level: log.level,
    })),
    ...trace.exceptions.map((error) => ({
      ...common,
      _time: error.timestamp,
      _msg: error.message,
      kind: "exception",
      level: "error",
      exception_name: error.name,
      stack: error.stack,
    })),
  ];
}

function buildScope(authorization) {
  if (!buildKey || !authorization?.startsWith("Bearer ") || authorization.length > 1024)
    return null;
  const token = authorization.slice(7);
  const [payload, signature, extra] = token.split(".");
  if (!payload || !signature || extra !== undefined) return null;
  const mac = createHmac("sha256", buildKey).update(payload).digest();
  const supplied = Buffer.from(signature, "base64url");
  if (supplied.length !== mac.length || !timingSafeEqual(supplied, mac)) return null;
  const scope = JSON.parse(Buffer.from(payload, "base64url").toString("utf8"));
  if (!scope || !Number.isSafeInteger(scope.exp) || scope.exp <= Date.now() / 1000) return null;
  if (!["0", "1"].includes(scope.phase)) return null;
  if (
    ![scope.organization, scope.worker, scope.build].every(
      (id) => typeof id === "string" && /^[A-Za-z0-9_-]{1,128}$/.test(id),
    )
  )
    return null;
  return scope;
}

function buildRows(scope, entries) {
  const now = Date.now();
  if (!Array.isArray(entries) || entries.length < 1 || entries.length > 16) return null;
  const rows = [];
  for (const item of entries) {
    if (
      !item ||
      !Number.isSafeInteger(item.sequence) ||
      item.sequence < 0 ||
      typeof item.message !== "string" ||
      item.message.length > 2048 ||
      !["stdout", "stderr"].includes(item.stream)
    )
      return null;
    rows.push({
      component: "worker-build",
      organization: scope.organization,
      worker: scope.worker,
      build_id: scope.build,
      phase: scope.phase,
      sequence: String(item.sequence).padStart(16, "0"),
      stream: item.stream,
      _time:
        Number.isSafeInteger(item.timestamp) && Math.abs(item.timestamp - now) <= 300000
          ? item.timestamp
          : now,
      _msg: /x-(?:amz|tos|goog)-/i.test(item.message) ? "[signed URL redacted]" : item.message,
    });
  }
  return rows;
}

let activeBuildWrites = 0;

async function writeLogs(rows) {
  const response = await fetch(storage, {
    method: "POST",
    headers: { "content-type": "application/stream+json" },
    body: rows.map((row) => JSON.stringify(row)).join("\n") + "\n",
    signal: AbortSignal.timeout(1000),
    redirect: "error",
  });
  await response.body?.cancel();
  if (!response.ok) throw new Error(`VictoriaLogs HTTP ${response.status}`);
}

async function acceptBuildLogs(req, res) {
  const scope = buildScope(req.headers.authorization);
  if (!scope) return json(res, 401, {});
  if (activeBuildWrites >= 8) return json(res, 503, {});
  activeBuildWrites++;
  try {
    const rows = buildRows(scope, await readJSON(req, 224 * 1024));
    if (!rows) return json(res, 400, {});
    try {
      await writeLogs(rows);
      stats.written += rows.length;
      return json(res, 202, {});
    } catch {
      stats.writeErrors += rows.length;
      return json(res, 503, {});
    }
  } finally {
    activeBuildWrites--;
  }
}

async function flush() {
  if (exporting || pending.length === 0) return;
  exporting = true;
  const batch = pending.splice(0, 128);
  try {
    await writeLogs(batch);
    stats.written += batch.length;
  } catch (error) {
    stats.writeErrors += batch.length;
    console.error(error);
  } finally {
    exporting = false;
  }
}

async function readBody(req, limit) {
  const chunks = [];
  let size = 0;
  for await (const part of req.iterator({ destroyOnReturn: false })) {
    size += part.length;
    if (size > limit) {
      req.resume();
      return null;
    }
    chunks.push(part);
  }
  return Buffer.concat(chunks);
}

async function readJSON(req, limit) {
  const body = await readBody(req, limit);
  if (!body) throw new Error("Payload too large");
  return JSON.parse(body);
}

const server = createServer({ requestTimeout: 5000, headersTimeout: 5000 }, async (req, res) => {
  const url = new URL(req.url, "http://localhost");
  try {
    if (req.method === "GET" && url.pathname === "/health") return json(res, 200, stats);
    if (req.method === "POST" && url.pathname === "/build-events")
      return await acceptBuildLogs(req, res);
    if (req.method === "POST" && url.pathname === "/events") {
      if (req.headers.authorization !== `Bearer ${ingestToken}`) return json(res, 401, {});
      const traces = await readJSON(req, 1024 * 1024);
      if (!Array.isArray(traces) || traces.length > 8) return json(res, 400, {});
      const rows = traces.flatMap(historical);
      if (pending.length + rows.length > 512) return json(res, 503, {});
      pending.push(...rows);
      stats.accepted += rows.length;
      return json(res, 202, {});
    }
    return json(res, 404, {});
  } catch {
    if (!res.headersSent) json(res, 400, {});
    else res.destroy();
  }
});

setInterval(() => void flush(), 20).unref();
server.listen(port, "0.0.0.0");
