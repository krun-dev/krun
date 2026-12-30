import assert from "node:assert/strict";
import {
  assetDecision,
  compileRules,
  applyHeaders,
  assetResponse,
  normalizePath,
} from "../assets.js";
const files = new Map(
  [
    "index.html",
    "file.html",
    "folder/index.html",
    "404.html",
    "folder/404.html",
    "raw.txt",
    "[name].txt",
    "_headers",
    "_redirects",
  ].map((p) => ["/" + p, p]),
);
const request = (path, init = {}) => new Request("https://site.test" + path, init);
function decide(path, config = {}, init = {}, binding = false) {
  return assetDecision(request(path, init), config, files, compileRules(config), binding);
}
for (const [mode, canonicalFile, canonicalFolder] of [
  ["auto-trailing-slash", "/file", "/folder/"],
  ["force-trailing-slash", "/file/", "/folder/"],
  ["drop-trailing-slash", "/file", "/folder"],
]) {
  for (const [stem, canonical, file] of [
    ["file", canonicalFile, "/file.html"],
    ["folder", canonicalFolder, "/folder/index.html"],
  ]) {
    for (const suffix of ["", ".html", "/", "/index", "/index.html"]) {
      const path = "/" + stem + suffix;
      const hit = decide(path + "?a=1", { html_handling: mode });
      if (path === canonical) {
        assert.equal(hit.file, file, mode + path);
      } else {
        assert.equal(hit.redirect, canonical + "?a=1", mode + path);
      }
    }
  }
}
assert.deepEqual(decide("/docs/[name].txt?q=[a]", { base_path: "/docs", html_handling: "none" }), {
  redirect: "/docs/%5Bname%5D.txt?q=[a]",
  status: 307,
});
assert.equal(decide("/%5Bname%5D.txt").file, "/[name].txt");
assert.equal(decide("/%2Fraw.txt").redirect, "/raw.txt");
assert.equal(decide("/[name].txt", { run_worker_first: ["/*"] }).redirect, undefined);
assert.equal(decide("/[name].txt", { _redirects: "/[name].txt /raw.txt 200" }).file, "/raw.txt");
assert.deepEqual(decide("/missing.html"), {}); // Don't redirect nonexistent pages.
assert.equal(decide("/file.html", { html_handling: "none" }).file, "/file.html");
assert.deepEqual(decide("/file", { html_handling: "none" }), {});
assert.deepEqual(decide("/folder/deeper/missing", { not_found_handling: "404-page" }), {});
assert.equal(
  decide(
    "/folder/deeper/missing",
    { not_found_handling: "404-page" },
    { headers: { "sec-fetch-mode": "navigate" } },
  ).file,
  "/folder/404.html",
);
assert.equal(
  decide("/elsewhere", { not_found_handling: "404-page", run_worker_first: ["/api/*"] }).status,
  404,
);
assert.equal(
  decide("/elsewhere", { not_found_handling: "404-page", assets_only: true }).status,
  404,
);
assert.equal(decide("/elsewhere", { not_found_handling: "404-page" }, {}, true).status, 404);
assert.deepEqual(decide("/dashboard", { not_found_handling: "single-page-application" }), {});
assert.equal(
  decide(
    "/dashboard",
    { not_found_handling: "single-page-application" },
    { headers: { "sec-fetch-mode": "navigate" } },
  ).file,
  "/index.html",
);
assert.equal(
  decide("/dashboard", {
    not_found_handling: "single-page-application",
    run_worker_first: ["/api/*"],
  }).file,
  "/index.html",
);
assert.equal(
  decide("/dashboard", {
    not_found_handling: "single-page-application",
    assets_only: true,
  }).file,
  "/index.html",
);
assert.equal(decide("/blog/file", { base_path: "/blog" }).file, "/file.html");
assert.deepEqual(decide("/file", { base_path: "/blog" }), {});
assert.deepEqual(decide("/blogger/file", { base_path: "/blog" }), {});
assert.equal(decide("/blog", { base_path: "/blog" }).redirect, "/blog/");
assert.equal(decide("/blog/file.html?q=1", { base_path: "/blog" }).redirect, "/blog/file?q=1");
assert.equal(decide("/blog/file", { base_path: "/blog" }, {}, true).file, "/file.html");
const config = {
  base_path: "/blog",
  _redirects:
    "/blog/old/* /blog/:splat 301\n/blog/:id/view /blog/file?from=:id 302\n/blog/rewrite /blog/file 200\n/blog/file /blog/raw.txt 200\n/blog/external https://other.test/no 200\n/blog/escape/* /:splat 302",
  _headers:
    "/*\n X-Shared: common\n Cache-Control: max-age=60\nhttps://:host.test/blog/:page\n X-Shared: :host-:page\n ! X-Content-Type-Options\n/blog/rewrite\n X-Rewrite: source",
};
assert.equal(decide("/blog/old/file?q=1", config).redirect, "/blog/file?q=1");
assert.equal(decide("/blog/id/view", config).redirect, "/blog/file?from=id");
assert.equal(decide("/blog/rewrite", config).file, "/file.html"); // No chained rewrite.
assert.deepEqual(decide("/blog/external", config), {});
assert(!decide("/blog/escape/%2Fevil.test", config).redirect?.startsWith("//"));
assert.deepEqual(decide("/blog/old/file", { ...config, run_worker_first: ["/blog/old/*"] }), {});
assert.equal(
  decide("/blog/old/file", { ...config, run_worker_first: ["/*"] }, {}, true).status,
  301,
);
for (const p of ["/_headers", "/_redirects"]) {
  assert.equal(decide(p).file, undefined);
}
const value = {
  digest: "abc",
  content_type: "text/plain",
  bytes: new TextEncoder().encode("hello"),
};
let response = applyHeaders(
  assetResponse(request("/blog/file"), "/file.html", value),
  request("/blog/file"),
  compileRules(config),
);
assert.equal(response.headers.get("x-shared"), "common, site-file");
assert.equal(response.headers.get("cache-control"), "max-age=60");
const unicodeHeaders = applyHeaders(
  new Response("ok"),
  request("/blog/%E6%B1%89"),
  compileRules({ _headers: "/blog/:name\n X-Name: :name" }),
);
assert.equal(unicodeHeaders.headers.get("x-name"), "%E6%B1%89");
assert.equal(response.headers.get("x-content-type-options"), null);
response = applyHeaders(
  assetResponse(
    request("/blog/file", { headers: { "if-none-match": '"abc"' } }),
    "/file.html",
    value,
  ),
  request("/blog/file"),
  compileRules(config),
);
assert.equal(response.status, 304);
assert.equal(response.headers.get("x-shared"), "common, site-file");
const headResponse = assetResponse(request("/raw.txt", { method: "HEAD" }), "/raw.txt", value);
assert.equal(headResponse.status, 200);
assert.equal(headResponse.headers.get("content-length"), String(value.bytes.byteLength));
assert.equal(await headResponse.text(), "");
assert.equal(decide("/file", {}, { method: "POST" }, true).status, 405);
assert.equal(normalizePath("/bad%ZZ"), null);
assert.equal(normalizePath("/foo/"), "/foo/");
const collisionFiles = new Map(["/same.html", "/same/index.html"].map((p) => [p, p]));
for (const [mode, path, file] of [
  ["auto-trailing-slash", "/same/index.html", "/same/index.html"],
  ["force-trailing-slash", "/same.html", "/same.html"],
  ["drop-trailing-slash", "/same/index.html", "/same/index.html"],
]) {
  const hit = assetDecision(
    request(path),
    { html_handling: mode },
    collisionFiles,
    compileRules({}),
  );
  if (mode === "auto-trailing-slash") {
    assert.equal(hit.redirect, "/same/");
  } else {
    assert.equal(hit.file, file);
  }
}
assert.equal(
  decide("/file", { _redirects: "/* /dynamic 302\n/file /static 301" }).redirect,
  "/static",
);
assert.equal(decide("/blog/file", { base_path: "/blog/" }).file, "/file.html");
assert.equal(
  decide("/blog", { base_path: "/blog", html_handling: "drop-trailing-slash" }).file,
  "/index.html",
);
assert.equal(
  decide("/blog/", { base_path: "/blog", html_handling: "drop-trailing-slash" }).redirect,
  "/blog",
);
assert.deepEqual(decide("/bad-rewrite", { _redirects: "/bad-rewrite /bad%ZZ 200" }), {});
const malformedHeaderResponse = applyHeaders(
  new Response("ok"),
  request("/bad%ZZ"),
  compileRules({ _headers: "/*\n X-Test: 1" }),
);
assert.equal(malformedHeaderResponse.headers.get("x-test"), null);
const multiCookie = applyHeaders(
  new Response("ok"),
  request("/file"),
  compileRules({ _headers: "/*\n Set-Cookie: a=1; Path=/\n Set-Cookie: b=2; Path=/" }),
);
assert.deepEqual(multiCookie.headers.getSetCookie(), ["a=1; Path=/", "b=2; Path=/"]);
console.log(
  "Static asset policies: HTML modes, mounts, headers, redirects, rewrites, fallbacks and bindings passed",
);
for (const [date, flags, expected] of [
  ["2025-03-31", [], undefined],
  ["2025-04-01", [], "/index.html"],
  ["2025-03-31", ["assets_navigation_prefers_asset_serving"], "/index.html"],
  ["2026-12-25", ["assets_navigation_has_no_effect"], undefined],
]) {
  const config = { not_found_handling: "single-page-application" };
  const version = { compatibility_date: date, compatibility_flags: flags };
  const navigation = request("/no-file", { headers: { "sec-fetch-mode": "navigate" } });
  assert.equal(
    assetDecision(navigation, config, files, compileRules(config), false, version).file,
    expected,
  );
  assert.equal(
    assetDecision(request("/api"), config, files, compileRules(config), false, version).file,
    undefined,
  );
  assert.equal(
    assetDecision(navigation, config, files, compileRules(config), true, version).file,
    "/index.html",
  );
}
