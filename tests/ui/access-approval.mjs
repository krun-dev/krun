// Driven by TestAccessApprovalBrowser with a loopback HTTPS server and a local IdP.
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { chromium } from "@playwright/test";

const [first, repeat] = JSON.parse(readFileSync(0, "utf8"));
const browser = await chromium.launch({ channel: process.env.KRUN_TEST_BROWSER_CHANNEL });
try {
  const page = await browser.newPage({ ignoreHTTPSErrors: true });
  page.setDefaultTimeout(10000);
  for (const [start, path] of [
    [first, "/cdn-cgi/access/callback/company"],
    [repeat, "/cdn-cgi/access/login"],
  ]) {
    const origin = new URL(start).origin;
    await page.goto(start);
    assert.equal(new URL(page.url()).pathname, path);
    const approval = page.waitForResponse(origin + "/cdn-cgi/access/approve");
    await page.getByRole("button", { name: "确认授权" }).click();
    const response = await approval;
    assert.equal(response.status(), 303);
    const request = response.request();
    assert.equal(await request.headerValue("origin"), origin);
    assert.equal(await request.headerValue("referer"), origin + "/");
    await page.waitForURL((url) => url.hostname === "127.0.0.1" && url.pathname === "/callback");
  }
} finally {
  await browser.close();
}
