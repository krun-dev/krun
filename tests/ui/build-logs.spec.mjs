import { test, expect } from "@playwright/test";
import { createServer } from "vite";

// The shared transport is a TypeScript module, absent from the static console.
let server;
test.beforeAll(async () => {
  server = await createServer({ server: { host: "127.0.0.1", port: 0, hmr: false } });
  await server.listen();
});
test.afterAll(async () => {
  await server?.close();
});

test("build logs stay inline and use the poll interval until completion", async ({ page }) => {
  const origin = server.resolvedUrls.local[0];
  const path = "/api/v1/orgs/org/workspaces/ws/workers/svc/builds/build/logs";
  const download = "https://logs.example.test/build.txt";
  const requests = [];
  let downloads = 0;
  await page.route(download, async (route) => {
    downloads++;
    await route.abort();
  });
  await page.route("**/api/**", async (route) => {
    const request = route.request();
    const url = new URL(request.url());
    if (url.pathname !== path) {
      await route.fulfill({ status: 401, json: { error: { code: "UNAUTHENTICATED" } } });
      return;
    }
    requests.push([request.method(), url.href]);
    const running = requests.length === 1;
    await route.fulfill({
      json: {
        state: running ? "building" : "succeeded",
        log: running ? "building\n" : "building\nfinished\n",
        download_url: download,
      },
      headers: running ? { "X-Log-Poll-Interval": "10" } : {},
    });
  });
  await page.goto(origin);
  const read = () =>
    page.evaluate(async (path) => {
      const { readBuildLog } = await import("/src/lib/build-logs.ts");
      return readBuildLog(path);
    }, path);
  expect(await read()).toEqual({ state: "building", log: "building\n", pollSeconds: 10 });
  expect(await read()).toEqual({
    state: "succeeded",
    log: "building\nfinished\n",
    pollSeconds: null,
  });
  const expected = ["GET", new URL(path + "?inline=true", origin).href];
  expect(requests).toEqual([expected, expected]);
  expect(downloads).toBe(0);
});
