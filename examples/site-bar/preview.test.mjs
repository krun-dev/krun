import { test } from "node:test";
import assert from "node:assert/strict";
import { mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { pathToFileURL } from "node:url";
import { chromium, expect } from "@playwright/test";
import { preview } from "./preview.mjs";

test("workerd and Chromium respect platform, Worker and host settings", async (t) => {
  const dir = await mkdtemp(join(tmpdir(), "krun-sites-"));
  t.after(() => rm(dir, { recursive: true, force: true }));
  const root = pathToFileURL(dir + "/");
  const html = await readFile(new URL("./public/index.html", import.meta.url), "utf8");
  const save = async (text) => writeFile(join(dir, "index.html"), text);
  await save(html);
  const policy = { enabled: true, auto_hide_seconds: 30 };
  const port = Number(process.env.TEST_PORT || 24638);
  const site = { root, policy: () => policy };
  const stop = await preview(
    [
      { ...site, name: "A" },
      { ...site, name: "B", hostname: "localhost" },
    ],
    port,
  );
  t.after(stop);
  const a = "http://127.0.0.1:" + port + "/",
    b = "http://localhost:" + (port + 1) + "/";
  assert.equal(await (await fetch(a)).text(), html);
  const browser = await chromium.launch();
  t.after(() => browser.close());
  const context = await browser.newContext({ viewport: { width: 390, height: 720 } });
  const page = await context.newPage();
  const errors = [];
  page.on("pageerror", (e) => errors.push(e.message));
  const bar = page.locator("div[data-krun-site-bar]");
  const navigate = async (url, show) => {
    const response = await page.goto(url);
    const body = await response.text();
    assert.equal(body.includes("data-krun-site-bar-loader"), show);
    if (show) {
      await expect(bar).toBeVisible();
      assert.equal(
        body.replace(/<script data-krun-site-bar-loader>[\s\S]*?<\/script>/, ""),
        await readFile(join(dir, "index.html"), "utf8"),
      );
    } else {
      await expect(bar).toBeHidden();
      assert.equal(body, await readFile(join(dir, "index.html"), "utf8"));
    }
  };
  await navigate(a, true);
  await page.keyboard.press("Tab");
  await page.keyboard.press("Tab");
  await page.keyboard.press("Enter");
  await expect(bar).toBeHidden();
  const [cookie] = await context.cookies();
  assert.equal(cookie.name, "__Host-krun-site-bar");
  assert.equal(cookie.domain, "127.0.0.1");
  assert.equal(cookie.path, "/");
  assert.ok(cookie.secure);
  await navigate(a, false);
  await navigate(b, true);
  policy.enabled = false;
  await navigate(b, false);
  policy.enabled = true;
  policy.globally_disabled = true;
  await navigate(b, false);
  policy.globally_disabled = false;
  await navigate(a, false);
  await context.clearCookies();
  policy.auto_hide_seconds = 1;
  await save(
    html.replace(
      "<body>",
      '<body><div data-krun-site-bar hidden></div><script>document.title="ready"</script>',
    ),
  );
  await navigate(a, true);
  assert.equal(await page.title(), "ready");
  await expect(bar).toBeHidden({ timeout: 4000 });
  assert.deepEqual(await context.cookies(), []);
  await navigate(a, true);
  for (const text of [
    html.replace(
      "<head>",
      '<head><meta http-equiv="Content-Security-Policy" content="script-src self">',
    ),
    html.replace("<main>", '<header class="krun-bar">KRUN</header><main>'),
    html.replace("</body>", ""),
  ]) {
    await save(text);
    await navigate(a, false);
  }
  await save(
    html.replace(
      "<main>",
      '<header style="position:fixed;inset:0 0 auto;height:52px">Site navigation</header><main>',
    ),
  );
  await page.goto(a);
  await expect(bar).toHaveCount(0);
  assert.deepEqual(errors, []);
});
