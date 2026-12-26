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

export function safeTimestamp(value) {
  const millis = new Date(value).getTime();
  return Number.isFinite(millis) && millis >= 0 ? Math.trunc(millis) : Date.now();
}

function otlpLogRecord(timestamp, level, message, attributes) {
  const time = new Uint8Array(9);
  time[0] = 9; // LogRecord.time_unix_nano is fixed64 (field 1, wire type 1).
  const millis = Number.isFinite(timestamp) && timestamp >= 0 ? Math.trunc(timestamp) : Date.now();
  new DataView(time.buffer).setBigUint64(1, BigInt(millis) * 1_000_000n, true);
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

export function encodeWorkerOTLP(batch) {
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
