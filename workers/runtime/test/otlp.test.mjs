import assert from "node:assert/strict";
import { test } from "node:test";
import { encodeWorkerOTLP, safeTimestamp } from "../otlp.js";

test("safeTimestamp normalizes valid timestamps and falls back on invalid inputs", () => {
  assert.equal(safeTimestamp(1700000000000), 1700000000000);
  assert.equal(safeTimestamp("2026-01-01T00:00:00.000Z"), Date.parse("2026-01-01T00:00:00.000Z"));
  const before = Date.now();
  const fallback = safeTimestamp("not-a-date");
  assert.ok(fallback >= before && fallback <= Date.now() + 1000);
});

test("encodeWorkerOTLP encodes console and exception records with resource attributes", () => {
  const bytes = encodeWorkerOTLP([
    {
      scriptName: "demo-worker",
      organizationId: "org-1",
      environment: "production",
      scriptVersion: { id: "rel-1" },
      outcome: "ok",
      event: { request: { url: "https://demo.test/hello", method: "GET" } },
      logs: [{ timestamp: 1700000000000, level: "info", message: ["hello", { count: 2 }] }],
      exceptions: [
        { timestamp: 1700000001000, name: "TypeError", message: "boom", stack: "at line 1" },
      ],
    },
  ]);
  assert.ok(bytes instanceof Uint8Array && bytes.length > 0);
  const text = new TextDecoder().decode(bytes);
  for (const token of [
    "demo-worker",
    "worker-business",
    "krun.worker.runtime",
    'hello {"count":2}',
    "TypeError",
    "boom",
  ]) {
    assert.ok(text.includes(token), `expected encoded payload to contain ${token}`);
  }
});
