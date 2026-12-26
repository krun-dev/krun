import assert from "node:assert/strict";
import { test } from "node:test";
import {
  cspBlocksInlineScript,
  isSiteBarNavigation,
  stripSiteBarCookie,
  siteBarResponse,
} from "../site-bar.js";

test("only top level browser navigations qualify", () => {
  const nav = { "sec-fetch-mode": "navigate", "sec-fetch-dest": "document" };
  const eligible = (headers, method = "GET") =>
    isSiteBarNavigation(new Request("https://site.test", { headers, method }));
  assert.ok(eligible(nav));
  assert.ok(!eligible(nav, "POST"));
  assert.ok(!eligible(nav, "HEAD"));
  assert.ok(!eligible({}));
  for (const override of [
    { "sec-fetch-mode": "cors" },
    { "sec-fetch-dest": "iframe" },
    { "cache-control": "No-Transform" },
    { range: "bytes=2-3" },
    { upgrade: "websocket" },
  ])
    assert.ok(!eligible({ ...nav, ...override }));
});

test("only strip exact platform cookies (HTTPS and HTTP)", () => {
  const h = new Headers({
    cookie:
      "a=1; __Host-krun-site-bar=10; x__Host-krun-site-bar=1; krun-site-bar=2; xkrun-site-bar=1",
  });
  assert.equal(stripSiteBarCookie(h), false);
  h.set("cookie", "a=1; __Host-krun-site-bar=1; b=two");
  assert.equal(stripSiteBarCookie(h), true);
  assert.equal(h.get("cookie"), "a=1; b=two");
  h.set("cookie", "a=1; krun-site-bar=1; b=two");
  assert.equal(stripSiteBarCookie(h), true);
  assert.equal(h.get("cookie"), "a=1; b=two");
  h.set("cookie", "__Host-krun-site-bar=1");
  assert.equal(stripSiteBarCookie(h), true);
  assert.ok(!h.has("cookie"));
});

test("CSP detection only blocks policies that disallow inline scripts", () => {
  assert.equal(cspBlocksInlineScript(null), false);
  assert.equal(cspBlocksInlineScript(""), false);
  assert.equal(cspBlocksInlineScript("frame-ancestors 'none'; upgrade-insecure-requests"), false);
  assert.equal(cspBlocksInlineScript("img-src 'self' https:; style-src 'self'"), false);
  assert.equal(cspBlocksInlineScript("default-src 'self' 'unsafe-inline'"), false);
  assert.equal(cspBlocksInlineScript("default-src 'self'; script-src 'self' 'unsafe-inline'"), false);
  assert.equal(cspBlocksInlineScript("default-src 'self'"), true);
  assert.equal(cspBlocksInlineScript("script-src 'self'"), true);
  assert.equal(cspBlocksInlineScript("script-src 'unsafe-inline' 'nonce-abc123'"), true);
  assert.equal(cspBlocksInlineScript("script-src 'unsafe-inline' 'sha256-xyz'"), true);
  assert.equal(cspBlocksInlineScript("script-src 'unsafe-inline' 'strict-dynamic'"), true);
  assert.equal(
    cspBlocksInlineScript("script-src 'unsafe-inline'; script-src-elem 'self'"),
    true,
  );
});

test("never read protected or over-limit (>25 MiB) responses", async () => {
  const html = "<html><body>hello</body></html>";
  for (const headers of [
    { "content-type": "application/json" },
    { "content-security-policy": "default-src 'self'" },
    { "content-security-policy-report-only": "default-src 'self'" },
    { "content-security-policy": "script-src 'unsafe-inline' 'nonce-abc'" },
    { "content-disposition": "attachment" },
    { "content-encoding": "gzip" },
    { "cache-control": "public, no-transform" },
    { "cache-control": "public, immutable" },
    { digest: "abc" },
    { "content-digest": "abc" },
    { "repr-digest": "abc" },
    { "content-md5": "abc" },
    { signature: "abc" },
    { "signature-input": "abc" },
    { "transfer-encoding": "chunked" },
    { "content-range": "bytes 0-8/20" },
    { "content-type": "text/html;charset=GBK" },
  ]) {
    const res = new Response(html, { headers: { "content-type": "text/html", ...headers } });
    assert.equal(siteBarResponse({}, res, html.length, { disabled: false }), res);
    assert.equal(await res.text(), html);
  }
  for (const size of [null, undefined, 0, 25 * 1024 * 1024 + 1]) {
    const res = new Response(html, { headers: { "content-type": "text/html" } });
    assert.equal(siteBarResponse({}, res, size, { disabled: false }), res);
    assert.equal(await res.text(), html);
  }
});

test("preserves no-store when present and otherwise uses private, no-cache with Vary: Cookie", async () => {
  if (typeof HTMLRewriter === "undefined") {
    if (process.env.KRUN_REQUIRE_HTML_REWRITER === "1") {
      assert.fail("HTMLRewriter is required when KRUN_REQUIRE_HTML_REWRITER=1");
    }
    return;
  }
  const html = "<html><body>hello</body></html>";
  const pub = new Response(html, {
    headers: { "content-type": "text/html", "cache-control": "public, max-age=300", etag: '"v1"' },
  });
  const outPub = siteBarResponse({}, pub, html.length, { disabled: false });
  assert.equal(outPub.headers.get("cache-control"), "private, no-cache");
  assert.equal(outPub.headers.get("vary"), "Cookie");
  assert.equal(outPub.headers.get("etag"), null);

  const priv = new Response(html, {
    headers: { "content-type": "text/html", "cache-control": "private, no-store" },
  });
  const outPriv = siteBarResponse({}, priv, html.length, { disabled: false });
  assert.equal(outPriv.headers.get("cache-control"), "private, no-store");
  assert.equal(outPriv.headers.get("vary"), "Cookie");
});
