import { createHash, createHmac, randomUUID, timingSafeEqual } from "node:crypto";
import { createServer } from "node:http";

const port = Number(process.env.RECEIVER_PORT);
const ingestToken = process.env.LOG_INGEST_TOKEN;
const tailToken = process.env.LOG_TAIL_TOKEN;
const buildKey = process.env.LOG_BUILD_SIGNING_KEY;
const tailUrl = new URL(process.env.LOG_TAIL_PUBLIC_URL);
if (
  !ingestToken ||
  !tailToken ||
  ingestToken === tailToken ||
  !["ws:", "wss:"].includes(tailUrl.protocol)
) {
  throw new Error("Development log receiver requires distinct tokens and a WebSocket URL");
}
const storage = new URL(
  "/insert/jsonline?_stream_fields=component,organization,worker",
  process.env.VICTORIA_URL,
);
const sessions = new Map();
const stats = { connected: 0, accepted: 0, written: 0, writeErrors: 0, deleted: 0 };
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

function wsFrame(opcode, payload) {
  const body = Buffer.from(payload);
  const length = body.length;
  const header = Buffer.alloc(length < 126 ? 2 : length <= 65535 ? 4 : 10);
  header[0] = 0x80 | opcode;
  if (header.length === 2) header[1] = length;
  if (header.length === 4) {
    header[1] = 126;
    header.writeUInt16BE(length, 2);
  }
  if (header.length === 10) {
    header[1] = 127;
    header.writeBigUInt64BE(BigInt(length), 2);
  }
  return Buffer.concat([header, body]);
}

// The loopback harness handles only the Wrangler control frames. Wrangler 4.155.0
// sends its initial debug message unmasked, and standard keep-alives use masking.
function listenForWrangler(socket, head) {
  let pendingFrame = Buffer.alloc(0);
  const parse = (chunk) => {
    pendingFrame = Buffer.concat([pendingFrame, chunk]);
    while (pendingFrame.length >= 2) {
      const flags = pendingFrame[0];
      const opcode = flags & 15;
      const length = pendingFrame[1] & 127;
      const masked = Boolean(pendingFrame[1] & 128);
      if ((flags & 0xf0) !== 0x80 || length > 125 || ![1, 8, 9, 10].includes(opcode)) {
        socket.destroy();
        return;
      }
      const start = masked ? 6 : 2;
      if (pendingFrame.length < start + length) return;
      const body = Buffer.from(pendingFrame.subarray(start, start + length));
      if (masked) {
        for (let i = 0; i < body.length; i++) body[i] ^= pendingFrame[2 + (i % 4)];
      }
      pendingFrame = pendingFrame.subarray(start + length);
      if (opcode === 9) socket.write(wsFrame(10, body));
      if (opcode === 8) {
        socket.end(wsFrame(8, body));
        return;
      }
    }
  };
  socket.on("data", parse);
  if (head.length) parse(head);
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

async function readJSON(req, limit) {
  const chunks = [];
  let size = 0;
  for await (const part of req) {
    size += part.length;
    if (size > limit) throw new Error("Payload too large");
    chunks.push(part);
  }
  return JSON.parse(Buffer.concat(chunks));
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
      for (const trace of traces) {
        for (const session of sessions.values()) {
          const socket = session.socket;
          if (
            session.organization !== trace.organizationId ||
            session.worker !== trace.scriptName ||
            !socket?.writable
          )
            continue;
          if (Date.now() >= session.expires || socket.writableLength > 262144) {
            socket.destroy();
            continue;
          }
          socket.write(wsFrame(1, JSON.stringify(trace)));
        }
      }
      return json(res, 202, {});
    }
    const tail = url.pathname.match(
      /^\/client\/v4\/accounts\/([A-Za-z0-9_-]{1,128})\/workers\/scripts\/([A-Za-z0-9_-]{1,128})\/tails(?:\/([\w-]+))?$/,
    );
    if (tail && req.headers.authorization === `Bearer ${tailToken}`) {
      const [, organization, worker, id] = tail;
      if (req.method === "POST" && !id) {
        const { filters } = await readJSON(req, 8192);
        if (!Array.isArray(filters) || filters.length) {
          return json(
            res,
            400,
            {},
            "Development Tail supports wrangler tail without filter options",
          );
        }
        if (sessions.size >= 32) return json(res, 429, {});
        const key = randomUUID().replaceAll("-", "");
        const expires = Date.now() + 900_000;
        sessions.set(key, { organization, worker, expires });
        const cleanup = setTimeout(() => {
          sessions.get(key)?.socket?.destroy();
          sessions.delete(key);
        }, 900_000);
        cleanup.unref();
        return json(res, 200, {
          id: key,
          expires_at: new Date(expires).toISOString(),
          url: new URL(`/live/${key}`, tailUrl).href,
        });
      }
      const session = sessions.get(id);
      if (
        req.method === "DELETE" &&
        session?.organization === organization &&
        session.worker === worker
      ) {
        sessions.get(id).socket?.destroy();
        sessions.delete(id);
        stats.deleted++;
        return json(res, 200, {});
      }
    }
    if (tail) return json(res, 401, {}, "Development Tail credentials are required");
    return json(res, 404, {});
  } catch {
    if (!res.headersSent) json(res, 400, {});
    else res.destroy();
  }
});

server.on("upgrade", (req, socket, head) => {
  const session = sessions.get(req.url?.match(/^\/live\/([\w-]+)$/)?.[1]);
  const key = req.headers["sec-websocket-key"];
  if (
    !session ||
    session.socket ||
    Date.now() >= session.expires ||
    !key ||
    req.headers["sec-websocket-protocol"] !== "trace-v1"
  ) {
    socket.end("HTTP/1.1 404 Not Found\r\nConnection: close\r\n\r\n");
    return;
  }
  const accept = createHash("sha1")
    .update(`${key}258EAFA5-E914-47DA-95CA-C5AB0DC85B11`)
    .digest("base64");
  socket.write(
    "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n" +
      `Sec-WebSocket-Accept: ${accept}\r\nSec-WebSocket-Protocol: trace-v1\r\n\r\n`,
  );
  session.socket = socket;
  socket.on("error", () => socket.destroy());
  listenForWrangler(socket, head);
  stats.connected++;
});

setInterval(() => void flush(), 20).unref();
server.listen(port, "0.0.0.0");
