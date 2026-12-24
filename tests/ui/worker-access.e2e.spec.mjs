import { test, expect, request as playwrightRequest } from "@playwright/test";
import { randomUUID } from "node:crypto";
import { writeFile } from "node:fs/promises";
import { execFile } from "node:child_process";
import { promisify } from "node:util";
const runFile = promisify(execFile);

// Run against the isolated Go/PostgreSQL fixture in tests/objectbrowser with -access.
// Both the static console and API must be served from KRUN_UI_ORIGIN.
test.skip(
  !process.env.KRUN_ACCESS_E2E,
  "Use tests/ui/run-worker-access.sh for the isolated Access fixture",
);
test.use({ actionTimeout: 10_000 });
test("Access manages visitor rules, service tokens and sessions on the selected environment", async ({
  page,
  context,
  baseURL,
}, testInfo) => {
  const errors = [];
  page.on("pageerror", (e) => errors.push(e.message));
  await page.addInitScript(() => localStorage.setItem("krun.language", "zh-CN"));
  await page.goto("/?page=login");
  await page.getByRole("button", { name: "本地开发登录" }).first().click();
  await expect(page.getByRole("button", { name: "退出登录" })).toBeVisible();
  async function api(path, method = "GET", data) {
    const headers = { Origin: new URL(baseURL).origin };
    if (method !== "GET") {
      const csrf = await context.request.post("/api/auth/csrf", { headers });
      expect(csrf.ok()).toBe(true);
      headers["X-CSRF-Token"] = (await csrf.json()).csrf_token;
    }
    const response = await context.request.fetch(path, { method, headers, data });
    expect(response.ok(), method + " " + path + ": " + response.status()).toBe(true);
    return response.json();
  }
  const run = process.env.KRUN_ACCESS_SCREENSHOT ? "demo" : randomUUID().slice(0, 8);
  const org = await api("/api/v1/orgs", "POST", { name: "Access " + run });
  const organization = "/api/v1/orgs/" + org.id;
  const { workspace_id: account } = await api(organization + "/workspaces", "POST", {
    name: "Reports " + run,
  });
  const workspace = organization + "/workspaces/" + account;
  const worker = await api(workspace + "/workers", "POST", { name: "reports-" + run });
  await page.goto(
    "/?page=workspaces&workspace_resource=workers&workspace=" +
      org.id +
      "&account=" +
      account +
      "&resource=" +
      worker.id,
  );
  const tab = page.getByRole("tab", { name: "访问控制", exact: true });
  await tab.click();
  const panel = page.getByRole("tabpanel", { name: "访问控制" });
  await expect(panel.getByRole("alert")).toContainText("请先在路由与域名中选择 Worker 网络");
  const profiles = await api(workspace + "/workers/network-profiles");
  await api(workspace + "/workers/" + worker.id + "/network-profile", "PUT", {
    network_profile: profiles.items.find((profile) => profile.default)?.id || profiles.items[0].id,
    expected_revision: 0,
  });
  const path = workspace + "/workers/" + worker.id + "/environments/production/access";
  expect((await api(path)).mode).toBe("public");
  await panel.getByRole("button", { name: "重试" }).click();
  const save = panel.getByRole("button", { name: "保存访问策略" });
  await panel.getByRole("radio", { name: /指定规则/ }).check();
  await expect(panel.getByRole("checkbox", { name: "company-sso" })).toBeChecked();
  const allow = panel.getByRole("region", { name: "允许规则" });
  const exclude = panel.getByRole("region", { name: "排除规则" });
  await allow.getByRole("button", { name: "添加规则" }).click();
  await expect(save).toBeDisabled();
  await allow.getByPlaceholder("alice").fill("alice");
  await allow.getByRole("button", { name: "添加规则" }).click();
  await allow.getByRole("combobox", { name: "规则类型" }).last().selectOption("group");
  await allow.getByRole("textbox").last().fill("infra");
  await exclude.getByRole("button", { name: "添加规则" }).click();
  await exclude.getByRole("textbox").fill("guest");
  await panel.getByRole("textbox", { name: "放行路径" }).fill("/healthz\n/webhook/*");
  await panel.getByText("开发者集成", { exact: true }).click();
  await panel.getByRole("combobox", { name: "身份传递方式" }).selectOption("signed_jwt");
  await panel.getByRole("checkbox", { name: "groups" }).check();
  const notice = panel.getByText(/旧个人凭据将失效.*krun access token/);
  await expect(notice).toBeVisible();
  await save.click();
  await expect(notice).not.toBeVisible();
  await expect(save).toBeDisabled();
  await expect.poll(async () => (await api(path)).policy_version).toBe(2);
  const stored = await api(path);
  expect(stored.allow.map((rule) => rule.value)).toEqual(["alice", "infra"]);
  expect(stored.exclude[0].value).toBe("guest");
  expect(stored.identity_fields).toContain("groups");
  expect(stored.identity_delivery).toBe("signed_jwt");
  expect(stored.bypass_paths).toEqual(["/healthz", "/webhook/*"]);
  await page.reload();
  await expect(allow.getByRole("textbox").last()).toHaveValue("infra");
  await expect(panel.getByText("验签配置", { exact: true })).toBeVisible();

  if (process.env.KRUN_ACCESS_SCREENSHOT) {
    await page.setViewportSize({ width: 1420, height: 1410 });
    await tab.evaluate((tab) => {
      tab.scrollIntoView({ block: "start", behavior: "instant" });
      window.scrollBy({ top: -15, behavior: "instant" });
    });
    const targets = [
      tab,
      panel.getByRole("group", { name: "访问模式" }),
      allow,
      exclude,
      save,
      panel.getByRole("region", { name: "服务令牌" }),
    ];
    for (const [index, item] of targets.entries()) {
      await item.evaluate((element, number) => {
        const box = element.getBoundingClientRect();
        const marker = document.createElement("span");
        marker.className = "access-guide-marker";
        marker.textContent = String(number);
        marker.style.cssText =
          "position:fixed;z-index:1000;display:grid;place-items:center;border-radius:50%;width:24px;height:24px;font:bold 15px sans-serif;color:white;background:#175cd3;box-shadow:0 0 0 2px white;pointer-events:none;top:" +
          (box.top + 4) +
          "px;left:" +
          (box.left - 28) +
          "px";
        if (number === 1) {
          marker.style.top = box.bottom + 2 + "px";
          marker.style.left = box.left + box.width / 2 - 12 + "px";
        }
        document.body.append(marker);
      }, index + 1);
    }
    await page.screenshot({ path: process.env.KRUN_ACCESS_SCREENSHOT });
    await page
      .locator(".access-guide-marker")
      .evaluateAll((elements) => elements.forEach((e) => e.remove()));
  }
  await panel.getByText("验签配置", { exact: true }).click();
  await expect(panel.getByText(stored.aud, { exact: true })).toBeVisible();
  await page.setViewportSize({ width: 390, height: 650 });
  await page.evaluate(() => document.documentElement.classList.add("dark"));
  await expect(page.locator("html")).toHaveClass(/dark/);
  await expect
    .poll(() => page.evaluate(() => document.documentElement.scrollWidth))
    .toBeLessThanOrEqual(390);
  await panel.getByRole("textbox", { name: "令牌名称" }).fill("deploy-ci");
  await panel.getByRole("button", { name: "创建服务令牌" }).click();
  const dialog = page.getByRole("dialog");
  await expect(dialog).toContainText("CF-Access-Client-Secret");
  const secret = await dialog.locator("code").last().textContent();
  expect(!!secret).toBe(true);
  await page.keyboard.press("Escape");
  await expect(dialog).not.toBeVisible();
  const updated = await api(path);
  expect(updated.policy_version).toBe(stored.policy_version);
  expect(updated.service_tokens.length).toBe(1);
  expect(JSON.stringify(updated).includes(secret)).toBe(false);
  await panel.getByRole("button", { name: "撤销服务令牌" }).click();
  await dialog.getByRole("button", { name: "确认", exact: true }).click();
  await expect.poll(async () => !!(await api(path)).service_tokens[0].revoked_at).toBe(true);
  expect((await api(path)).policy_version).toBe(stored.policy_version);
  await expect(panel.getByText("v" + stored.policy_version, { exact: true })).toBeVisible();
  for (const label of ["刷新访问凭据", "强制重新认证"]) {
    await panel.getByRole("button", { name: label }).click();
    await dialog.getByRole("button", { name: "确认", exact: true }).click();
    await expect(dialog).not.toBeVisible();
    await expect(panel.getByRole("button", { name: label })).toBeEnabled();
  }
  await allow.getByRole("textbox").last().fill("new-group");
  await api(path + "/revoke", "POST", { mode: "revoke" });
  await save.click();
  await expect(panel.getByRole("alert")).toContainText("策略已变化");
  await expect(allow.getByRole("textbox").last()).toHaveValue("new-group");
  await panel.getByRole("button", { name: "加载最新配置" }).click();
  await expect(allow.getByRole("textbox").last()).toHaveValue("infra");
  await panel.getByRole("radio", { name: /公开/ }).check();
  await save.click();
  await dialog.getByRole("button", { name: "取消" }).click();
  expect((await api(path)).mode).toBe("restricted");
  // Use a scoped machine credential against the same server, not a browser session.
  const createKey = (name, actions) =>
    api(workspace + "/api-keys", "POST", {
      name,
      expires_in: 3600,
      policy: {
        schema_version: 1,
        statements: [
          {
            effect: "allow",
            resource: { kind: "worker", ids: [worker.id] },
            actions,
            conditions: { environments: ["production"] },
          },
        ],
      },
    });
  // A management call returns the policy. Check that write-only keys cannot
  // read the member list via revoke or change the version on denied requests.
  const initialVersion = (await api(path)).policy_version;
  for (const scope of ["manage", "read"]) {
    const result = await createKey("Access " + scope, ["worker.access." + scope]);
    const client = await playwrightRequest.newContext({
      baseURL,
      extraHTTPHeaders: { Authorization: "Bearer " + result.key },
    });
    try {
      const get = await client.get(path);
      expect(get.status()).toBe(scope === "read" ? 200 : 403);
      if (scope === "read") expect((await get.json()).can_manage).toBe(false);
      const revoke = await client.post(path + "/revoke", { data: { mode: "revoke" } });
      expect(revoke.status()).toBe(403);
      expect(await revoke.text()).not.toContain("alice");
      expect((await api(path)).policy_version).toBe(initialVersion);
    } finally {
      await client.dispose();
    }
  }
  const keyResult = await createKey("Access integration", [
    "worker.access.read",
    "worker.access.manage",
  ]);
  expect(!!keyResult.key).toBe(true);
  const cliPath = testInfo.outputPath("krun");
  await runFile("go", ["build", "-o", cliPath, "./cmd/krun"]);
  const cli = async (...args) => {
    const { stdout } = await runFile(
      cliPath,
      [
        "--no-update-check",
        "--profile",
        testInfo.outputPath("cli.yaml"),
        "access",
        ...args,
        "--worker",
        org.id + "/workspaces/" + account + "/workers/" + worker.id,
        "--env",
        "production",
      ],
      {
        env: { ...process.env, KRUN_ENDPOINT: baseURL, KRUN_TOKEN: keyResult.key },
      },
    );
    return JSON.parse(stdout);
  };
  const initial = await cli("get");
  const filename = testInfo.outputPath("access.json");
  await writeFile(
    filename,
    JSON.stringify({
      ...initial,
      session_duration: "1h",
      bypass_paths: [...initial.bypass_paths, "/readyz"],
    }),
  );
  const next = await cli("set", "--file", filename);
  expect(next.policy_version).toBe(initial.policy_version + 1);
  expect(next.session_duration).toBe("1h");
  expect(next.bypass_paths).toEqual(["/healthz", "/webhook/*", "/readyz"]);
  expect(next.allow).toEqual(initial.allow);
  expect(next.exclude).toEqual(initial.exclude);
  const machine = await cli("service-tokens", "create", "--name", "test", "--ttl", "2h");
  expect(!!machine.client_secret).toBe(true);
  expect((await cli("get")).policy_version).toBe(next.policy_version);
  const list = await cli("service-tokens", "list");
  expect(list.items.some((t) => t.client_id === machine.client_id)).toBe(true);
  expect(JSON.stringify(list).includes(machine.client_secret)).toBe(false);
  const revoked = await cli("service-tokens", "revoke", "--client-id", machine.client_id);
  expect(revoked.policy_version).toBe(next.policy_version);
  const reauthenticated = await cli("revoke", "--reauthenticate");
  expect(reauthenticated.policy_version).toBe(next.policy_version + 1);
  expect(reauthenticated.reauth_after_ms).toBeGreaterThan(next.reauth_after_ms ?? 0);
  expect(errors).toEqual([]);
});
