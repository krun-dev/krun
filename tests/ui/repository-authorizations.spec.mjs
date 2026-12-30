import { test, expect } from "@playwright/test";
import { createServer } from "node:http";
import { readFile } from "node:fs/promises";
import { extname, resolve } from "node:path";

let server;
let origin;
const base = "/api/v1/orgs/org-repos";


test.beforeAll(async () => {
  const root = resolve("dist/console");
  server = createServer(async (request, response) => {
    const path = new URL(request.url, "http://localhost").pathname;
    const file = resolve(root, path === "/" ? "index.html" : path.slice(1));
    if (!file.startsWith(root + "/")) {
      response.writeHead(404).end();
      return;
    }
    try {
      const body = await readFile(file);
      const types = { ".html": "text/html", ".js": "text/javascript", ".css": "text/css" };
      response.writeHead(200, { "Content-Type": types[extname(file)] || "application/octet-stream" });
      response.end(body);
    } catch {
      response.writeHead(404).end();
    }
  });
  await new Promise((done) => server.listen(0, "127.0.0.1", done));
  origin = `http://127.0.0.1:${server.address().port}`;
});
test.afterAll(async () => {
  await new Promise((done) => server.close(done));
});

async function fixture(page, initialStatus, provider = "gitlab", systemAdmin = false, options = {}) {
  const github = provider === "github";
  const resourceBase = options.workspace ? base + "/workspaces/ws-repos" : base;
  const worker = resourceBase + "/workers/worker-repos";
  const endpoint = resourceBase + "/worker-repositories/" + provider;
  const authorize = github ? "https://github.com/login/oauth/authorize" : "https://gitlab.example.com/oauth/authorize";
  const state = { status: initialStatus, revoked: false, lists: 0, binding: null };
  const environment = {
    name: "production",
    enabled: true,
    domains: [],
    hosts: [],
    configuration_revision: 1,
    deployment_revision: 0,
  };
  const errors = [];
  page.on("pageerror", (error) => errors.push(error.message));
  await page.addInitScript(() => localStorage.setItem("krun.language", "zh-CN"));
  await page.route(authorize, async (route) => {
    if (options.denied) {
      await route.fulfill({
        status: 302,
        headers: { location: origin + "/?page=git-authorizations&workspace=org-repos&repository_status=error&error=WORKER_REPOSITORY_OAUTH_DENIED&repository_resume=fixture-resume" },
      });
      return;
    }
    state.status = "connected";
    state.revoked = false;
    await route.fulfill({
      status: 302,
      headers: {
        location: origin + `/?page=workspaces&workspace_resource=workers&workspace=org-repos&repository_status=connected&repository_provider=${provider}&repository_resume=fixture-resume`,
      },
    });
  });
  await page.route("**/api/**", async (route) => {
    const request = route.request();
    const path = new URL(request.url()).pathname.replace("/orgs/team/", "/orgs/org-repos/");
    let status = 200;
    let json = { items: [] };
    if (path === "/api/auth/me") {
      json = { user: { user_id: "repo-user", name: "Repository tester" }, workers_configured: true, revision: 1, system_admin: systemAdmin };
    } else if (path === "/api/auth/providers") {
      json = { providers: [], development: false };
    } else if (path === "/api/auth/csrf") {
      json = { csrf_token: "fixture" };
    } else if (path === "/api/v1/orgs") {
      const items = [{ id: "org-repos", name: "Repositories", short_name: options.shortName, revision: 1 }];
      if (systemAdmin) items.push({ id: "org-current", name: "Current", revision: 1 });
      json = { items };
    } else if (path === "/api/v1/me/workspaces") {
      json = { items: options.workspace ? [{ workspace_id: "ws-repos", organization_id: "org-repos", name: "Orders" }] : options.otherWorkspaces || [] };
    } else if (path.endsWith("/permissions")) {
      json = { organization_id: "org-repos", actions: { "organization.read": true, "worker.list": true, "workspace.create": Boolean(options.canCreate) }, revision: 1 };
    } else if (path === resourceBase + "/workers") {
      json = { items: [{ id: "worker-repos", name: "edge-api", environments: [environment] }] };
    } else if (path === worker + "/builds" || path === worker + "/environments/production/history") {
      json = { items: [], total_count: 0, version_count: 0 };
    } else if (path === worker + "/overview") {
      json = { builds: [], versions: {}, environments: [{ environment, history: [] }], operations: [] };
    } else if (path === worker + "/repository") {
      if (request.method() === "PUT") state.binding = request.postDataJSON();
      json = { source: state.binding?.source ?? null, revision: state.binding ? 2 : 1 };
    } else if (path === worker + "/domains") {
      json = { selected: [], catalog: [], revision: 1, network_profile: {} };
    } else if (path === resourceBase + "/workers/repository-providers") {
      json = {
        items: [{
          id: provider, name: github ? "GitHub" : "公司 GitLab", type: provider, oauth: true,
          base_url: github ? "https://github.com" : "https://gitlab.example.com",
          install_url: github ? "https://github.com/apps/example/installations/new" : undefined,
          connected: state.status === "connected",
          authorization_status: state.status,
        }],
      };
    } else if (path === endpoint + "/connect") {
      json = { authorization_url: authorize, organization_id: "org-repos", resume_key: "fixture-resume" };
    } else if (path === endpoint + "/repositories") {
      state.lists++;
      if (state.revoked) {
        state.status = "reconnect_required";
        status = 409;
        json = { error: { code: "WORKER_REPOSITORY_RECONNECT_REQUIRED", message: "仓库授权已过期，请重新授权。" } };
      } else {
        json = { items: [{ name: "platform/edge-api", private: true }], has_more: false };
      }
    }
    await route.fulfill({ status, json });
  });
  return { state, errors };
}

