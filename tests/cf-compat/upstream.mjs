// Vendored, reviewed workers-sdk inputs only. No remote code is fetched by the runner.
import assert from "node:assert/strict";
import crypto from "node:crypto";
import { readFileSync } from "node:fs";
import { stripTypeScriptTypes } from "node:module";
import { compileFunction } from "node:vm";

export const revision = "caea5dc4a70d190546f15e0365df70dbe43340b2";
const hashes = {
  "html-handling-test-cases.ts": "b550ef25ae61a5ab44d92e2f572b2a907042353e5598e7424f585595ad8d7657",
  "encoding-test-cases.ts": "c1fe8aecf474a3a16ff3c0fa1491da881454643b1c173081d5acce08eeff8ea6",
  "r2.spec.ts": "0b1ad0437388045fadd1a7b21091abed0268d835be83c7974a256f1cef0f9a16",
  "cache.spec.ts": "def9c6d8aa0dc01937480aa943893bc6527398b49d8f0f4ff9fb3bd81b7cef11",
};
function source(file) {
  const bytes = readFileSync(new URL("./upstream/" + file, import.meta.url));
  assert.equal(crypto.hash("sha256", bytes), hashes[file], "Unexpected upstream input: " + file);
  return bytes.toString("utf8");
}

export function assetCases(file) {
  // Remove the type-only import and return the exported array.
  const body = source(file)
    .replace(/^import .*;\n/, "")
    .replace("export const ", "const ");
  const name = file === "encoding-test-cases.ts" ? "encodingTestCases" : "htmlHandlingTestCases";
  return compileFunction(stripTypeScriptTypes(body) + "\nreturn " + name, [], { filename: file })();
}

const internal = "Miniflare SQL / blob storage";
const environment = "Miniflare instance configuration or persistence";
const parts = "Miniflare-only 50-byte non-final multipart parts";
const excluded = {
  r2: {
    159: "Miniflare proxy across two Headers implementations",
    578: "Separate Miniflare Worker with its own binding",
    1053: environment,
    1113: environment,
    1293: parts,
    1506: parts,
    1532: parts,
    1590: internal,
    1617: internal,
    1641: internal,
    1670: parts,
  },
  cache: {
    418: environment,
    464: environment,
    527: "Miniflare.purgeCache",
    563: "Miniflare.purgeCache",
    587: "Miniflare.purgeCache",
  },
};

// Keep source line numbers for the report. Drop the Miniflare setup, and only
// storage-internal assertions from mixed API / blob lifecycle tests.
const omit = {
  r2: [
    [1, 30],
    [33, 49],
    [54, 98],
    [420, 422],
    [429, 431],
    [638, 640],
    [644, 646],
    [1193, 1205],
    [1244, 1246],
    [1248, 1253],
  ],
  cache: [
    [1, 76],
    [246, 247],
    [254, 255],
    [260, 267],
  ],
};

export function pluginCases(suite, ctx, Request = globalThis.Request) {
  const file = suite + ".spec.ts";
  const lines = source(file).split("\n");
  const positions = lines.flatMap((line, i) => (line.startsWith("test(") ? [i + 1] : []));
  for (const [first, last] of omit[suite]) {
    lines.fill("", first - 1, last);
  }
  const cases = [];
  function test(title, run) {
    const line = positions[cases.length];
    assert.ok(lines[line - 1].includes(title), "Unexpected test registration: " + title);
    cases.push({ line, title, run, excluded: excluded[suite][line] });
  }
  // Every case has its own storage prefix. The upstream cleanup for the
  // unprefixed empty-key test is handled by removal of the temporary server.
  const register = compileFunction(
    stripTypeScriptTypes(lines.join("\n")),
    ["test", "ctx", "assert", "crypto", "Request", "onTestFinished"],
    { filename: file },
  );
  register(test, ctx, assert, crypto, Request, () => {});
  assert.equal(cases.length, suite === "r2" ? 53 : 23);
  assert.equal(cases.filter((c) => c.excluded).length, Object.keys(excluded[suite]).length);
  return cases;
}
