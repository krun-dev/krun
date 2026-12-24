import { test, expect } from "@playwright/test";

const guide = "/docs/guides/workers-hostnames.html";

test("wide guides keep navigation labels and the title on one line", async ({ page }) => {
  await page.setViewportSize({ width: 2560, height: 1280 });
  await page.goto(guide);
  await expect(page.locator("[data-doc-copy]")).toBeVisible();
  const label = page.locator('.sidebar-content a[aria-current="page"] > span').first();
  await expect(label).toBeVisible();
  expect(await label.evaluate((el) => el.getClientRects().length)).toBe(1);
  const title = page.locator("main h1");
  expect(
    await title.evaluate((el) => el.offsetHeight / parseFloat(getComputedStyle(el).lineHeight)),
  ).toBeCloseTo(1, 1);

  const article = await page.locator(".sl-markdown-content").boundingBox();
  const toc = await page.locator(".krun-inline-toc").boundingBox();
  expect(article.width).toBeGreaterThan(1000);
  expect(toc.x).toBeGreaterThan(article.x + article.width);
  expect(toc.x + toc.width).toBeLessThanOrEqual(2560);
});

test("a heading link clears the last character and jumps to its section", async ({ page }) => {
  await page.goto(guide);
  const section = page.locator(".sl-heading-wrapper.level-h2").first();
  const link = section.locator(".sl-anchor-link");
  await section.hover();
  await expect(link).toHaveCSS("opacity", "1");
  const end = await section.locator("h2").evaluate((heading) => {
    const range = document.createRange();
    range.selectNodeContents(heading);
    return Array.from(range.getClientRects()).at(-1).right;
  });
  const icon = await link.locator("svg").boundingBox();
  expect(icon.x).toBeGreaterThan(end);
  await link.click();
  expect(decodeURIComponent(new URL(page.url()).hash)).toBe(await link.getAttribute("href"));
});
