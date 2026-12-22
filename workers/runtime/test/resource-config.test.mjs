import assert from "node:assert/strict";
import { mkdtempSync, writeFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { loadRuntimeSource, fixtureConfigEpoch } from "./entry-source.mjs";

const directory = mkdtempSync(join(tmpdir(), "krun-resource-config-"));
try {
  writeFileSync(
    join(directory, "entry.mjs"),
    loadRuntimeSource() + "\nexport { applyAgentHead, resolveRoute, configMetricSamples };\n",
  );
  const entry = await import("file://" + join(directory, "entry.mjs"));
  const handle = "b".repeat(64);
  const head = {
    config_epoch: fixtureConfigEpoch,
    config_sync_healthy: true,
    config_fresh: true,
    config_current: true,
    confirmed_unix_millis: Date.now(),
  };
  const route = {
    host: "site.test",
    worker_id: "site",
    environment: "production",
    version: "fixed-version",
    enabled: false,
    fixed: true,
  };
  const bundle = {
    handle,
    config_epoch: fixtureConfigEpoch,
    route,
    target_generation: 42,
    versions: {
      "fixed-version": {
        id: "fixed-version",
        worker_id: "site",
        environment: "production",
        organization_id: "team",
      },
    },
  };
  let calls = 0;
  const env = {
    MANAGEMENT_TOKEN: "fixture-management",
    POOL_COORDINATOR: {
      async fetch(url, init) {
        calls++;
        assert.equal(init.headers.authorization, "Bearer fixture-management");
        assert.equal(new URL(url).pathname, "/config/bundle/" + handle);
        return Response.json(bundle);
      },
    },
  };
  // A serving slot receives state over authenticated Rust probes. No long-lived
  // request or extra coordinator fetch is needed, even while the slot is idle.
  env.POOL_SLOT = "ordinary-0";
  const ctx = {
    waitUntil() {
      assert.fail("config sync must not outlive the initiating request");
    },
  };
  const management = new entry.Management(env, ctx);
  const serving = new entry.Private(env, ctx);
  const probe = (body, token = env.MANAGEMENT_TOKEN) =>
    management.fetch(
      new Request("http://management/ready", {
        method: "POST",
        headers: { authorization: "Bearer " + token },
        body: JSON.stringify(body),
      }),
    );
  const ready = () => management.fetch(new Request("http://management/ready"));
  assert.equal((await probe({ ...head, sequence: 1 }, "wrong")).status, 403);
  assert.equal((await probe({ unavailable: true, sequence: 1 })).status, 503);
  for (let sequence = 2; sequence <= 902; sequence++) {
    const response = await probe({ ...head, sequence, confirmed_unix_millis: Date.now() });
    assert.equal(response.status, 200);
    assert.equal((await response.json()).config_fresh, true);
  }
  assert.equal((await ready()).status, 200);
  assert.equal(calls, 0);
  const request = new Request("http://site.test/", {
    headers: { "x-krun-config-handle": handle },
  });
  const first = await entry.resolveRoute(env, "site.test", new URL(request.url), request);
  assert.equal(first.version, "fixed-version");
  assert.equal(first.config_generation, 42);
  for (let i = 0; i < 1000; i++) {
    assert.equal(await entry.resolveRoute(env, "site.test", new URL(request.url), request), first);
  }
  // Exercise the full private dispatch through the disabled route guard,
  // before loading a user bundle or starting any unrelated background tasks.
  for (let i = 0; i < 100; i++) {
    const response = await serving.fetch(request);
    assert.equal(response.status, 410);
    assert.deepEqual(await response.json(), { error: "environment disabled" });
  }
  assert.equal(calls, 1, "hot handles must avoid additional local RPCs");
  assert.ok(entry.configMetricSamples().includes("krun_runtime_config_converged 1"));
  assert.equal((await probe({ unavailable: true, sequence: 903 })).status, 200);
  assert.equal((await (await ready()).json()).config_fresh, false);
  assert.equal((await probe({ ...head, sequence: 902 })).status, 200);
  assert.equal((await (await ready()).json()).config_fresh, false);
  assert.ok(entry.configMetricSamples().includes("krun_runtime_config_converged 0"));
  assert.equal(await entry.resolveRoute(env, "site.test", new URL(request.url), request), first);
  // A new epoch clears handles; the old bundle cannot silently re-enter it.
  const nextEpoch = "c".repeat(32);
  const recovered = await probe({
    ...head,
    sequence: 904,
    config_epoch: nextEpoch,
    confirmed_unix_millis: Date.now(),
  });
  assert.equal((await recovered.json()).config_fresh, true);
  entry.applyAgentHead({ ...head, sequence: 902 });
  assert.equal((await (await ready()).json()).config_epoch, nextEpoch);
  assert.equal(calls, 1);
  env.POOL_COORDINATOR.fetch = async (url) =>
    Response.json(
      new URL(url).pathname === "/config/head" ? { ...head, config_epoch: "c".repeat(32) } : bundle,
    );
  await assert.rejects(
    entry.resolveRoute(env, "site.test", new URL(request.url), request),
    /epoch changed/,
  );
  console.log(
    "Resource handles: hot RPC avoidance, fixed version, generation, outage and epoch fencing passed",
  );
} finally {
  rmSync(directory, { recursive: true, force: true });
}
