import { test, expect } from "@playwright/test";

test("quick start is public and uses the current origin", async ({ page, context }) => {
  await context.grantPermissions(["clipboard-read", "clipboard-write"]);
  const apiRequests = [];
  page.on("request", (request) => {
    if (new URL(request.url()).pathname.startsWith("/api/")) apiRequests.push(request.url());
  });
  const response = await page.goto("/docs/");
  expect(response.headers()["content-type"]).toContain("text/html");
  await expect(page.getByRole("heading", { name: "Quick Start" })).toBeVisible();
  await expect(page.getByRole("heading", { name: "1. 编写第一个 Worker" })).toBeVisible();
  await expect(page.getByRole("link", { name: "查看原文" })).toHaveAttribute(
    "href",
    "/docs/index.md.txt",
  );
  await expect(page.getByRole("link", { name: "LLM 文档索引" })).toHaveAttribute(
    "href",
    "/docs/llms.txt",
  );
  await page.getByRole("button", { name: "复制 Markdown" }).click();
  await expect(page.getByRole("button", { name: "已复制" })).toBeVisible();
  const markdown = await page.evaluate(() => navigator.clipboard.readText());
  expect(markdown).toContain(`${new URL(page.url()).origin}/docs/guides/component-workers.html`);
  expect(markdown).toContain("krun 是一个自托管应用平台");
  expect(markdown).toContain("npx wrangler@4.173.1 deploy --dry-run");
  expect((await page.request.get("/docs/llms.txt")).status()).toBe(200);
  await expect(
    page
      .getByRole("navigation", { name: "主要" })
      .getByRole("link", { name: "基础概念", exact: true }),
  ).toHaveAttribute("href", "/docs/guides/concepts.html");
  const view = await page.request.get("/docs/index.md.txt");
  expect(view.headers()["content-type"]).toContain("text/plain");
  const raw = await page.request.get("/docs/index.md");
  expect(raw.status()).toBe(200);
  expect(view.status()).toBe(200);
  const text = (await raw.text()).trim();
  expect(text).toMatch(/^# Quick Start/);
  expect(text).not.toContain("{{KRUN_ORIGIN}}");
  expect((await view.text()).trim()).toBe(text);
  expect(markdown.trim()).toBe(text.replaceAll("](/", `](${new URL(page.url()).origin}/`));
  expect(markdown).not.toContain("{{KRUN_ORIGIN}}");
  await expect(page.locator(".sl-markdown-content")).toContainText("给编码 Agent");
  expect(apiRequests).toEqual([]);
  await page.goto("/docs/index.md.txt");
  await expect(page.locator("body")).toContainText("krun 是一个自托管应用平台");
});

test("documents remain readable without JavaScript", async ({ browser }) => {
  const context = await browser.newContext({ javaScriptEnabled: false });
  const page = await context.newPage();
  await page.goto("/docs/");
  await expect(page.getByRole("heading", { name: "1. 编写第一个 Worker" })).toBeVisible();
  await page
    .getByRole("navigation", { name: "主要" })
    .getByRole("link", { name: "基础概念", exact: true })
    .click();
  await expect(page.getByRole("heading", { name: "组织与权限" })).toBeVisible();
  await context.close();
});

test("Starlight works with the control plane content security policy", async ({
  page,
  context,
}) => {
  const violations = [];
  page.on("console", (message) => {
    if (message.type() === "error" && message.text().includes("Content Security Policy")) {
      violations.push(message.text());
    }
  });
  await context.grantPermissions(["clipboard-read", "clipboard-write"]);
  await page.route("**/docs/", async (route) => {
    const response = await route.fetch();
    const policy = response.headers()["content-security-policy"];
    if (policy) {
      expect(policy).toMatch(/(?:^|;)\s*script-src 'self'\s*(?:;|$)/);
      expect(policy).toMatch(/(?:^|;)\s*style-src 'self'\s*(?:;|$)/);
      await route.fulfill({ response });
      return;
    }
    // A static preview has no Go middleware. Mirror its exact image exception.
    const config = await page.request.get("/docs/internal-docs/community.json");
    let images = "'self' data:";
    if (config.ok() && config.headers()["content-type"]?.includes("application/json")) {
      const { image } = await config.json();
      expect(image).toMatch(
        /^https:\/\/[a-zA-Z0-9.-]+(?:\/[a-zA-Z0-9_-]+)+\.(?:jpg|jpeg|png|webp)$/,
      );
      images += " " + image;
    }
    await route.fulfill({
      response,
      headers: {
        ...response.headers(),
        "content-security-policy": `default-src 'self'; script-src 'self'; style-src 'self'; img-src ${images}; connect-src 'self'; frame-ancestors 'none'; base-uri 'self'; form-action 'self'`,
      },
    });
  });
  await page.goto("/docs/");
  await expect(page.getByRole("heading", { name: "1. 编写第一个 Worker" })).toBeVisible();
  await page.getByRole("button", { name: "复制 Markdown" }).click();
  await expect(page.getByRole("button", { name: "已复制" })).toBeVisible();
  const content = await page.evaluate(() => navigator.clipboard.readText());
  expect(content).toContain(`${new URL(page.url()).origin}/docs/guides/component-workers.html`);
  await expect(page.getByRole("button", { name: /搜索/ })).toHaveCount(0);
  await page.keyboard.press("ControlOrMeta+k");
  await expect(page.getByRole("dialog", { name: "搜索" })).toHaveCount(0);
  const community = page.locator(".docs-community img");
  if (await community.count()) {
    await community.scrollIntoViewIfNeeded();
    await community.evaluate((image) => image.decode());
  }
  expect(violations).toEqual([]);
});

test("mobile navigation and markdown actions are available", async ({ browser }) => {
  const context = await browser.newContext({ viewport: { width: 390, height: 844 } });
  const page = await context.newPage();
  await page.goto("/docs/");
  await expect(page.getByRole("link", { name: "查看原文" })).toBeVisible();
  await expect(page.getByRole("button", { name: /搜索/ })).toHaveCount(0);
  await page.getByRole("button", { name: /菜单/ }).click();
  await expect(
    page
      .getByRole("navigation", { name: "主要" })
      .getByRole("link", { name: "基础概念", exact: true }),
  ).toBeVisible();
  await context.close();
});

test("Worker guide screenshots load in the document and in the image preview", async ({ page }) => {
  await page.goto("/docs/guides/component-workers.html");
  const screenshots = page.locator(".sl-markdown-content img");
  await expect(screenshots.first()).toBeAttached();
  const preview = page.getByRole("dialog", { name: "图片预览" });
  for (const screenshot of await screenshots.all()) {
    await screenshot.scrollIntoViewIfNeeded();
    const width = await screenshot.evaluate(async (image) => {
      await image.decode();
      return image.naturalWidth;
    });
    expect(width).toBeGreaterThan(0);
    await screenshot.click();
    await expect(preview).toBeVisible();
    const previewWidth = await preview.locator("img").evaluate(async (image) => {
      await image.decode();
      return image.naturalWidth;
    });
    expect(previewWidth).toBeGreaterThan(0);
    await preview.getByRole("button", { name: "关闭图片预览" }).click();
    await expect(preview).toBeHidden();
  }
});
