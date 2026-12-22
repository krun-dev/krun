import { loadRuntimeSource } from "./entry-source.mjs";
import { writeFileSync, mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import assert from "node:assert/strict";
const directory = mkdtempSync(join(tmpdir(), "krun-scaling-"));
const source = loadRuntimeSource();
writeFileSync(
  join(directory, "entry.mjs"),
  source +
    `export { assetManifest, recordWorkerRequest, canRetireWorker };
export const inspect = () => ({ manifests });
`,
);
let serial = 0;
const fresh = () => import("file://" + join(directory, "entry.mjs") + "?v=" + serial++);
const environment = (fetch) => ({
  RUNTIME_POOL: "default",
  RUNTIME_TOKEN: "fixture",
  PLATFORM: { fetch },
});
try {
  const retirement = await fresh();
  const idleMs = 5 * 60 * 1000;
  const lastAccessedAt = 1_000_000;
  const idleWorker = {
    observeCompletion: true,
    retirementAllowed: true,
    sourceFailed: false,
    forwarding: 0,
    inFlight: 0,
    lastAccessedAt,
    retryAt: 0,
  };
  const retireAt = lastAccessedAt + idleMs;
  assert.equal(retirement.canRetireWorker(idleWorker, retireAt - 1), false);
  assert.equal(retirement.canRetireWorker(idleWorker, retireAt), true);
  for (const active of [
    { forwarding: 1 },
    { inFlight: 1 },
    { observeCompletion: false },
    { retirementAllowed: false },
    { lastAccessedAt: retireAt - 1 },
    { retryAt: retireAt + 1 },
  ]) {
    assert.equal(retirement.canRetireWorker({ ...idleWorker, ...active }, retireAt), false);
  }
  const staleWorker = {
    ...idleWorker,
    inFlight: 1,
    inFlightStreams: new Set([{ startedAt: lastAccessedAt }]),
  };
  assert.equal(retirement.canRetireWorker(staleWorker, lastAccessedAt + 14 * 60 * 1000), false);
  assert.equal(retirement.canRetireWorker(staleWorker, lastAccessedAt + 15 * 60 * 1000), true);
  assert.equal(staleWorker.inFlight, 0);
  console.log("PASS five-minute retirement boundary and active-work guards");

  const assets = await fresh();
  let assetCalls = 0;
  const assetEnv = environment(async () => {
    assetCalls++;
    await new Promise((r) => setTimeout(r, 1));
    return Response.json({ config: null, files: [] });
  });
  await Promise.all(
    Array.from({ length: 20 }, () => assets.assetManifest(assetEnv, { id: "hot" })),
  );
  assert.equal(assetCalls, 1);
  const loadedVersion = { id: "loaded" };
  const loadedManifest = await assets.assetManifest(assetEnv, loadedVersion);
  assets.recordWorkerRequest(loadedVersion, {}, loadedManifest);
  for (let i = 0; i < 600; i++) {
    await assets.assetManifest(assetEnv, { id: `version-${i}` });
    await assets.assetManifest(assetEnv, { id: "hot" });
  }
  assert.equal(assets.inspect().manifests.size, 512);
  const callsBefore = assetCalls;
  await assets.assetManifest(assetEnv, { id: "hot" });
  assert.equal(assetCalls, callsBefore);
  assert.equal(assets.inspect().manifests.has("\0loaded"), false);
  assetEnv.PLATFORM.fetch = async () => new Response("unavailable", { status: 503 });
  assert.equal(await assets.assetManifest(assetEnv, loadedVersion), loadedManifest);
  await assert.rejects(assets.assetManifest(assetEnv, { id: "cold" }), /platform 503/);
  console.log("PASS single-flight manifest loading and LRU without whole-cache invalidation");
} finally {
  rmSync(directory, { recursive: true, force: true });
}
