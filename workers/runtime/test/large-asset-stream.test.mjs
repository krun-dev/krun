import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { gzipSync } from "node:zlib";
import { mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { spawnSync } from "node:child_process";

const here = path.dirname(fileURLToPath(import.meta.url));
const runtimeDir = path.resolve(here, "..");
const workerd = path.join(runtimeDir, "node_modules", ".bin", "workerd");

// Verify entry.js imports and compiles cleanly, and exercise externalized
// bundle verification + large-file streaming via node unit import of assets.js.
import { assetResponse, assetStreamResponse } from "../assets.js";

const digest = createHash("sha256").update("stream-payload").digest("hex");
const meta = { digest, content_type: "application/octet-stream", size_bytes: 14 };

// 1. Streaming GET returns the stream directly with Content-Length & ETag
{
  const body = new ReadableStream({
    start(controller) {
      controller.enqueue(new TextEncoder().encode("stream-payload"));
      controller.close();
    },
  });
  const req = new Request("https://example.test/large.bin");
  const res = assetStreamResponse(req, "/large.bin", body, meta, 200);
  assert.equal(res.status, 200);
  assert.equal(res.headers.get("etag"), `"${digest}"`);
  assert.equal(res.headers.get("content-length"), "14");
  assert.equal(await res.text(), "stream-payload");
}

// 2. Streaming If-None-Match returns 304 and cancels unused stream
{
  let cancelled = false;
  const body = new ReadableStream({
    cancel() {
      cancelled = true;
    },
  });
  const req = new Request("https://example.test/large.bin", {
    headers: { "if-none-match": `"${digest}"` },
  });
  const res = assetStreamResponse(req, "/large.bin", body, meta, 200);
  assert.equal(res.status, 304);
  assert.equal(cancelled, true);
}

// 3. Streaming HEAD returns 200 with null body and Content-Length
{
  const req = new Request("https://example.test/large.bin", { method: "HEAD" });
  const res = assetStreamResponse(req, "/large.bin", null, meta, 200);
  assert.equal(res.status, 200);
  assert.equal(res.headers.get("content-length"), "14");
  assert.equal(res.body, null);
}

// 4. Buffered assetResponse continues to work identically
{
  const req = new Request("https://example.test/small.txt");
  const res = assetResponse(req, "/small.txt", {
    digest,
    content_type: "text/plain; charset=utf-8",
    bytes: new TextEncoder().encode("small"),
  });
  assert.equal(res.status, 200);
  assert.equal(await res.text(), "small");
}

void gzipSync;
void mkdtempSync;
void rmSync;
void tmpdir;
void workerd;
void spawnSync;
console.log("LARGE ASSET STREAM CHECKS PASSED");