test("repository authorization is checked on demand and can be restored from personal settings", async ({ page }) => {
  const { state, errors } = await fixture(page, "connected");
  await page.clock.install();
  await page.goto(origin + "/?workspace=org-repos&page=git-authorizations");
  await expect(page.getByRole("heading", { name: "Git 仓库授权" })).toBeVisible();
  await expect(page.getByText("已授权", { exact: true })).toBeVisible();
  await page.clock.fastForward(5 * 60_000);
  await expect(page.getByText("请联系组织管理员创建工作空间并授予访问权限。")).toBeVisible();
  await expect(page.getByRole("link", { name: "创建工作空间" })).toHaveCount(0);
  expect(state.lists).toBe(0);
  state.revoked = true;
  await page.getByRole("button", { name: "验证授权" }).click();
  await expect(page.getByText("需要重新授权", { exact: true })).toBeVisible();
  expect(state.lists).toBe(1);
  await page.getByRole("button", { name: "重新授权", exact: true }).click();
  await expect(page).toHaveURL(/page=git-authorizations/);
  await expect(page.getByText("已授权", { exact: true })).toBeVisible();
  expect(errors).toEqual([]);
});

for (const platform of [false, true]) {
  test(`repository OAuth returns to the original Worker in ${platform ? "platform management" : "the organization"}`, async ({ page }) => {
    const { state, errors } = await fixture(page, "not_connected", "gitlab", platform);
    const entry = platform
      ? "/?view=system&page=workers&workspace=org-current&inventory_org=org-repos&inventory_resource=worker-repos&worker_tab=source"
      : "/?workspace=org-repos&page=workers&worker=worker-repos&worker_tab=source";
    await page.goto(origin + entry);
    await page.getByRole("combobox", { name: "仓库平台" }).selectOption("gitlab");
    await page.getByRole("button", { name: "连接账号", exact: true }).click();
    const picker = page.getByRole("dialog", { name: "选择已授权仓库" });
    await expect(picker).toBeVisible();
    await expect(page).toHaveURL(platform ? /inventory_resource=worker-repos/ : /worker=worker-repos/);
    if (platform) {
      await expect(page).toHaveURL(/view=system/);
      await expect(page).toHaveURL(/workspace=org-current/);
    }
    await picker.getByRole("button", { name: /platform\/edge-api/ }).click();
    await expect(page.getByLabel("仓库地址")).toHaveValue("platform/edge-api");
    await page.getByRole("button", { name: "保存仓库配置", exact: true }).click();
    await expect.poll(() => state.binding).toMatchObject({
      source: { provider_id: "gitlab", repository: "platform/edge-api" },
      expected_revision: 1,
      use_authorization: true,
    });
    expect(errors).toEqual([]);
  });
}

test("GitHub installation is only offered in repository picker help", async ({ page }) => {
  const { state, errors } = await fixture(page, "connected", "github");
  const install = page.getByRole("link", { name: "安装 GitHub App 或调整仓库范围" });

  await page.goto(origin + "/?workspace=org-repos&page=git-authorizations");
  await expect(page.getByRole("heading", { name: "GitHub" })).toBeVisible();
  await expect(page.getByRole("link", { name: /GitHub App/ })).toHaveCount(0);

  await page.goto(origin + "/?workspace=org-repos&page=workers&worker=worker-repos&worker_tab=source");
  await page.getByRole("combobox", { name: "仓库平台" }).selectOption("github");
  await expect(page.getByRole("link", { name: /GitHub App/ })).toHaveCount(0);
  await page.getByRole("button", { name: "选择已授权仓库" }).click();
  await expect(page.getByRole("button", { name: /platform\/edge-api/ })).toBeVisible();
  await expect(install).toBeHidden();
  await page.getByText("找不到仓库？", { exact: true }).click();
  await expect(install).toHaveAttribute("href", "https://github.com/apps/example/installations/new");
  await page.getByRole("button", { name: "刷新仓库列表" }).click();
  await expect(page.getByRole("button", { name: /platform\/edge-api/ })).toBeVisible();
  expect(state.lists).toBe(2);
  expect(errors).toEqual([]);
});

