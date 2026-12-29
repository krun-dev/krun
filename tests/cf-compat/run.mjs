import assert from "node:assert/strict";
import { failure, report } from "./report.mjs";
import { expect } from "@playwright/test";
import { assetDecision, compileRules } from "../../workers/runtime/assets.js";
import { createCacheStorage, cacheRequest } from "../../workers/runtime/cache.js";
import { assetCases, pluginCases, revision } from "./upstream.mjs";
import { withMinio } from "./minio.mjs";

const results = [];
const origin = "http://example.com";
function observe(c, html_handling) {
  const config = { html_handling, not_found_handling: "none" };
  const rules = compileRules(config);
  const files = new Set(c.files);
  let url = new URL(origin + c.requestPath);
  for (let hops = 0; hops <= 20; hops++) {
    const hit = assetDecision(new Request(url), config, files, rules);
    if (hit.redirect !== undefined) {
      url = new URL(hit.redirect, url);
      assert.equal(url.origin, origin);
      continue;
    }
    return {
      status: hit.status ?? (hit.file ? 200 : 404),
      file: hit.file ?? null,
      finalPath: url.href.slice(origin.length),
      redirected: hops > 0,
    };
  }
  throw new Error("Asset redirect loop");
}
for (const suite of ["html-handling", "encoding"]) {
  const cases = assetCases(suite + "-test-cases.ts");
  assert.equal(cases.flatMap((mode) => mode.cases).length, suite === "encoding" ? 85 : 111);
  for (const { html_handling, cases: rows } of cases) {
    for (const [index, c] of rows.entries()) {
      const id = [suite, html_handling, index].join("/");
      const expected =
        c.matchedFile && c.finalPath
          ? {
              status: 200,
              file: c.matchedFile,
              finalPath: c.finalPath,
              redirected: c.requestPath !== c.finalPath,
            }
          : { status: 404, file: null };
      const actual = observe(c, html_handling);
      const matched = Object.keys(expected).every((key) => actual[key] === expected[key]);
      results.push({
        suite: "assets",
        id,
        title: c.title,
        files: c.files,
        requestPath: c.requestPath,
        difference: matched ? undefined : { expected, actual },
      });
    }
  }
}

class CacheRequest extends Request {
  constructor(input, init) {
    super(input, init);
    this.cf = init?.cf;
  }
}
async function cacheCase(ctx, { line, run }) {
  let now = 1_000_000;
  const original = Date.now;
  const caches = createCacheStorage({
    fetch(url, options) {
      return cacheRequest("compat/" + line, new Request(url, { ...options, duplex: "half" }));
    },
  });
  ctx.caches = caches;
  ctx.defaultObject = {
    advanceFakeTime(ms) {
      now += ms;
    },
  };
  ctx.mf = {
    async dispatchFetch(url, init) {
      assert.equal(url, "http://localhost/put-buffered");
      assert.equal(init.method, "PUT");
      await caches.default.put(
        "http://localhost/cache-hit",
        new Response("buffered", { headers: { "Cache-Control": "max-age=3600" } }),
      );
      return new Response(null, { status: 204 });
    },
  };
  try {
    Date.now = () => now;
    await run({ expect });
  } finally {
    Date.now = original;
  }
}

async function plugin(suite, execute) {
  const ctx = {};
  const requestType = suite === "cache" ? CacheRequest : Request;
  for (const c of pluginCases(suite, ctx, requestType)) {
    const result = { suite, id: suite + "/" + c.line, title: c.title, excluded: c.excluded };
    results.push(result);
    if (c.excluded) {
      continue;
    }
    try {
      await execute(ctx, c);
    } catch (error) {
      result.difference = failure(error);
    }
  }
}

await plugin("cache", cacheCase);
await withMinio(process.argv[2], (makeBucket) =>
  plugin("r2", async (ctx, c) => {
    // Isolation is in the physical prefix. Public keys have no additional namespace.
    ctx.ns = "";
    ctx.r2 = { ...makeBucket(c.line) };
    // Keep the real clock and upstream assertions. Starting just before a
    // second rolls over can hide Last-Modified precision differences.
    const ms = Date.now() % 1000;
    if (ms === 0 || ms >= 700) {
      await new Promise((resolve) => setTimeout(resolve, ms === 0 ? 10 : 1010 - ms));
    }
    await c.run({ expect });
  }),
);
report(revision, results);
