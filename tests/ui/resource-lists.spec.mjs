import { test, expect } from "@playwright/test";
import { randomUUID } from "node:crypto";

// Exercise the static console and real Go/PostgreSQL APIs through one origin.
test("Workers and R2 lists search across pages and keep details addressable", async ({
  page,
  context,
  baseURL,
}) => {
  const errors = [];
  page.on("pageerror", (error) => errors.push(error.message));
  await page.addInitScript(() => localStorage.setItem("krun.language", "zh-CN"));
  async function api(path, method = "GET", data) {
    const headers = { origin: new URL(baseURL).origin };
    if (method !== "GET") {
      const token = await context.request.post("/api/auth/csrf", { headers });
      expect(token.ok()).toBeTruthy();
      headers["X-CSRF-Token"] = (await token.json()).csrf_token;
    }
    const response = await context.request.fetch(path, { method, headers, data });
    expect(response.ok(), await response.text()).toBeTruthy();
    return response.json();
  }
  await page.goto("/?page=login");
  await page
    .getByRole("button", { name: /本地开发登录|kind 开发登录/ })
    .first()
    .click();
  await expect(page.getByRole("button", { name: "退出登录" })).toBeVisible();
  const run = randomUUID().slice(0, 8);
  const org = await api("/api/v1/orgs", "POST", { name: "List UI " + run });
  const organization = "/api/v1/orgs/" + org.id;
  const { workspace_id: account } = await api(organization + "/workspaces", "POST", {
    name: "Worker " + run,
  });
  const base = organization + "/workspaces/" + account;
  const profiles = await api(base + "/workers/network-profiles");
  const profile = profiles.items.find((item) => item.default)?.id || profiles.items[0].id;
  const resources = { workers: [], buckets: [] };
  for (let index = 0; index < 33; index++) {
    const suffix = String(index).padStart(2, "0");
    const service = await api(base + "/workers", "POST", {
      name: "list-worker-" + run + "-" + suffix,
    });
    await api(base + "/workers/" + service.id + "/network-profile", "PUT", {
      network_profile: profile,
      expected_revision: 0,
    });
    resources.workers.push(service);
    const { result } = await api(
      "/api/v1/cloudflare/client/v4/accounts/" + account + "/r2/buckets",
      "POST",
      { name: "list-images-" + suffix },
    );
    resources.buckets.push(await api(base + "/buckets/" + result.name));
  }
  for (const kind of ["workers", "buckets"]) {
    const back = kind === "workers" ? "返回Worker列表" : "返回桶列表";
    const rows = page.locator("tbody tr");
    const search = page.getByRole("textbox", { name: "搜索名称或 ID", exact: true });
    const previous = page.getByRole("button", { name: "上一页", exact: true });
    const next = page.getByRole("button", { name: "下一页", exact: true });
    const list = new URLSearchParams({
      page: "workspaces",
      workspace_resource: kind,
      workspace: org.id,
      workspace_filter: account,
    });
    await page.goto("/?" + list);
    await expect(rows).toHaveCount(30);
    await expect(page.getByRole("columnheader", { name: "创建时间", exact: true })).toBeVisible();
    await expect(previous).toBeDisabled();
    const firstName = await rows.first().getByRole("link").innerText();
    const first = resources[kind].find((item) => item.name === firstName);
    expect(first).toBeTruthy();

    await next.click();
    await expect(rows).toHaveCount(3);
    await expect(next).toBeDisabled();
    const lastName = await rows.last().getByRole("link").innerText();
    const last = resources[kind].find((item) => item.name === lastName);
    expect(last).toBeTruthy();

    // Search from page two for an ID on page one, then find a page-two item by name.
    const firstID = kind === "workers" ? first.locator || first.id : first.id;
    await search.fill(firstID.toUpperCase());
    await expect(rows).toHaveCount(1);
    await expect(rows).toContainText(first.name);
    await search.clear();
    await expect(rows).toHaveCount(30);
    await expect(previous).toBeDisabled();
    await search.fill(last.name.toUpperCase());
    await expect(rows).toHaveCount(1);
    await rows.getByRole("link", { name: last.name, exact: true }).click();
    await expect(page.getByRole("heading", { name: last.name, exact: true })).toBeVisible();
    const detail = new URL(page.url()).searchParams;
    expect(detail.get("account")).toBe(account);
    expect(detail.get("resource")).toBe(kind === "workers" ? last.locator || last.id : last.id);
    await page.reload();
    await expect(page.getByRole("heading", { name: last.name, exact: true })).toBeVisible();
    const created = page.locator("main time").first();
    await expect(created).toBeVisible();
    expect(Date.parse(await created.getAttribute("datetime"))).toBe(Date.parse(last.created_at));
    await page.getByRole("button", { name: back, exact: true }).click();
    await expect(rows).toHaveCount(30);
    expect(new URL(page.url()).searchParams.get("workspace_filter")).toBe(account);

    await search.fill("no-such-resource");
    await expect(page.getByText("没有匹配结果", { exact: true })).toBeVisible();
    await search.clear();
    await expect(rows).toHaveCount(30);
    await page.setViewportSize({ width: 390, height: 844 });
    await expect(search).toBeVisible();
    await next.click();
    await expect(rows).toHaveCount(3);
    await expect(rows.getByRole("link", { name: last.name, exact: true })).toBeVisible();
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(
      true,
    );
    await previous.click();
    await expect(rows).toHaveCount(30);
    await page.setViewportSize({ width: 1440, height: 1000 });
  }
  expect(errors).toEqual([]);
});