test("expired repository authorization explains how to reconnect", async ({ page }) => {
  await fixture(page, "not_connected");
  await page.goto(
    origin + "/?workspace=org-repos&page=git-authorizations&repository_status=error&error=WORKER_REPOSITORY_STATE_INVALID",
  );
  await expect(
    page.getByText("仓库授权请求已失效，请返回 Git 仓库授权页面重新连接，并在同一浏览器中完成授权。"),
  ).toBeVisible();
});

test("GitHub returns to personal settings by organization ID and offers workspace creation", async ({ page }) => {
  await fixture(page, "not_connected", "github", false, {
    shortName: "team",
    canCreate: true,
    otherWorkspaces: [{ workspace_id: "ws-other", organization_id: "org-other", name: "Other" }],
  });
  await page.goto(origin + "/?page=git-authorizations&workspace=team");
  await page.getByRole("button", { name: "连接 GitHub" }).click();
  await expect(page.getByText("仓库账号连接成功。")).toBeVisible();
  await expect(page.getByRole("heading", { name: "Git 仓库授权" })).toBeVisible();
  await expect(page.getByText("创建资源前，请先创建工作空间。")).toBeVisible();
  const params = new URL(page.url()).searchParams;
  expect(Object.fromEntries(params)).toEqual({ page: "git-authorizations", workspace: "team" });
  await page.getByRole("link", { name: "创建工作空间" }).click();
  await expect(page.getByRole("button", { name: "创建工作空间" })).toBeVisible();
  await expect(page).toHaveURL(/workspace=team/);
});

test("a callback without a saved return target uses the workspace Workers list", async ({ page }) => {
  await fixture(page, "connected", "github", false, { canCreate: true });
  await page.goto(origin + "/?page=workspaces&workspace_resource=workers&workspace=org-repos&repository_status=connected&repository_provider=github&repository_resume=unknown");
  await expect(page.getByRole("link", { name: "创建工作空间" })).toBeVisible();
  await expect(page).not.toHaveURL(/repository_/);
});

for (const provider of ["github", "gitlab"]) {
  test(`${provider} returns to the workspace Worker source and resumes selection`, async ({ page }) => {
    const { state, errors } = await fixture(page, "not_connected", provider, false, {
      workspace: true,
      shortName: "team",
    });
    await page.goto(origin + "/?page=workspaces&workspace=team&workspace_filter=ws-repos&workspace_resource=workers&account=ws-repos&resource=worker-repos&worker_tab=source&environment=production");
    await page.getByRole("combobox", { name: "仓库平台" }).selectOption(provider);
    await page.getByRole("button", { name: provider === "github" ? "连接 GitHub" : "连接账号", exact: true }).click();
    await expect(page.getByRole("button", { name: /platform\/edge-api/ })).toBeVisible();
    expect(Object.fromEntries(new URL(page.url()).searchParams)).toEqual({
      page: "workspaces", workspace: "team", workspace_resource: "workers",
      account: "ws-repos", workspace_filter: "ws-repos", resource: "worker-repos",
      worker_tab: "source", environment: "production",
    });
    expect(state.lists).toBe(1);
    expect(errors).toEqual([]);
  });
}

test("denying GitLab authorization restores the Worker without opening the picker", async ({ page }) => {
  const { state } = await fixture(page, "not_connected", "gitlab", false, { workspace: true, denied: true });
  await page.goto(origin + "/?page=workspaces&workspace=org-repos&workspace_resource=workers&account=ws-repos&worker=worker-repos&worker_tab=source");
  await page.getByRole("combobox", { name: "仓库平台" }).selectOption("gitlab");
  await page.getByRole("button", { name: "连接账号", exact: true }).click();
  await expect(page.getByText(/WORKER_REPOSITORY_OAUTH_DENIED/)).toBeVisible();
  await expect(page.getByRole("combobox", { name: "仓库平台" })).toBeVisible();
  await expect(page).toHaveURL(/resource=worker-repos/);
  await expect(page.getByRole("dialog")).toHaveCount(0);
  expect(state.lists).toBe(0);
});

test("existing workspaces suppress the create prompt after GitHub authorization", async ({ page }) => {
  await fixture(page, "connected", "github", false, { canCreate: true, shortName: "team" });
  await page.route("**/api/v1/me/workspaces?view=mine", (route) => route.fulfill({
    json: { items: [{ workspace_id: "ws-team", organization_id: "org-repos", name: "Team" }] },
  }));
  const catalog = page.waitForResponse("**/api/v1/me/workspaces?view=mine");
  await page.goto(origin + "/?page=git-authorizations&workspace=team");
  await catalog;
  await expect(page.getByText("已授权", { exact: true })).toBeVisible();
  await expect(page.getByRole("link", { name: "创建工作空间" })).toHaveCount(0);
});
