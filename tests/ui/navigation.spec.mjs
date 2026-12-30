import { test, expect } from "@playwright/test";
import { createServer } from "node:http";
import { readFile } from "node:fs/promises";
import { resolve, extname } from "node:path";

// Exercise the built static SPA at one origin. API fixtures isolate navigation
// and request races; org_permissions_test.go covers real HTTP authorization.
let server;
let origin;
const browserErrors = new WeakMap();
test.beforeEach(async ({ page }) => {
  const errors = [];
  browserErrors.set(page, errors);
  page.on("pageerror", (error) => errors.push(error.message));
});
test.afterEach(async ({ page }) => {
  expect(browserErrors.get(page)).toEqual([]);
});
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
      const content = await readFile(file);
      const types = { ".html": "text/html", ".js": "text/javascript", ".css": "text/css" };
      response.writeHead(200, {
        "Content-Type": types[extname(file)] || "application/octet-stream",
      });
      response.end(content);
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

const viewer = {
  "organization.read": true,
  "worker.list": true,
  "model.list": true,
  "apiKey.create": true,
  "storage.object.read": true,
};
const admin = {
  ...viewer,
  "worker.create": true,
  "hyperdrive.read":true,
  "hyperdrive.manage":true,
  "member.read": true,
  "iam.read": true,
  "audit.read": true,
  "storage.object.read": true,
};
const organization = (id) => ({ id, name: id, allowed_sources: [], revision: 1 });

async function fixture(page, options = {}) {
  const state = {
    orgs: [organization("org-a")],
    actions: { "org-a": viewer },
    systemAdmin: false,
    selfService: true,
    permissionsStatus: 200,
    ...options,
  };
  const requests = [];
  await page.addInitScript(() => localStorage.setItem("krun.language", "zh-CN"));
  await page.route("**/api/**", async (route) => {
    const { pathname: path, searchParams } = new URL(route.request().url());
    const personal = searchParams.get("view") === "mine";
    requests.push(path);
    let data;
    let status = 200;
    if (path === "/api/auth/providers") {
      data = { providers: [], development: false, organization_self_service: state.selfService };
    } else if (path === "/api/auth/me") {
      data = {
        user: { user_id: "user-test", name: "Test user", source_id: "test", status: "active" },
        system_admin: state.systemAdmin,
        credential_kind: "session",
        revision: 1,
        workers_configured: true,
      };
    } else if (path === "/api/v1/system/config" && state.systemConfig) {
      data = state.systemConfig;
    } else if (
      path === "/api/v1/system/config/runtime-pools/internal-a/manifests" &&
      state.poolManifests
    ) {
      data = state.poolManifests;
    } else if (path === "/api/v1/roles" && state.permissionCatalog) {
      data = state.permissionCatalog;
    } else if (path === "/api/v1/me/workspaces") {
      const org = searchParams.get("organization_id");
      const items = personal ? state.personalWorkspaces ?? state.workspaces : state.workspaces;
      data = {
        items: (items || []).filter((item) => !org || item.organization_id === org),
        directory: personal ? state.directory?.[searchParams.get("directory_org")] : undefined,
      };
    } else if (/^\/api\/v1\/orgs\/[^/]+\/workspaces\/[^/]+\/permissions$/.test(path)) {
      const workspace_id = path.split("/").at(-2);
      data = { workspace_id, actions: state.workspaceActions?.[workspace_id] || { "worker.list": true, "model.list": true } };
    } else if (/^\/api\/v1\/orgs\/[^/]+\/workspaces\/[^/]+\/(workers|models|buckets)$/.test(path)) {
      data = { items: state.workspaceResources?.[path] || [] };
    } else if (/^\/api\/v1\/cloudflare\/client\/v4\/accounts\/[^/]+\/hyperdrive\/configs$/.test(path)) {
      data = { success: true, result: [] };
    } else if (path === "/api/auth/csrf") {
      data = { csrf_token: "ui-fixture" };
    } else if (path === "/api/v1/authz/check") {
      data = {
        allowed: true,
        user_allowed: true,
        key_allowed: true,
        reason: "ALLOWED",
        revision: 1,
      };
    } else if (path === "/api/v1/orgs") {
      data = { items: personal ? state.personalOrgs ?? state.orgs : state.orgs };
    } else if (/^\/api\/v1\/orgs\/[^/]+$/.test(path)) {
      const ref = path.split("/").at(-1);
      data = state.orgs.find((org) => org.id === ref || org.short_name === ref);
      if (!data) {
        status = 404;
        data = { error: { message: "Organization not found" } };
      }
    } else if (path.endsWith("/permissions")) {
      const ref = path.split("/").at(-2);
      const id = state.orgs.find((org) => org.short_name === ref)?.id ?? ref;
      if (state.waitForPermissions) await state.waitForPermissions(id);
      status = state.permissionsStatus;
      data =
        status === 200
          ? { organization_id: id, actions: state.actions[id] || {}, revision: 1 }
          : {
              error: {
                code: "AUTHORIZATION_UNAVAILABLE",
                message: "Permission service unavailable",
              },
            };
    } else {
      data = { items: [], total: 0 };
    }
    await route.fulfill({ status, json: data });
  });
  return { state, requests };
}

for (const width of [1440, 390]) {
  test(`sidebar remains usable on a short ${width}px viewport`, async ({ page }) => {
    await page.setViewportSize({ width, height: 500 });
    await fixture(page, { actions: { "org-a": admin }, hyperdriveConfigured: true });
    await page.goto(origin + "/?workspace=org-a");
    if (width < 1024) {
      await page.getByRole("button", { name: "打开导航" }).click();
    }

    const sidebar = page.locator("aside");
    await expect(sidebar.getByRole("button", { name: "概览" })).toBeVisible();
    const dimensions = await sidebar.evaluate((element) => ({
      clientHeight: element.clientHeight,
      scrollHeight: element.scrollHeight,
    }));
    expect(dimensions.scrollHeight).toBeGreaterThan(dimensions.clientHeight);

    const docs = sidebar.getByRole("link", { name: "使用文档" });
    await docs.scrollIntoViewIfNeeded();
    await expect(docs).toBeInViewport();
    await sidebar.getByRole("button", { name: "Git 仓库授权" }).click();
    await expect(page.getByRole("heading", { name: "Git 仓库授权" })).toBeVisible();
  });
}

test("new users see onboarding and organization creation without management menus", async ({
  page,
}) => {
  const { requests } = await fixture(page, { orgs: [] });
  await page.goto(origin + "/?page=users");
  await expect(page.getByRole("heading", { name: "你还没有加入任何组织" })).toBeVisible();
  await expect(page.getByRole("button", { name: "创建组织", exact: true })).toBeVisible();
  await expect(page.locator("aside nav button")).toHaveText(["概览", "工作空间"]);
  expect(requests).not.toContain("/api/v1/system/users");
  expect(requests.some((path) => path.endsWith("/permissions"))).toBe(false);
});

test("organization short names follow the name until manually edited", async ({ page }) => {
  const { state } = await fixture(page, { orgs: [] });
  await page.route("**/api/v1/orgs", async (route) => {
    if (route.request().method() !== "POST") return route.fallback();

    const created = { ...organization("org-new"), ...route.request().postDataJSON() };
    state.orgs.push(created);
    await route.fulfill({ status: 201, json: created });
  });
  await page.goto(origin + "/?page=overview");
  await page.getByRole("button", { name: "创建组织", exact: true }).click();
  const dialog = page.getByRole("dialog");
  const name = dialog.getByRole("textbox", { name: "组织名称", exact: true });
  const shortName = dialog.getByRole("textbox", { name: /组织短名/ });

  await name.fill("Platform Engineering");
  await expect(shortName).toHaveValue("platform-engineering");
  await name.fill("平台工程");
  await expect(shortName).toHaveValue("ping-tai-gong-cheng");
  await name.fill(`${"a".repeat(31)} Next`);
  await expect(shortName).toHaveValue("a".repeat(31));

  await shortName.fill("platform-team");
  await name.fill("   ");
  await expect(name).toHaveJSProperty("validationMessage", "必须提供名称");
  const fullName = "组".repeat(170) + "01";
  await name.fill(fullName + "x");
  await expect(name).toHaveJSProperty("validationMessage", "组织名称最多 512 字节。");
  await name.fill(fullName);
  await expect(name).toHaveJSProperty("validationMessage", "");
  await expect(shortName).toHaveValue("platform-team");
  const request = page.waitForRequest(
    (req) => req.method() === "POST" && req.url().endsWith("/api/v1/orgs"),
  );
  await dialog.getByRole("button", { name: "创建组织", exact: true }).click();
  expect((await request).postDataJSON()).toEqual({
    name: fullName,
    short_name: "platform-team",
  });
  await expect(dialog).toBeHidden();
});

function creationWorkspace() {
  return {
    workspace_id: "ws-a",
    organization_id: "org-a",
    organization_name: "org-a",
    name: "Team A",
    manage_members: true,
  };
}

const createFixture = {
  actions: { "org-a": admin },
  workspaces: [creationWorkspace()],
  workspaceActions: { "ws-a": { ...admin, "storage.bucket.create": true } },
};

const scopedPath = "/api/v1/orgs/org-a/workspaces/ws-a";

async function chooseCreationWorkspace(page, name) {
  await page.getByRole("button", { name, exact: true }).click();
  const dialog = page.getByRole("dialog");
  await expect(dialog.getByRole("button", { name: "继续" })).toBeDisabled();
  await dialog.getByRole("combobox", { name: "所属工作空间" }).selectOption("ws-a");
  await dialog.getByRole("button", { name: "继续" }).click();
  await expect(page.getByRole("dialog").getByText("所属工作空间：Team A", { exact: true })).toBeVisible();
}

test("Worker creation sends its DNS-compatible name", async ({ page }) => {
  await fixture(page, createFixture);
  await page.addInitScript(() => localStorage.setItem("krun.theme", "dark"));
  await page.route("**" + scopedPath + "/workers/network-profiles", (route) =>
    route.fulfill({ json: { items: [{ id: "test", name: "Test", default: true }] } }),
  );
  await page.route("**" + scopedPath + "/workers", (route) => {
    if (route.request().method() !== "POST") return route.fallback();

    return route.fulfill({ status: 201, json: { id: "worker-new", locator: "image-resize-2" } });
  });
  await page.goto(origin + "/?page=workspaces&workspace=org-a&workspace_resource=workers");
  await chooseCreationWorkspace(page, "创建 Worker");
  await expect(page.locator("html")).toHaveClass(/dark/);
  const dialog = page.getByRole("dialog");
  await dialog.getByRole("textbox", { name: /Worker 名称/ }).fill("image-resize-2");
  if (process.env.KRUN_WORKER_SCREENSHOT) {
    await dialog.getByRole("textbox", { name: /Worker 名称/ }).evaluate((input) => {
      input.style.outline = "3px solid #e44040";
      input.parentElement.style.position = "relative";
      input.insertAdjacentHTML(
        "afterend",
        '<span style="position:absolute;right:8px;top:8px;background:#e44040;color:white;border-radius:50%;width:24px;height:24px;text-align:center;line-height:24px;font-weight:bold">1</span>',
      );
    });
    await dialog.screenshot({ path: process.env.KRUN_WORKER_SCREENSHOT });
  }
  const request = page.waitForRequest(
    (req) => req.method() === "POST" && req.url().endsWith(scopedPath + "/workers"),
  );
  await dialog.getByRole("button", { name: "创建 Worker", exact: true }).click();
  expect((await request).postDataJSON()).toEqual({
    name: "image-resize-2",
  });
  await expect(dialog).toBeHidden();
});

for (const lostResponse of [false, true]) {
  test(`Worker creation retries network configuration after ${lostResponse ? "a lost response" : "a failed update"}`, async ({
    page,
  }) => {
    await fixture(page, createFixture);
    if (lostResponse) {
      await page.addInitScript(() => localStorage.setItem("krun.theme", "dark"));
    }
    const worker = { id: "worker-new", locator: "image-resize", name: "image-resize" };
    const profile = { id: "office", name: "Office" };
    let creates = 0;
    const updates = [];
    await page.route("**" + scopedPath + "/workers/network-profiles", (route) =>
      route.fulfill({ json: { items: [{ id: "test", name: "Test", default: true }, profile] } }),
    );
    await page.route("**" + scopedPath + "/workers", (route) => {
      if (route.request().method() !== "POST") {
        return route.fallback();
      }
      creates++;
      return route.fulfill({ status: 201, json: worker });
    });
    await page.route("**/workers/" + worker.id + "/network-profile", (route) => {
      updates.push(route.request().postDataJSON());
      if (updates.length === 1) {
        if (lostResponse) {
          return route.abort("failed");
        }
        return route.fulfill({
          status: 503,
          json: { error: { code: "NETWORK_PROFILE_UNAVAILABLE", message: "Profile unavailable" } },
        });
      }
      if (lostResponse) {
        return route.fulfill({
          status: 409,
          json: { error: { code: "REVISION_CONFLICT", message: "Network configuration changed" } },
        });
      }
      return route.fulfill({ json: { revision: 1, network_profile: profile } });
    });
    await page.route("**/workers/" + worker.id + "/domains", (route) => {
      return route.fulfill({ json: { revision: 1, network_profile: profile } });
    });

    await page.goto(origin + "/?page=workspaces&workspace=org-a&workspace_resource=workers");
    await chooseCreationWorkspace(page, "创建 Worker");
    const dialog = page.getByRole("dialog");
    const name = dialog.getByRole("textbox", { name: /Worker 名称/ });
    await name.fill(worker.name);
    await dialog.getByRole("button", { name: "Office", exact: true }).click();
    await dialog.getByRole("button", { name: "创建 Worker", exact: true }).click();
    await expect(dialog.getByRole("alert")).toContainText(
      lostResponse ? "网络连接失败" : "Profile unavailable",
      { timeout: 3000 },
    );
    await expect(name).toBeDisabled();
    await expect(page).not.toHaveURL(/resource=image-resize/);

    await dialog.getByRole("button", { name: "重试网络配置", exact: true }).click();
    await expect(dialog).toBeHidden();
    await expect(page).toHaveURL(/resource=image-resize/);
    expect(creates).toBe(1);
    expect(updates).toEqual([
      { network_profile: profile.id, expected_revision: 0 },
      { network_profile: profile.id, expected_revision: 0 },
    ]);
  });
}

test("viewer deep links retain allowed pages and hide administration and Worker creation", async ({
  page,
}) => {
  await fixture(page);
  await page.goto(origin + "/?page=workers&workspace=org-a");
  await expect(page.getByRole("heading", { name: "Workers", exact: true })).toBeVisible();
  await expect(page.locator("aside nav button")).toHaveText([
    "概览",
    "工作空间",
    "权限检查",
    "API 密钥",
    "Git 仓库授权",
  ]);
  await expect(page.getByRole("button", { name: "创建 Worker", exact: true })).toHaveCount(0);
  await expect(page.getByRole("button", { name: "平台管理", exact: true })).toHaveCount(0);
  await expect(page).toHaveURL(/workspace_resource=workers/);
  await expect(page.getByText("请联系组织管理员创建工作空间并授予访问权限。")).toBeVisible();
  await expect(page.getByRole("link", { name: "创建工作空间" })).toHaveCount(0);
});

test("removed resource catalog links open the current organization overview", async ({ page }) => {
  const { requests } = await fixture(page);
  await page.goto(origin + "/?page=resources&workspace=org-a");
  await expect(page.getByRole("heading", { name: "组织概览" })).toBeVisible();
  await expect(page).toHaveURL(origin + "/?workspace=org-a");
  expect(requests).not.toContain("/api/v1/orgs/org-a/workers");
  expect(requests).not.toContain("/api/v1/orgs/org-a/models");
});

test("management pages show names and keep IDs available for CLI and forms", async ({
  page,
  context,
}) => {
  await fixture(page, {
    orgs: [{ ...organization("org-a"), name: "平台工程", short_name: "platform" }],
    actions: { "org-a": admin },
  });
  await page.route("**/api/v1/orgs/platform/permissions?view=mine", (route) =>
    route.fulfill({ json: { organization_id: "org-a", actions: admin, revision: 1 } }),
  );
  await context.grantPermissions(["clipboard-read", "clipboard-write"]);
  await page.route("**/api/v1/orgs/platform/groups", (route) =>
    route.fulfill({
      json: {
        items: [
          {
            id: "grp-on-call",
            name: "值班团队",
            members: ["user-alice", "user-legacy"],
            member_names: { "user-alice": "Alice" },
            revision: 2,
          },
        ],
      },
    }),
  );
  await page.route("**/api/v1/orgs/platform/role-assignments", (route) =>
    route.fulfill({
      json: {
        items: [
          {
            assignment_id: "assignment-on-call",
            subject_kind: "group",
            subject_id: "grp-on-call",
            subject_name: "值班团队",
            role_id: "viewer",
            scope_kind: "organization",
            scope_id: "org-a",
            scope_name: "平台工程",
            conditions: {},
            revision: 3,
          },
        ],
      },
    }),
  );

  await page.goto(origin + "/?workspace=platform");
  await expect(page.getByText("当前身份", { exact: true })).toBeVisible();
  await expect(page.getByText("platform", { exact: true })).toBeVisible();
  await expect(page.getByText(/权限修订|每次请求重新检查|v0\.1/)).toHaveCount(0);
  await page.getByRole("button", { name: "复制用户 ID", exact: true }).click();
  expect(await page.evaluate(() => navigator.clipboard.readText())).toBe("user-test");

  await page.getByRole("button", { name: "用户组", exact: true }).click();
  await expect(page.getByText("2 位成员", { exact: true })).toBeVisible();
  await expect(page.getByText("Alice", { exact: true })).toBeVisible();
  await expect(page.getByText("user-legacy", { exact: true })).toBeVisible();
  await expect(page.getByText(/修订|user-alice|grp-on-call/)).toHaveCount(0);
  await page.getByRole("button", { name: "复制用户组 ID", exact: true }).click();
  expect(await page.evaluate(() => navigator.clipboard.readText())).toBe("grp-on-call");

  await page.getByRole("button", { name: "角色授权", exact: true }).click();
  const row = page.getByRole("row").filter({ hasText: "值班团队" });
  await expect(row).toContainText("平台工程");
  await expect(row).not.toContainText("org-a");
  await row.getByRole("button", { name: "复制授权对象 ID", exact: true }).click();
  expect(await page.evaluate(() => navigator.clipboard.readText())).toBe("grp-on-call");
});

test("permission forms use the environments advertised by the API", async ({ page }) => {
  await fixture(page, {
    actions: { "org-a": admin },
    permissionCatalog: {
      actions: { "worker.read": ["worker"] },
      environments: ["global", "production"],
    },
  });

  await page.goto(origin + "/?page=check&workspace=org-a");
  const target = page.getByRole("combobox", { name: "目标环境", exact: true });
  await expect(target.locator("option")).toHaveText(["全局", "生产"]);
  await expect(target).toHaveValue("global");
  await target.selectOption("production");
  const checkRequest = page.waitForRequest((request) =>
    request.url().endsWith("/api/v1/authz/check"),
  );
  await page.getByRole("button", { name: "检查权限", exact: true }).click();
  expect((await checkRequest).postDataJSON().environment).toBe("production");
  const result = page.getByRole("heading", { name: "允许访问", exact: true });
  await expect(result).toBeVisible();
  await expect(page.getByText(/权限修订|默认拒绝|由服务端解析|ALLOWED/)).toHaveCount(0);
  await page.getByRole("button", { name: "切换深色主题", exact: true }).click();
  await expect(result).toBeVisible();
  await expect(page.locator("html")).toHaveClass(/dark/);

  await page.goto(origin + "/?page=roles&workspace=org-a");
  await page.getByRole("button", { name: "授予角色", exact: true }).first().click();
  const grant = page.getByRole("dialog");
  await expect(grant.getByRole("checkbox")).toHaveCount(2);
  await expect(grant.getByRole("checkbox", { name: "全局", exact: true })).toBeVisible();
  await expect(grant.getByRole("checkbox", { name: "生产", exact: true })).toBeVisible();

  await page.goto(origin + "/?page=keys&workspace=org-a");
  await page.getByRole("button", { name: "创建 API Key", exact: true }).first().click();
  const conditions = page.getByRole("group", { name: /环境条件/ });
  await expect(conditions.getByRole("checkbox")).toHaveCount(2);
  await expect(conditions.getByRole("checkbox", { name: "全局", exact: true })).toBeVisible();
  await expect(conditions.getByRole("checkbox", { name: "生产", exact: true })).toBeVisible();
});

test("unauthorized direct URLs fall back without requesting protected page data", async ({
  page,
}) => {
  const { requests } = await fixture(page);
  for (const section of ["users", "orgs", "members", "roles", "audit", "system-config"]) {
    await page.goto(origin + `/?page=${section}&workspace=org-a&view=system`);
    await expect(page.getByRole("heading", { name: "组织概览" })).toBeVisible();
    await expect(page).not.toHaveURL(new RegExp(`page=${section}`));
  }
  expect(requests).not.toContain("/api/v1/system/users");
  expect(requests).not.toContain("/api/v1/system/config");
  expect(requests).not.toContain("/api/v1/orgs/org-a/members");
  expect(requests).not.toContain("/api/v1/orgs/org-a/audit");
  expect(requests).not.toContain("/api/v1/orgs/org-a/buckets");
});

test("organization admins see organization management without system administration", async ({
  page,
}) => {
  await fixture(page, { actions: { "org-a": admin } });
  await page.goto(origin + "/?page=members&workspace=org-a");
  await expect(page.getByRole("heading", { name: "组织成员", exact: true })).toBeVisible();
  for (const label of ["工作空间", "用户组", "角色授权", "审计记录"]) {
    await expect(
      page.locator("aside nav").getByRole("button", { name: label, exact: true }),
    ).toBeVisible();
  }
  await expect(
    page.locator("aside nav").getByRole("button", { name: "系统用户", exact: true }),
  ).toHaveCount(0);
  await expect(page.getByRole("button", { name: "平台管理", exact: true })).toHaveCount(0);
});

test("system administration works before any organization exists", async ({ page }) => {
  await fixture(page, { orgs: [], systemAdmin: true });
  await page.goto(origin + "/");
  await page.getByRole("button", { name: "平台管理", exact: true }).click();
  await expect(page.getByRole("heading", { name: "平台概览" })).toBeVisible();
  await page.locator("aside nav").getByRole("button", { name: "系统用户", exact: true }).click();
  await expect(page.getByRole("heading", { name: "系统用户" })).toBeVisible();
  await page.locator("aside nav").getByRole("button", { name: "全平台审计", exact: true }).click();
  await expect(page.getByRole("heading", { name: "审计记录", exact: true })).toBeVisible();
  await page.reload();
  await expect(page.getByRole("heading", { name: "审计记录", exact: true })).toBeVisible();
});

test("audit downloads the same snapshot with the selected redaction mode", async ({ page }) => {
  await fixture(page, { actions: { "org-a": admin } });
  const path = "/api/v1/orgs/org-a/audit";
  const asOf = "2026-01-01T00:00:00Z";
  const exported = [];
  await page.route(
    (url) => url.pathname === path,
    async (route) => {
      const cursor = new URL(route.request().url()).searchParams.get("cursor");
      await route.fulfill({
        json: {
          items: [
            {
              id: cursor ? "audit-two" : "audit-one",
              time: asOf,
              actor: "user-test",
              credential: "session",
              action: "worker.update",
              resource: "worker-test",
              allowed: true,
              request_id: "request-test",
            },
          ],
          total: 51,
          cursor: cursor || "first-page",
          has_more: !cursor,
          next_cursor: cursor ? "" : "second-page",
          as_of: asOf,
        },
      });
    },
  );
  await page.route(
    (url) => url.pathname === path + "/export",
    async (route) => {
      const url = new URL(route.request().url());
      const redact = url.searchParams.get("redact");
      exported.push({ cursor: url.searchParams.get("cursor"), redact });
      await route.fulfill({
        contentType: "text/csv; charset=utf-8",
        body: redact === "true" ? "actor\n[REDACTED]\n" : "actor\nuser-test\n",
      });
    },
  );

  await page.goto(origin + "/?page=audit&workspace=org-a");
  await page.getByRole("button", { name: "下一页" }).click();
  await expect(page.getByText("第 2 页", { exact: false })).toBeVisible();
  const redact = page.getByRole("checkbox", { name: "脱敏导出" });
  const download = page.getByRole("button", { name: "导出 CSV" });
  await expect(redact).toBeChecked();

  async function downloadContents() {
    const event = page.waitForEvent("download");
    await download.click();
    const file = await event;
    expect(file.suggestedFilename()).toBe("krun-audit.csv");
    return readFile(await file.path(), "utf8");
  }

  expect(await downloadContents()).toBe("actor\n[REDACTED]\n");
  await page.getByRole("button", { name: "切换深色主题" }).click();
  await expect(page.locator("html")).toHaveClass(/dark/);
  await redact.click();
  await expect(redact).not.toBeChecked();
  expect(await downloadContents()).toBe("actor\nuser-test\n");
  expect(exported).toEqual([
    { cursor: "first-page", redact: "true" },
    { cursor: "first-page", redact: "false" },
  ]);
});

test("switching organizations closes old management pages until new permissions arrive", async ({
  page,
}) => {
  let release;
  const waiting = new Promise((done) => {
    release = done;
  });
  await fixture(page, {
    orgs: [organization("org-a"), organization("org-b")],
    actions: { "org-a": admin, "org-b": viewer },
    waitForPermissions: (id) => (id === "org-b" ? waiting : Promise.resolve()),
  });
  await page.goto(origin + "/?page=members&workspace=org-a");
  await expect(page.getByRole("heading", { name: "组织成员", exact: true })).toBeVisible();
  await page.getByRole("button", { name: "切换组织: org-a", exact: true }).click();
  await expect(page.getByRole("menuitemradio", { name: "org-a" })).toBeChecked();
  await page.getByRole("menuitemradio", { name: "org-b" }).click();
  await expect(page.getByRole("heading", { name: "组织成员", exact: true })).toHaveCount(0);
  await expect(
    page.locator("aside nav").getByRole("button", { name: "角色授权", exact: true }),
  ).toHaveCount(0);
  release();
  await expect(page.getByRole("heading", { name: "组织概览" })).toBeVisible();
  await expect(page).toHaveURL(/workspace=org-b/);
  await expect(page.getByRole("button", { name: "切换组织: org-b", exact: true })).toBeVisible();
  await expect(page.getByRole("menu")).toHaveCount(0);
});

test("switching organizations from a Worker opens the new organization's Worker list", async ({
  page,
}) => {
  await fixture(page, {
    orgs: [organization("org-a"), organization("org-new")],
    actions: { "org-a": admin, "org-new": admin },
  });
  await page.route("**/api/v1/orgs/org-a/workers?*", (route) =>
    route.fulfill({ json: { items: [{ id: "worker-a", name: "Source Worker" }] } }),
  );
  const targetRequests = [];
  await page.route("**/api/v1/orgs/org-new/workers?*", (route) => {
    targetRequests.push(new URL(route.request().url()).searchParams);
    return route.fulfill({ json: { items: [] } });
  });

  await page.goto(
    origin +
      "/?page=workers&workspace=org-a&worker=worker-a&environment=preview&worker_tab=observability",
  );
  await expect(page.getByRole("button", { name: "返回Worker列表" })).toBeVisible();
  await page.getByRole("button", { name: "切换组织: org-a", exact: true }).click();
  await page.getByRole("menuitemradio", { name: "org-new" }).click();
  await expect(page.getByRole("heading", { name: "当前没有可用的工作空间" })).toBeVisible();
  await expect(page).toHaveURL(origin + "/?page=workspaces&workspace=org-new&workspace_resource=workers");
  await expect(page.getByRole("alert")).toHaveCount(0);
  expect(targetRequests).toEqual([]);

  await page.reload();
  await expect(page.getByRole("heading", { name: "当前没有可用的工作空间" })).toBeVisible();
});

test("organization switcher shows the display name and reveals the directory path", async ({ page }) => {
  const team = { ...organization("org-a"), name: "平台组", full_name: "星河研发中心 / 基础架构部 / 平台组" };
  await fixture(page, { orgs: [team, organization("org-b")] });
  await page.goto(origin + "/?page=overview&workspace=org-a");
  const trigger = page.getByRole("button", { name: "切换组织: 平台组", exact: true });
  await expect(trigger).toHaveText(team.name);
  await expect(page.locator("main").getByText(team.name, { exact: true })).toHaveAttribute("title", team.full_name);
  await expect(page.locator("header").getByText(team.name, { exact: true })).toHaveAttribute("title", team.full_name);
  const tooltip = page.getByRole("tooltip");
  await trigger.focus();
  await expect(tooltip).toHaveText(team.full_name);
  await page.keyboard.press("Tab");
  await expect(tooltip).toBeHidden();
  await trigger.hover();
  await expect(tooltip).toHaveText(team.full_name);
  await markPlatform(page, "organization-full-name", [trigger]);
  await trigger.click();
  await expect(page.getByRole("menuitemradio", { name: team.name })).toHaveAttribute("title", team.full_name);
  await expect(page.getByRole("menuitemradio", { name: "org-b" })).toHaveAttribute("title", "org-b");
});

test("organization switcher supports keyboard selection and escape", async ({ page }) => {
  await fixture(page, {
    orgs: [organization("org-a"), organization("org-b")],
    actions: { "org-a": viewer, "org-b": viewer },
  });
  await page.goto(origin + "/?workspace=org-a");
  const trigger = page.getByRole("button", { name: "切换组织: org-a", exact: true });
  await trigger.focus();
  await page.keyboard.press("Enter");
  await expect(page.getByRole("menuitemradio", { name: "org-a" })).toBeFocused();
  await page.keyboard.press("Escape");
  await expect(trigger).toBeFocused();
  await expect(page.getByRole("menu")).toHaveCount(0);
  await page.keyboard.press("Enter");
  await expect(page.getByRole("menuitemradio", { name: "org-a" })).toBeFocused();
  await page.keyboard.press("ArrowDown");
  await expect(page.getByRole("menuitemradio", { name: "org-b" })).toBeFocused();
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(/workspace=org-b/);
  await expect(page.getByRole("button", { name: "切换组织: org-b", exact: true })).toBeFocused();
});

test("platform organization search opens managed workspaces on mobile", async ({ page }) => {
  await fixture(page, { systemAdmin: true });
  await page.setViewportSize({ width: 390, height: 844 });
  await page.addInitScript(() => localStorage.setItem("krun.theme", "dark"));
  await page.goto(origin + "/?workspace=org-a&view=system");
  await expect(page.getByRole("heading", { name: "平台概览" })).toBeVisible();
  await page.getByRole("button", { name: "打开导航", exact: true }).click();
  await page.getByRole("button", { name: "切换组织: org-a", exact: true }).click();
  const search = page.getByRole("searchbox");
  await search.fill("ORG-A");
  await expect(search).toBeInViewport();
  await search.press("ArrowDown");
  await expect(page.getByRole("menuitemradio", { name: "org-a" })).toBeFocused();
  await page.keyboard.press("Enter");
  await expect(page.getByRole("heading", { name: "工作空间", exact: true })).toBeVisible();
  await expect(page).toHaveURL(/view=manage/);
  await expect(page.locator("aside")).toBeHidden();
});

test("permission failures close organization navigation and allow retry", async ({ page }) => {
  const { state } = await fixture(page, { permissionsStatus: 503 });
  await page.goto(origin + "/?page=members&workspace=org-a");
  await expect(page.getByRole("alert")).toContainText("Permission service unavailable");
  await expect(page.locator("aside nav button")).toHaveText(["概览", "工作空间"]);
  state.permissionsStatus = 200;
  await page.getByRole("button", { name: "重试", exact: true }).click();
  await expect(page.getByRole("heading", { name: "组织概览" })).toBeVisible();
});

test("returning to the window refreshes revoked organization privileges", async ({ page }) => {
  const { state } = await fixture(page, { actions: { "org-a": admin } });
  await page.goto(origin + "/?page=members&workspace=org-a");
  await expect(page.getByRole("heading", { name: "组织成员", exact: true })).toBeVisible();
  state.actions["org-a"] = viewer;
  await page.evaluate(() => window.dispatchEvent(new Event("focus")));
  await expect(page.getByRole("heading", { name: "组织概览" })).toBeVisible();
  await expect(
    page.locator("aside nav").getByRole("button", { name: "组织成员", exact: true }),
  ).toHaveCount(0);
});

test("deployments can disable organization self-service", async ({ page }) => {
  await fixture(page, { orgs: [], selfService: false });
  await page.goto(origin + "/");
  await expect(page.getByRole("heading", { name: "你还没有加入任何组织" })).toBeVisible();
  await expect(page.getByRole("button", { name: "创建组织", exact: true })).toHaveCount(0);
  await expect(page.getByText("把你的用户 ID 提供给管理员")).toBeVisible();
});

test("focus revalidation preserves unsaved forms when permissions are unchanged", async ({
  page,
}) => {
  await fixture(page, createFixture);
  await page.goto(origin + "/?page=workspaces&workspace=org-a&workspace_resource=workers");
  await chooseCreationWorkspace(page, "创建 Worker");
  const input = page.getByRole("dialog").getByRole("textbox", { name: /Worker 名称/ });
  await input.fill("unsaved-worker");
  const refreshed = page.waitForResponse((response) => new URL(response.url()).pathname.endsWith("/permissions"));
  await page.evaluate(() => window.dispatchEvent(new Event("focus")));
  await refreshed;
  await expect(input).toHaveValue("unsaved-worker");
});

test("system administration lists Workers, buckets, and keys across organizations", async ({
  page,
}) => {
  const { requests } = await fixture(page, {
    systemAdmin: true,
    orgs: [organization("org-a")],
  });
  const workerA = {
    id: "worker-a",
    name: "Worker A",
    organization_id: "org-a",
    organization_name: "Organization A",
  };
  const workerB = {
    id: "worker-b",
    name: "Worker B",
    organization_id: "org-b",
    organization_name: "Organization B",
  };
  await page.route("**/api/v1/system/inventory/workers?*", (route) => {
    const query = new URL(route.request().url()).searchParams;
    return route.fulfill({
      json:
        query.has("after") && query.get("after") !== ""
          ? { items: [workerB] }
          : { items: [workerA], next_after: workerA.id },
    });
  });
  await page.route("**/api/v1/system/inventory/buckets?*", (route) =>
    route.fulfill({
      json: {
        items: [
          {
            id: "bucket-b",
            name: "backup",
            organization_id: "org-b",
            organization_name: "Organization B",
            enabled: false,
          },
        ],
      },
    }),
  );
  await page.route("**/api/v1/system/inventory/api-keys?*", (route) =>
    route.fulfill({
      json: {
        items: [
          {
            id: "key-b",
            name: "Backup key",
            owner_user_id: "owner-b",
            organization_id: "org-b",
            organization_name: "Organization B",
            prefix: "krun_key_example",
            revoked: false,
            expires_at: null,
            policy_revision: 1,
            policy: { schema_version: 1, statements: [] },
          },
        ],
      },
    }),
  );

  await page.goto(origin + "/?view=system&page=workers");
  await expect(page.getByRole("heading", { name: "全平台 Workers" })).toBeVisible();
  await expect(page.getByRole("link", { name: "Worker A" })).toHaveAttribute(
    "href",
    "/?view=system&page=workers&inventory_org=org-a&inventory_resource=worker-a&workspace=org-a",
  );
  await page.getByRole("button", { name: "下一页" }).click();
  await expect(page.getByRole("row", { name: /Worker B.*Organization B/ })).toBeVisible();
  await expect(page.getByRole("link", { name: "Worker B" })).toHaveCount(0);

  const nav = page.locator("aside nav");
  await nav.getByRole("button", { name: "全平台 Bucket" }).click();
  await expect(page.getByRole("row", { name: /backup.*Organization B.*已停用/ })).toBeVisible();
  await nav.getByRole("button", { name: "全平台 API 密钥" }).click();
  await expect(page.getByRole("row", { name: /Backup key.*Organization B/ })).toBeVisible();
  await expect(page.getByRole("button", { name: "撤销", exact: true })).toHaveCount(0);
  await page.getByRole("button", { name: "查看权限" }).click();
  await expect(page.getByRole("dialog").getByText("owner-b")).toBeVisible();
  expect(requests).not.toContain("/api/v1/system/api-keys");
  await page.goto(
    origin + "/?view=system&page=workers&inventory_org=org-b&inventory_resource=worker-b",
  );
  await expect(page.getByText("资源不存在或无权访问。")).toBeVisible();
  await page.getByRole("button", { name: "返回全平台列表" }).click();
  await expect(page.getByRole("heading", { name: "全平台 Workers" })).toBeVisible();
  expect(requests.some((path) => path.startsWith("/api/v1/orgs/org-b/"))).toBe(false);
});

test("platform detail opens Worker and Bucket controls for the owning organization", async ({
  page,
}) => {
  await fixture(page, {
    systemAdmin: true,
    orgs: [organization("org-current"), organization("org-owner")],
    actions: {
      "org-owner": {
        ...admin,
        "storage.bucket.update": true,
        "storage.object.write": true,
      },
    },
  });
  const resource = { organization_id: "org-owner", organization_name: "Owning organization" };
  const worker = { ...resource, id: "worker-owned", name: "Owned Worker" };
  const bucket = {
    ...resource,
    id: "bucket-owned",
    name: "owned-bucket",
    enabled: false,
    revision: 1,
    created_at: "2026-01-01T00:00:00Z",
  };
  const base = "/api/v1/orgs/org-owner";
  const workerBase = base + "/workers/" + worker.id;
  const bucketBase = base + "/buckets/";
  const calls = [];
  await page.route(
    (url) => url.pathname.startsWith("/api/v1/system/inventory/"),
    (route) => {
      const path = new URL(route.request().url()).pathname;
      return route.fulfill({ json: { items: path.endsWith("/workers") ? [worker] : [bucket] } });
    },
  );
  await page.route(
    (url) => url.pathname.startsWith(base + "/"),
    async (route) => {
      const request = route.request();
      const url = new URL(request.url());
      let json;
      switch (url.pathname) {
        case base + "/workers":
          expect(url.searchParams.get("worker")).toBe(worker.id);
          json = { items: [worker] };
          break;
        case workerBase + "/domains":
          json = { catalog: [], network_profile: {} };
          break;
        case workerBase + "/repository":
          json = { source: null, revision: 1 };
          break;
        case workerBase + "/builds":
        case workerBase + "/environments/production/history":
          json = { items: [], total_count: 0, version_count: 0 };
          break;
        case workerBase + "/overview":
          json = {
            builds: [],
            operations: [],
            versions: {},
            environments: [
              {
                environment: {
                  name: "production",
                  enabled: true,
                  version_id: "version-owned",
                  confirmed_version_id: "version-owned",
                  deployment_revision: 1,
                },
                history: [],
              },
            ],
          };
          break;
        case bucketBase + bucket.id:
          json = bucket;
          break;
        case bucketBase + bucket.name:
          expect(request.method()).toBe("PATCH");
          expect(request.postDataJSON()).toEqual({ enabled: true, revision: 1 });
          calls.push(url.pathname);
          bucket.enabled = true;
          bucket.revision = 2;
          json = bucket;
          break;
        case bucketBase + bucket.name + "/objects":
          json = {
            objects: [],
            delimited_prefixes: [],
            truncated: false,
            delivery_available: false,
          };
          break;
        default:
          return route.fallback();
      }
      await route.fulfill({ json });
    },
  );

  await page.goto(origin + "/?view=system&page=workers&workspace=org-current");
  await page.getByRole("link", { name: worker.name }).click();
  await expect(page).toHaveURL(/view=system.*inventory_org=org-owner.*workspace=org-current/);
  await expect(page.getByRole("heading", { name: worker.name })).toBeVisible();
  await expect(page.getByRole("tab", { name: "调用测试" })).toHaveCount(0);
  await page.reload();
  await expect(page.getByRole("heading", { name: worker.name })).toBeVisible();
  await page.getByRole("button", { name: "返回Worker列表" }).click();
  await expect(page.getByRole("heading", { name: "全平台 Workers" })).toBeVisible();
  await expect(page).not.toHaveURL(/inventory_resource|worker_tab|environment/);

  await page.locator("aside nav").getByRole("button", { name: "全平台 Bucket" }).click();
  await page.getByRole("link", { name: bucket.name }).click();
  await expect(page).toHaveURL(/view=system.*inventory_org=org-owner/);
  await page.getByRole("button", { name: "启用", exact: true }).click();
  await page.getByRole("dialog", { name: "启用桶" }).getByRole("button", { name: "确认" }).click();
  await expect(page.locator("button").filter({ hasText: "上传文件" })).toBeVisible();
  await expect(page.getByText("目录为空")).toBeVisible();
  await page.getByRole("button", { name: "返回桶列表" }).click();
  await expect(page.getByRole("heading", { name: "全平台 Bucket" })).toBeVisible();
  expect(calls).toEqual([bucketBase + bucket.name]);
});

test("system administrators can read runtime pool configuration without an organization", async ({
  page,
}) => {
  await fixture(page, { systemAdmin: true, orgs: [] });
  await page.route("**/api/v1/system/config", (route) =>
    route.fulfill({
      json: {
        workers: {
          builder_mode: "kubernetes",
          runtime_api_override: true,
          preview_limit: 32,
          validator_pool: "private-b",
          runtime_pools: [
            {
              id: "public-a",
              default: true,
              access: ["public"],
              private_egress: "deny",
              public_egress: "direct",
              validator_configured: false,
              network_profiles: ["standard"],
            },
            {
              id: "private-b",
              default: false,
              access: ["private"],
              private_egress: "direct",
              public_egress: "deny",
              validator_configured: true,
              network_profiles: ["private-only"],
            },
          ],
        },
        deployment: { runtime_replicas: 3, validator_replicas: 2 },
      },
    }),
  );
  await page.goto(origin + "/?view=system&page=orgs");
  await page.locator("aside nav").getByRole("button", { name: "系统配置" }).click();
  await expect(page.getByRole("heading", { name: "系统配置" })).toBeVisible();
  await expect(page.getByText("独立校验池 private-b", { exact: true })).toBeVisible();
  await expect(page.getByText("自定义地址（已隐藏）", { exact: true })).toBeVisible();
  await expect(page.getByRole("row", { name: /public-a.*默认池.*standard/ })).toBeVisible();
  await expect(page.getByRole("row", { name: /private-b.*正在使用.*private-only/ })).toBeVisible();
  await page.reload();
  await expect(page.getByRole("heading", { name: "运行资源池" })).toBeVisible();
});

for (const theme of ["light", "dark"]) {
  for (const scheme of ["mysql", "postgresql"]) {
    test(`Hyperdrive can create a configuration for ${scheme} in ${theme} mode`, async ({ page }) => {
      await page.addInitScript((value) => localStorage.setItem("krun.theme", value), theme);
      await fixture(page, createFixture);
      const items = [];
      await page.route("**/api/v1/cloudflare/client/v4/accounts/ws-a/hyperdrive/configs", async (route) => {
        if (route.request().method() === "POST") {
          const body = route.request().postDataJSON();
          expect(body.origin.scheme).toBe(scheme);
          expect(body.origin.port).toBe(scheme === "mysql" ? 3306 : 5432);
          expect(body.origin.password).toBe("fixture-password");
          const { password, ...origin } = body.origin;
          expect(route.request().headers()["x-csrf-token"]).toBe("ui-fixture");
          items.push({ id: "a".repeat(32), name: body.name, origin });
          await route.fulfill({ json: { success: true, result: items.at(-1) } });
        } else {
          await route.fulfill({ json: { success: true, result: items } });
        }
      });
      await page.goto(origin + "/?page=workspaces&workspace=org-a&workspace_resource=hyperdrive");
      await expect(page.getByRole("heading", { name: "Hyperdrive", exact: true })).toBeVisible();
      await expect
        .poll(() => page.locator("html").evaluate((element) => element.classList.contains("dark")))
        .toBe(theme === "dark");
      await chooseCreationWorkspace(page, "创建 Hyperdrive 配置");
      const dialog = page.getByRole("dialog");
      await dialog.getByLabel("名称").fill("orders");
      await expect(dialog.getByLabel("端口")).toHaveValue("5432");
      await dialog.getByLabel("数据库类型").selectOption(scheme);
      await expect(dialog.getByLabel("端口")).toHaveValue(scheme === "mysql" ? "3306" : "5432");
      await dialog.getByLabel("源库域名").fill("orders.example.test");
      await dialog.getByLabel("库名").fill("orders");
      await dialog.getByLabel("源库用户名").fill("app");
      await dialog.getByLabel("源库密码").fill("fixture-password");
      await dialog.getByRole("button", { name: "保存" }).click();
      await expect(page.getByRole("cell", { name: "orders", exact: true })).toBeVisible();
      await expect(page.getByText("fixture-password")).toHaveCount(0);
    });
  }
}

for (const mode of ["light", "dark", "mobile"]) {
  test(`configuration propagation distinguishes availability and unknown members (${mode})`, async ({
    page,
  }, testInfo) => {
    await fixture(page, { actions: { "org-a": { ...admin, "worker.read": true } } });
    if (mode === "mobile") await page.setViewportSize({ width: 390, height: 844 });
    await page.addInitScript(
      (theme) => localStorage.setItem("krun.theme", theme),
      mode === "dark" ? "dark" : "light",
    );
    const base = "/api/v1/orgs/org-a/workers/site-a";
    const environment = {
      name: "production",
      enabled: true,
      version_id: "version-a",
      confirmed_version_id: "version-a",
      deployment_revision: 3,
      domains: [],
      hosts: [],
      variables: {},
    };
    const operation = {
      id: "operation-a",
      kind: "deploy",
      state: "available",
      environment: "production",
      version_id: "version-a",
      created_at: "2026-11-23T04:00:00Z",
      steps: [
        { name: "artifact", state: "done" },
        { name: "candidate", state: "done" },
        { name: "commit", state: "done" },
        { name: "synchronize", state: "done" },
      ],
    };
    await page.route("**/api/v1/orgs/org-a/workers**", async (route) => {
      const path = new URL(route.request().url()).pathname;
      let json = { items: [] };
      if (path === "/api/v1/orgs/org-a/workers")
        json = {
          items: [
            {
              id: "site-a",
              name: "配置分发演示",
              organization_id: "org-a",
              environments: [environment],
            },
          ],
        };
      if (path === base + "/domains") json = { catalog: [], network_profile: {} };
      if (path === base + "/repository") json = { source: null, revision: 1 };
      if (path === base + "/builds" || path === base + "/environments/production/history")
        json = { items: [], total_count: 0, version_count: 0 };
      if (path === base + "/overview")
        json = {
          builds: [],
          operations: [operation],
          versions: {},
          environments: [{ environment, history: [] }],
        };
      if (path === base + "/environments/production/propagation")
        json = {
          state: "unknown",
          target_generation: 42,
          membership_confirmed: true,
          total: 4,
          applied: 2,
          unsubscribed: 1,
          lagging: 0,
          unknown: 1,
          rejected: 0,
        };
      await route.fulfill({ json });
    });
    await page.goto(origin + "/?page=workers&workspace=org-a&worker=site-a");
    const propagation = page.getByRole("region", { name: "配置传播状态" });
    await expect(propagation).toBeVisible();
    await expect(page.getByText("部署已可用，配置传播进度单独确认。")).toBeVisible();
    await expect(propagation.getByText("传播状态未知")).toBeVisible();
    await expect(propagation.locator("code")).toHaveText("42");
    await expect(propagation.getByText("未知成员", { exact: true })).toBeVisible();
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(
      true,
    );
    // Numbered annotations are attached to the actual rendered DOM before capture.
    await propagation.evaluate((element) => {
      element.style.outline = "2px solid #2563eb";
      const note = document.createElement("p");
      note.textContent = "① 发布可用单独确认　② 未知成员仍计入总数　③ 目标代次用于排查同步进度";
      note.style.cssText =
        "font: 12px sans-serif; line-height: 1.6; margin-top: 12px; color: #2563eb";
      element.append(note);
    });
    const filename = `workers-propagation-${mode}.png`;
    await propagation.locator("xpath=../..").screenshot({
      path: process.env.KRUN_UPDATE_PROPAGATION_SCREENSHOTS === "1"
        ? resolve("user-docs/public/images", filename)
        : testInfo.outputPath(filename),
    });
  });
}
test("system administrators can open and copy generated pool manifests", async ({
  page,
  context,
}) => {
  const pool = {
    id: "internal-a",
    access: ["private"],
    default: true,
    private_egress: "direct",
    public_egress: "deny",
    validator_configured: false,
    network_profiles: ["internal"],
  };
  const yaml = {
    deployment: "kind: Deployment\nspec:\n  template:\n    spec:\n      dnsPolicy: None\n",
    config_map: "kind: ConfigMap\ndata:\n  runtime.capnp: workerd configuration\n",
    supporting_resources: "kind: Service\n---\nkind: BackendConfigPolicy\n",
  };
  const { requests } = await fixture(page, {
    systemAdmin: true,
    systemConfig: {
      workers: {
        runtime_pools: [
          { ...pool, manifests_configured: true },
          { ...pool, id: "external-a", default: false },
        ],
        runtime_api_override: false,
        builder_mode: "kubernetes",
        preview_limit: 32,
      },
    },
    poolManifests: yaml,
  });
  await context.grantPermissions(["clipboard-read", "clipboard-write"]);
  await page.goto(origin + "/?page=system-config&workspace=org-a&view=system");
  const open = page.getByRole("button", { name: "查看清单 internal-a" });
  await expect(open).toBeVisible();
  await expect(page.getByRole("row", { name: /external-a/ }).getByRole("button")).toHaveCount(0);
  expect(requests).not.toContain("/api/v1/system/config/runtime-pools/internal-a/manifests");
  await open.click();

  const dialog = page.getByRole("dialog", { name: /internal-a/ });
  await expect(dialog.getByRole("tabpanel")).toContainText("dnsPolicy: None");
  await dialog.getByRole("tab", { name: "ConfigMap" }).click();
  await expect(dialog.getByRole("tabpanel")).toContainText("runtime.capnp");
  await dialog.getByRole("button", { name: "复制 YAML" }).click();
  await expect(dialog.getByText("YAML 已复制")).toBeVisible();
  await expect
    .poll(() => page.evaluate(() => navigator.clipboard.readText()))
    .toBe(yaml.config_map);
  await dialog.getByRole("tab", { name: "配套资源" }).click();
  await expect(dialog.getByRole("tabpanel")).toContainText("BackendConfigPolicy");
  await page.keyboard.press("Escape");
  await expect(dialog).toHaveCount(0);
  await expect(open).toBeFocused();
});

test("entering an organization opens its workspace list before any resources", async ({ page }) => {
  const { requests } = await fixture(page, {
    orgs: [organization("org-a"), organization("org-b")],
    actions: { "org-a": viewer, "org-b": viewer },
    workspaces: [
      { workspace_id: "ws-a", organization_id: "org-a", organization_name: "org-a", name: "Team A" },
      { workspace_id: "ws-b", organization_id: "org-b", organization_name: "org-b", name: "Team B" },
    ],
  });
  await page.goto(origin + "/?workspace=org-a");
  await page.locator("main").getByRole("button", { name: "org-a" }).click();
  await expect(page.getByRole("heading", { name: "工作空间", exact: true })).toBeVisible();
  await expect(page.getByRole("button", { name: /Team A/ })).toBeVisible();
  await expect(page.getByRole("button", { name: /Team B/ })).toHaveCount(0);
  expect(requests.some((path) => path.includes("/workspaces/"))).toBe(false);
  await page.getByRole("button", { name: "切换组织: org-a", exact: true }).click();
  await page.getByRole("menuitemradio", { name: "org-b" }).click();
  await expect(page.getByRole("button", { name: /Team B/ })).toBeVisible();
  await expect(page.getByRole("button", { name: /Team A/ })).toHaveCount(0);
});

test("external collaborators open Workspaces without organization membership", async ({ page }) => {
  const { requests } = await fixture(page, {
    orgs: [],
    workspaces: [
      {
        workspace_id: "ws-orders",
        organization_id: "company",
        organization_name: "Example Company",
        name: "Orders",
        manage_members: false,
      },
      {
        workspace_id: "ws-tools",
        organization_id: "company",
        organization_name: "Example Company",
        name: "Tools",
        manage_members: false,
      },
    ],
    workspaceActions: {
      "ws-orders": { ...viewer, "worker.hostname.read": true },
      "ws-tools": { "worker.list": true },
    },
    workspaceResources: {
      "/api/v1/orgs/company/workspaces/ws-orders/workers": [
        {
          id: "worker-orders",
          name: "orders-api",
          kind: "worker",
          environments: [],
          created_at: "2026-10-13T09:00:00Z",
        },
      ],
      "/api/v1/orgs/company/workspaces/ws-tools/workers": [
        { id: "worker-tools", name: "tools-api", kind: "worker", environments: [], created_at: "2026-10-14T09:00:00Z" },
      ],
    },
  });
  await page.goto(origin + "/?page=workspaces");
  await expect(page.getByRole("heading", { name: "工作空间", exact: true })).toBeVisible();
  await expect(page.getByRole("button", { name: /Orders/ })).toBeVisible();
  expect(requests.some((path) => path.includes("/workspaces/"))).toBe(false);

  await page.locator("aside").getByRole("link", { name: "Workers", exact: true }).click();
  const orders = page.getByRole("row", { name: /orders-api/ });
  const tools = page.getByRole("row", { name: /tools-api/ });
  await expect(page.locator("tbody tr").first()).toContainText("tools-api");
  await expect(orders).toContainText("Orders · Example Company");
  await expect(tools).toContainText("Tools · Example Company");
  await expect(page.getByRole("button", { name: "创建 Worker", exact: true })).toHaveCount(0);
  const filter = page.getByRole("combobox", { name: "按工作空间筛选" });
  await filter.selectOption("ws-tools");
  await expect(tools).toBeVisible();
  await expect(orders).toHaveCount(0);
  await filter.selectOption("ws-orders");
  await expect(orders).toBeVisible();
  await expect(tools).toHaveCount(0);

  await orders.getByRole("link", { name: "orders-api" }).click();
  await expect(page.getByText("所属工作空间：Orders · Example Company", { exact: true })).toBeVisible();
  await page.reload();
  await expect(page.getByText("所属工作空间：Orders · Example Company", { exact: true })).toBeVisible();
  await page.getByRole("link", { name: "返回资源列表" }).click();
  await expect(filter).toHaveValue("ws-orders");
  expect(requests).toContain("/api/v1/orgs/company/workspaces/ws-tools/workers");
  expect(requests).not.toContain("/api/v1/orgs/company/workers");
  expect(requests).not.toContain("/api/v1/orgs/company/members");

  const screenshot = process.env.KRUN_WORKSPACE_SCREENSHOT;
  if (screenshot) {
    await page.setViewportSize({ width: 1280, height: 720 });
    await filter.selectOption("");
    await expect(tools).toBeVisible();
    const locations = [
      page.locator("aside").getByRole("link", { name: "Workers", exact: true }),
      filter,
      orders.getByRole("cell", { name: "Orders · Example Company" }),
    ];
    for (const [index, location] of locations.entries()) {
      await location.evaluate((element, number) => {
        const badge = document.createElement("div");
        const bounds = element.getBoundingClientRect();
        badge.textContent = String(number);
        Object.assign(badge.style, {
          position: "fixed",
          left: bounds.right - 10 + "px",
          top: bounds.top - 10 + "px",
          width: "24px",
          height: "24px",
          borderRadius: "999px",
          background: "#a5272b",
          color: "white",
          textAlign: "center",
          font: "bold 14px/24px sans-serif",
          zIndex: "99",
        });
        document.body.append(badge);
      }, index + 1);
    }
    await page.screenshot({ path: screenshot });
  }
});

test("resource navigation retains the workspace filter and prefills creation", async ({ page }) => {
  const other = {
    ...creationWorkspace(),
    workspace_id: "ws-b",
    organization_id: "org-b",
    organization_name: "org-b",
    name: "Team B",
  };
  await fixture(page, {
    ...createFixture,
    orgs: [organization("org-a"), organization("org-b")],
    actions: { "org-a": admin, "org-b": admin },
    workspaces: [creationWorkspace(), other],
  });
  await page.goto(origin + "/?page=workspaces&workspace=org-a&workspace_resource=workers");
  const filter = page.getByRole("combobox", { name: "按工作空间筛选" });
  await filter.selectOption("ws-a");

  const sidebar = page.locator("aside");
  await expect(sidebar.getByRole("group", { name: "计算", exact: true }).getByRole("link", { name: "Workers" })).toBeVisible();
  await expect(sidebar.getByRole("group", { name: "数据库", exact: true }).getByRole("link", { name: "Hyperdrive" })).toBeVisible();
  await expect(sidebar.getByRole("group", { name: "网络", exact: true }).getByRole("link", { name: "应用域名" })).toBeVisible();
  await expect(sidebar.getByRole("link", { name: "模型", exact: true })).toHaveCount(0);
  const buckets = sidebar.getByRole("group", { name: "存储", exact: true }).getByRole("link", { name: "对象存储", exact: true });
  await expect(buckets).toHaveAttribute("href", /workspace_filter=ws-a/);
  await buckets.click();
  await expect(filter).toHaveValue("ws-a");
  await page.reload();
  await expect(filter).toHaveValue("ws-a");

  await page.getByRole("button", { name: "创建桶", exact: true }).click();
  const dialog = page.getByRole("dialog");
  const picker = dialog.getByRole("combobox", { name: "所属工作空间" });
  await expect(picker).toHaveValue("ws-a");
  await expect(dialog.getByRole("button", { name: "继续" })).toBeEnabled();

  if (process.env.KRUN_WORKSPACE_PREFILL_SCREENSHOT) {
    await picker.evaluate((element) => {
      element.style.outline = "2px solid #a5272b";
      const badge = document.createElement("span");
      badge.textContent = "1";
      badge.style.cssText =
        "display:inline-grid;place-items:center;margin-left:8px;width:24px;height:24px;border-radius:50%;background:#a5272b;color:white;font-weight:bold";
      element.previousElementSibling?.append(badge);
    });
    await dialog.screenshot({ path: process.env.KRUN_WORKSPACE_PREFILL_SCREENSHOT });
  }

  await dialog.getByRole("button", { name: "继续" }).click();
  await expect(page.getByRole("dialog").getByText("所属工作空间：Team A", { exact: true })).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(filter).toHaveValue("ws-a");
  await expect(sidebar.getByRole("link", { name: "Hyperdrive" })).toHaveAttribute("href", /workspace_filter=ws-a/);

  await sidebar.getByRole("link", { name: "Hyperdrive" }).click();
  await expect(filter).toHaveValue("ws-a");
  await page.goBack();
  await expect(filter).toHaveValue("ws-a");
  await sidebar.getByRole("button", { name: "切换组织: org-a", exact: true }).click();
  await page.getByRole("menuitemradio", { name: "org-b" }).click();
  await expect(filter).toHaveValue("");
  await expect(filter.locator("option[value=ws-b]")).toHaveCount(1);
  await expect(page).not.toHaveURL(/workspace_filter=/);

  await filter.selectOption("ws-b");
  await filter.selectOption("");
  await sidebar.getByRole("link", { name: "Workers", exact: true }).click();
  await expect(filter).toHaveValue("");
});

test("bucket creation only offers writable workspaces and validates direct links", async ({ page }) => {
  const other = { ...creationWorkspace(), workspace_id: "ws-read", name: "Read only" };
  const { requests } = await fixture(page, {
    ...createFixture,
    workspaces: [creationWorkspace(), other],
    workspaceActions: {
      ...createFixture.workspaceActions,
      "ws-read": { "storage.object.read": true },
    },
  });
  const list = "/?page=workspaces&workspace=org-a&workspace_resource=buckets";
  await page.goto(origin + list + "&account=ws-read&create_resource=1");
  await expect(page.getByText("此工作空间无法创建该资源。")).toBeVisible();
  expect(requests).not.toContain("/api/v1/orgs/org-a/workspaces/ws-read/buckets");

  const writes = [];
  await page.route("**/api/v1/cloudflare/client/v4/accounts/ws-a/r2/buckets", (route) => {
    if (route.request().method() !== "POST") return route.fallback();
    writes.push(route.request().postDataJSON());
    return route.fulfill({ json: { success: true, result: { name: "images" } } });
  });
  await page.goto(origin + list + "&workspace_filter=ws-read");
  await page.getByRole("button", { name: "创建桶", exact: true }).click();
  const dialog = page.getByRole("dialog");
  const picker = dialog.getByRole("combobox", { name: "所属工作空间" });
  await expect(picker.locator("option")).toHaveCount(2);
  await expect(picker).toHaveValue("");
  await expect(dialog.getByRole("button", { name: "继续" })).toBeDisabled();
  await picker.selectOption("ws-a");
  await dialog.getByRole("button", { name: "继续" }).click();
  await expect(dialog.getByText("所属工作空间：Team A", { exact: true })).toBeVisible();
  await dialog.getByRole("textbox", { name: "桶名称" }).fill("images");
  await dialog.getByRole("button", { name: "创建桶", exact: true }).click();
  await expect(dialog).toBeHidden();
  expect(writes).toEqual([{ name: "images" }]);
});

test("domain creation and detail stay in the selected workspace", async ({ page }) => {
  await fixture(page, {
    ...createFixture,
    workspaceActions: { "ws-a": { ...admin, "worker.hostname.read": true } },
  });
  const hostname = "shop.example.test";
  const catalog = {
    items: [],
    suffixes: [{ id: "example", domain: "example.test", label: "Example" }],
    origins: [],
    can_manage: true,
  };
  const writes = [];
  await page.route("**" + scopedPath + "/domains", (route) => {
    if (route.request().method() !== "POST") return route.fulfill({ json: catalog });
    writes.push(route.request().postDataJSON());
    catalog.items = [{ host: hostname, routes: [], suffix_id: "example", revision: 1, type: "application" }];
    return route.fulfill({ status: 201, json: catalog.items[0] });
  });
  await page.goto(origin + "/?page=workspaces&workspace=org-a&workspace_resource=domains");
  await chooseCreationWorkspace(page, "申请域名");
  const dialog = page.getByRole("dialog");
  await dialog.getByRole("textbox", { name: "域名前缀" }).fill("shop");
  await dialog.getByRole("button", { name: "申请域名", exact: true }).click();
  await expect(dialog).toBeHidden();
  await page.getByRole("link", { name: hostname, exact: true }).click();
  await expect(page.getByText("所属工作空间：Team A · org-a", { exact: true })).toBeVisible();
  await expect(page.getByRole("button", { name: "编辑路由" })).toBeVisible();
  expect(writes).toEqual([{ suffix_id: "example", label: "shop" }]);
});

test("users must create a workspace before they can create resources", async ({ page }) => {
  const { requests } = await fixture(page, { actions: { "org-a": { ...admin, "workspace.create": true } } });
  await page.goto(origin + "/?workspace=org-a&page=workspaces&workspace_resource=workers");
  await expect(page.getByText("创建资源前，请先创建工作空间。")).toBeVisible();
  await expect(page.getByRole("link", { name: "管理本组织的工作空间" })).toHaveCount(0);
  await expect(page.getByRole("button", { name: "创建 Worker", exact: true })).toHaveCount(0);
  await page.getByRole("link", { name: "创建工作空间" }).click();
  const dialog = page.getByRole("dialog", { name: "创建工作空间" });
  await expect(dialog).toBeVisible();
  await expect(dialog.getByRole("button", { name: "创建工作空间" })).toBeDisabled();
  await dialog.getByRole("button", { name: "取消" }).click();
  await page.reload();
  await expect(page.getByText("暂无可访问的工作空间")).toBeVisible();
  await expect(dialog).toHaveCount(0);
  expect(requests.some((path) => path.endsWith("/workers"))).toBe(false);
});

test("old resource bookmarks open the corresponding workspace catalog without organization reads", async ({ page }) => {
  const { requests } = await fixture(page, {
    actions: { "org-a": { ...admin, "workspace.create": true, "worker.hostname.read": true } },
  });
  for (const [query, resource] of [
    ["workers", "workers"],
    ["buckets", "buckets"],
    ["hyperdrive", "hyperdrive"],
    ["domains", "domains"],
    ["workers&workers_tab=hostnames", "domains"],
  ]) {
    await page.goto(origin + "/?workspace=org-a&page=" + query);
    await expect(page.getByRole("link", { name: "创建工作空间" })).toBeVisible();
    expect(Object.fromEntries(new URL(page.url()).searchParams)).toEqual({
      page: "workspaces", workspace: "org-a", workspace_resource: resource,
    });
  }
  expect(requests.filter((path) => /\/(workers|buckets|domains|hyperdrive\/configs)$/.test(path))).toEqual([]);
});

test("a new user arriving through a resource link can create an organization first", async ({ page }) => {
  await fixture(page, { orgs: [] });
  for (const destination of ["workspaces", "workers", "buckets"]) {
    await page.goto(origin + "/?page=" + destination);
    await expect(page.getByRole("button", { name: "创建组织", exact: true })).toBeVisible();
    await expect(page.getByRole("link", { name: "创建工作空间" })).toHaveCount(0);
  }
});

async function platformFixture(page) {
  await fixture(page, {
    systemAdmin: true,
    orgs: [organization("org-a"), organization("org-b")],
    actions: { "org-a": admin, "org-b": admin },
    workspaces: [
      {
        workspace_id: "ws-b",
        organization_id: "org-b",
        organization_name: "org-b",
        name: "Team B",
      },
      {
        workspace_id: "ws-a",
        organization_id: "org-a",
        organization_name: "org-a",
        name: "Team A",
      },
    ],
    workspaceActions: { "ws-a": admin, "ws-b": admin },
  });
  const counts = {
    orgs: 8,
    users: 127,
    spaces: 29,
    workers: 86,
    buckets: 32,
    domains: 54,
    hyperdrive: 11,
    builds: 68,
    releases: 42,
    available: 40,
    failed: 2,
    denied: 3,
    queued: 4,
    retries: 0,
    risks: 5,
  };
  const items = {
    people: [
      {
        id: "user-demo",
        name: "林明",
        email: "lin@example.com",
        source: "OIDC",
        status: "active",
        organizations: "数据平台",
        workspaces: "数据服务 · developer",
        roles: "member @ org-a",
        keys: 3,
      },
    ],
    usage: [
      {
        id: "org-a",
        name: "数据平台",
        workers: 25,
        buckets: 9,
        builds: 41,
        active_builds: 2,
        artifact_bytes: 123000,
        seconds: 615,
        worker_limit: 50,
        bucket_limit: 10,
        build_limit: 4,
        byte_limit: 0,
        revision: 3,
      },
    ],
    activity: [
      {
        id: "build-example",
        kind: "build",
        state: "failed",
        worker: "metrics-service",
        worker_id: "worker-example",
        created_at: "2026-12-21T02:40:00Z",
        organization_name: "数据平台",
        env_name: "production",
        seconds: 53,
        wait_seconds: 2,
      },
    ],
  };
  await page.route("**/api/v1/system/reports/**", (route) => {
    const name = new URL(route.request().url()).pathname.split("/").at(-1);
    return route.fulfill({
      json:
        name === "overview"
          ? { counts, time: "2026-12-21T03:00:00Z", grafana: {} }
          : { items: items[name] || [] },
    });
  });
}

async function markPlatform(page, name, controls) {
  if (!process.env.KRUN_ADMIN_SCREENSHOTS) return;
  for (const [index, control] of controls.entries()) {
    await control.evaluate((element, number) => {
      const rect = element.getBoundingClientRect();
      const box = document.createElement("div");
      box.className = "platform-annotation";
      box.style.cssText =
        "position:fixed;border:2px solid #d14b20;border-radius:9px;z-index:9999;pointer-events:none;left:" +
        (rect.left - 3) +
        "px;top:" +
        (rect.top - 3) +
        "px;width:" +
        (rect.width + 6) +
        "px;height:" +
        (rect.height + 6) +
        "px";
      box.innerHTML =
        '<b style="position:absolute;right:-7px;top:-10px;width:22px;height:22px;color:white;background:#b63714;text-align:center;border-radius:50%;font:600 13px/22px system-ui">' +
        number +
        "</b>";
      document.body.append(box);
    }, index + 1);
  }
  await page.screenshot({ path: resolve(process.env.KRUN_ADMIN_SCREENSHOTS, name + ".png") });
  await page
    .locator(".platform-annotation")
    .evaluateAll((nodes) => nodes.forEach((n) => n.remove()));
}

test("platform Workers show creation times in server order", async ({ page }) => {
  await platformFixture(page);
  const items = [
    { id: "worker-reports", name: "reports-api", created_at: "2026-12-22T09:30:00Z" },
    { id: "worker-images", name: "images", created_at: "2026-12-21T07:15:00Z" },
    { id: "worker-events", name: "events", created_at: "2026-12-18T08:00:00Z" },
  ].map((item) => ({
    ...item, organization_id: "org-a", organization_name: "数据平台",
    workspace_id: "ws-a", workspace_name: "数据服务", pool: "default", enabled: true,
    bindings: item.name + ".example.com",
  }));
  await page.route("**/api/v1/system/inventory/workers?*", (route) => route.fulfill({ json: { items } }));
  await page.goto(origin + "/?view=system&page=workers&workspace=org-a");
  const rows = page.locator("tbody tr");
  await expect(rows).toHaveCount(items.length);
  for (const [i, item] of items.entries()) {
    await expect(rows.nth(i).locator("time")).toHaveAttribute("datetime", item.created_at);
  }
  await markPlatform(page, "platform-workers-order", [
    page.locator("aside").getByText("全平台 Workers", { exact: true }),
    rows.first().locator("time").locator(".."),
  ]);
  await page.setViewportSize({ width: 390, height: 720 });
  await page.addInitScript(() => localStorage.setItem("krun.theme", "dark"));
  await page.reload();
  await expect(page.locator("html")).toHaveClass(/dark/);
  await expect(rows.first().locator("time")).toBeVisible();
  await expect(rows.first()).toContainText("reports-api");
});

test("platform overview filters activity and preserves the system view", async ({ page }) => {
  await platformFixture(page);
  await page.goto(origin + "/?view=system&page=dashboard");
  const failed = page.getByRole("link", { name: /构建失败/ });
  await expect(failed).toBeVisible();
  await markPlatform(page, "platform-overview", [
    page.locator("aside").getByText("全局搜索"),
    failed,
    page.getByRole("button", { name: "资源池与探测" }),
  ]);
  const query = page.waitForRequest((r) => r.url().includes("/reports/activity?"));
  await failed.click();
  const params = new URL((await query).url()).searchParams;
  expect(params.get("status")).toBe("failed");
  expect(params.get("category")).toBe("build");
  expect(params.get("from")).toBe("2026-12-20T03:00:00.000Z");
  await expect(page.getByText("metrics-service")).toBeVisible();
  await expect(page).toHaveURL(/view=system/);
});

test("platform user disable requires confirmation and quotas use the displayed revision", async ({
  page,
}) => {
  await platformFixture(page);
  const writes = [];
  await page.route("**/api/v1/system/users/user-demo", (route) => {
    writes.push(route.request().postDataJSON());
    return route.fulfill({ json: {} });
  });
  await page.route("**/api/v1/system/limits/org-a", (route) => {
    writes.push(route.request().postDataJSON());
    return route.fulfill({ json: {} });
  });
  await page.goto(origin + "/?view=system&page=users");
  await page.getByText("林明").click();
  await markPlatform(page, "platform-user", [
    page.getByRole("button", { name: "停用" }),
    page.getByRole("link", { name: "权限诊断" }),
  ]);
  await page.getByRole("button", { name: "停用" }).click();
  expect(writes).toEqual([]);
  await page.getByRole("dialog", { name: "停用" }).getByRole("button", { name: "停用" }).click();
  await expect.poll(() => writes.length).toBe(1);
  await page.goto(origin + "/?view=system&page=usage");
  await page.getByRole("button", { name: "设置配额" }).click();
  const dialog = page.getByRole("dialog");
  await markPlatform(page, "platform-limits", [
    dialog.getByRole("spinbutton").first(),
    dialog.getByRole("button", { name: "保存配额" }),
  ]);
  await dialog.getByRole("spinbutton").first().fill("60");
  await dialog.getByRole("button", { name: "保存配额" }).click();
  await expect
    .poll(() => writes)
    .toEqual([
      { status: "disabled" },
      { workers: 60, buckets: 10, active_builds: 4, artifact_bytes: 0, revision: 3 },
    ]);
});

test("platform workspace bucket returns to the original filtered inventory", async ({ page }) => {
  await platformFixture(page);
  const item = {
    id: "bucket-b",
    name: "example-b",
    organization_id: "org-b",
    organization_name: "org-b",
    workspace_id: "ws-b",
    workspace_name: "Team B",
    enabled: true,
    revision: 1,
    created_at: "2026-01-01T00:00:00Z",
  };
  const base = "/api/v1/orgs/org-b/workspaces/ws-b/buckets/";
  await page.route("**/api/v1/system/inventory/buckets?*", (route) =>
    route.fulfill({ json: { items: [item] } }),
  );
  await page.route(
    (url) => url.pathname.startsWith(base),
    (route) =>
      route.fulfill({
        json: route.request().url().includes("/objects")
          ? { objects: [], delimited_prefixes: [], truncated: false, delivery_available: false }
          : item,
      }),
  );
  await page.goto(origin + "/?view=system&page=buckets&workspace=org-a&q=example");
  await page.getByRole("link", { name: item.name }).click();
  await expect(page.getByText(/所属工作空间：Team B/)).toBeVisible();
  await page.getByRole("link", { name: "返回资源列表" }).click();
  await expect(page.getByRole("heading", { name: "全平台 Bucket" })).toBeVisible();
  await expect(page.getByRole("search").getByRole("textbox")).toHaveValue("example");
  await expect(page).toHaveURL(/workspace=org-a/);
  await expect(page).toHaveURL(/view=system/);
});

test("platform short mobile screen supports dark mode, navigation and results", async ({
  page,
}) => {
  await platformFixture(page);
  await page.addInitScript(() => localStorage.setItem("krun.theme", "dark"));
  await page.setViewportSize({ width: 390, height: 520 });
  await page.goto(origin + "/?view=system&page=dashboard");
  await expect(page.getByRole("link", { name: /构建失败/ })).toBeVisible();
  await expect(page.locator("html")).toHaveClass(/dark/);
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
  await page.getByRole("button", { name: "打开导航" }).click();
  await page.locator("aside").getByText("用量与配额").click();
  await page.getByRole("button", { name: "设置配额" }).click();
  await page.getByRole("button", { name: "保存配额" }).scrollIntoViewIfNeeded();
  await expect(page.getByRole("button", { name: "保存配额" })).toBeInViewport();
});

test("platform role grants always send system scope rather than the selected organization", async ({
  page,
}) => {
  await platformFixture(page);
  const grants = [];
  await page.route("**/api/v1/system/role-assignments", (route) => {
    if (route.request().method() === "POST") grants.push(route.request().postDataJSON());
    return route.fulfill({ json: { items: [] } });
  });
  await page.goto(origin + "/?view=system&page=roles&workspace=org-a");
  await page.getByRole("button", { name: "授予角色" }).first().click();
  await page.route("**/api/v1/system/users/search?q=demo", (route) =>
    route.fulfill({ json: { items: [{ user_id: "user-demo", name: "Demo", external_id: "demo", source_id: "SSO" }] } }),
  );
  const input = page.getByRole("dialog").getByRole("textbox");
  await input.fill("demo");
  await page.getByRole("dialog").getByRole("option", {name: /user-demo/}).click();
  await expect(input).toHaveValue("user-demo");
  await page.route("**/api/v1/system/users/search?q=user-demo", (route) =>
    route.fulfill({ json: { items: [{ user_id: "user-demo", name: "Demo", external_id: "demo", source_id: "SSO" }] } }),
  );
  await input.fill("");
  await input.evaluate((field) => {
    const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value").set;
    setter.call(field, "user-demo");
    field.dispatchEvent(new InputEvent("input", { bubbles: true, inputType: "insertFromPaste" }));
  });
  await expect(page.getByRole("dialog").getByRole("status")).toHaveText("Demo · demo · SSO");
  await page.getByRole("dialog").getByRole("button", { name: "保存" }).click();
  await expect.poll(() => grants.length).toBe(1);
  expect(grants[0]).toMatchObject({
    scope_kind: "system",
    scope_id: "system",
    subject_id: "user-demo",
    role_id: "system_admin",
  });
});

test("platform dashboard loads the configured Grafana views at the selected range", async ({
  page,
}) => {
  await platformFixture(page);
  await page.route("**/api/v1/system/reports/overview", (route) =>
    route.fulfill({
      json: {
        time: "2026-12-21T00:00:00Z",
        counts: {},
        grafana: {
          usage: "https://grafana.example.com/d/krun-platform-usage",
          runtime: "https://grafana.example.com/d/krun-workers-runtime",
        },
      },
    }),
  );
  await page.route("https://grafana.example.com/**", (route) =>
    route.fulfill({ contentType: "text/html", body: "Grafana" }),
  );
  await page.goto(origin + "/?view=system&page=dashboard");
  await expect(page.locator("iframe")).toHaveAttribute("src", /krun-platform-usage.*from=now-24h/);
  await page.getByRole("button", { name: "资源池与探测" }).click();
  await page.getByRole("combobox", { name: "时间范围" }).selectOption("7d");
  await expect(page.locator("iframe")).toHaveAttribute("src", /krun-workers-runtime.*from=now-7d/);
});

test("personal and managed catalogs stay separate when searching and switching organizations", async ({ page }) => {
  const own = { ...organization("org-team"), name: "产品团队" };
  const other = { ...organization("org-ops"), name: "数据平台", full_name: "研发中心 / 数据平台", short_name: "analytics" };
  const project = { workspace_id: "ws-own", name: "产品站点", organization_id: own.id, organization_name: own.name };
  const external = { workspace_id: "ws-external", name: "数据分析", organization_id: other.id, organization_name: other.name };
  const shared = { ...external, workspace_id: "ws-shared", name: "合作项目" };
  await fixture(page, {
    systemAdmin: true,
    orgs: [other, own],
    personalOrgs: [own],
    actions: { [own.id]: admin, [other.id]: admin },
    workspaces: [project, external, shared],
    personalWorkspaces: [project, shared],
  });
  await page.route("**/api/v1/system/reports/usage?*", route =>
    route.fulfill({ json: { items: [other, own].map((org, index) => ({...org, members: 4 + index, workspaces: 2 - index, workers: 8 + index, buckets: 3})) } }));
  await page.goto(origin + "/?page=workspaces&workspace=analytics");
  await expect(page.getByText(project.name)).toBeVisible();
  await expect(page.getByText(shared.name)).toBeVisible();
  await expect(page.getByText(external.name)).toHaveCount(0);
  const trigger = page.getByRole("button", { name: "切换组织: 产品团队" });
  await trigger.click();
  await expect(page.getByRole("menuitemradio")).toHaveCount(1);
  await page.keyboard.press("Escape");
  await page.getByRole("button", { name: "平台管理", exact: true }).click();
  await page.locator("aside").getByRole("button", {name:"组织目录"}).click();
  await expect(page.getByRole("heading", {name:"组织目录"})).toBeVisible();
  await trigger.click();
  const search = page.getByRole("searchbox", { name: "搜索组织名称、短名或 ID" });
  await expect(search).toBeFocused();
  await search.fill("missing");
  await expect(page.getByText("没有匹配的组织")).toBeVisible();
  for (const input of ["数据", "研发中心", "ORG-OPS", "Analytics"]) {
    await search.fill(input);
    await expect(page.getByRole("menuitemradio")).toHaveCount(1);
    await expect(page.getByRole("menuitemradio")).toContainText(other.name);
  }
  await markPlatform(page, "platform-organization-search", [page.locator("aside button[aria-label^=切换组织]"), search, page.getByRole("menuitemradio")]);
  await search.press("Enter");
  await expect(page.getByText(external.name)).toBeVisible();
  await expect(page.getByText(project.name)).toHaveCount(0);
  await expect(page).toHaveURL(/view=manage/);
  await page.reload();
  await expect(page.getByText(external.name)).toBeVisible();
  await expect(page.locator("aside").getByRole("link", {name:"Workers", exact:true})).toHaveAttribute("href", /view=manage/);
  await page.getByRole("link", { name: "返回我的组织" }).click();
  await expect(trigger).toBeVisible();
  await expect(page.getByText(project.name)).toBeVisible();
  await expect(page.getByText(external.name)).toHaveCount(0);
});

test("department members see names without resource links or permission requests", async ({ page }) => {
  const { requests } = await fixture(page, {
    orgs: [{ ...organization("org-a"), name: "数据平台" }, organization("org-b")],
    directory: { "org-a": [{ name: "业务报表" }] },
  });
  await page.goto(origin + "/?page=workspaces&workspace=org-a");
  const directory = page.getByRole("region", { name: "部门工作空间" });
  await expect(directory.getByText("业务报表")).toBeVisible();
  await expect(directory.getByText(/仅名称可见/)).toBeVisible();
  await expect(directory.locator("a,button")).toHaveCount(0);
  await expect(page.getByText("暂无可访问的工作空间")).toHaveCount(0);
  await markPlatform(page, "department-workspaces", [directory.getByText("业务报表"), directory.getByText(/仅名称可见/)]);
  for (const name of ["Workers", "对象存储", "Hyperdrive", "应用域名"]) {
    await page.locator("aside").getByRole("link", { name, exact: true }).click();
    await expect(page.getByText("请联系组织管理员创建工作空间并授予访问权限。")).toBeVisible();
    await expect(page.getByText("业务报表")).toHaveCount(0);
  }
  expect(requests.some((path) => path.includes("/workspaces/") || path.includes("/accounts/"))).toBe(false);
  await page.goto(origin + "/?page=workspaces&workspace=org-b");
  await expect(page.getByText("暂无可访问的工作空间")).toBeVisible();
  await expect(directory).toHaveCount(0);
});

test("platform admin sees department names without management shortcuts or implicit access", async ({ page }) => {
  const org = { ...organization("org-a"), name: "数据平台", short_name: "analytics" };
  const team = { ...creationWorkspace(), name: "数据分析", organization_name: org.name };
  await fixture(page, {
    systemAdmin: true, selfService: false, orgs: [org], workspaces: [team], personalWorkspaces: [],
    // Old servers returned a management ID. It must not become an admin link.
    directory: { "org-a": [{ name: team.name, management_id: team.workspace_id }] },
  });
  const list = origin + "/?page=workspaces&workspace=org-a";
  const permissions = [];
  page.on("request", request => {
    const url = new URL(request.url());
    if (url.pathname.endsWith("/permissions")) permissions.push(url.searchParams.get("view"));
  });
  await page.goto(list);
  const directory = page.getByRole("region", {name: "部门工作空间"});
  await expect(directory.getByText(team.name)).toBeVisible();
  await expect(directory.getByText(/仅名称可见/)).toBeVisible();
  await expect(directory.getByRole("link")).toHaveCount(0);
  await expect(page.getByRole("main").getByText(/平台管理/)).toHaveCount(0);
  await expect(page.getByRole("button",{name:"创建工作空间"})).toHaveCount(0);
  const toggle = page.getByRole("button",{name:"平台管理",exact:true});
  await markPlatform(page, "platform-workspace-scope", [directory.getByText(team.name), toggle]);
  expect(permissions).toContain("mine");
  await toggle.click();
  await page.locator("aside").getByRole("button",{name:"组织目录"}).click();
  await expect(page.getByRole("button",{name:"创建组织",exact:true})).toBeVisible();
  await page.getByRole("button",{name:"切换组织: 数据平台"}).click();
  await page.getByRole("menuitemradio").click();
  await expect(page).toHaveURL(/view=manage/);
  await expect(page.getByText(team.name)).toBeVisible();
  expect(permissions.at(-1)).toBe(null);
  await page.getByRole("link", { name: "返回我的组织" }).click();
  await expect(directory.getByText(/仅名称可见/)).toBeVisible();
  await page.setViewportSize({width:390,height:600});
  await page.goto(list + "&workspace_resource=workers");
  await expect(page.getByText("请联系组织管理员创建工作空间并授予访问权限。")).toBeVisible();
  await expect(page.getByRole("main").getByText(/平台管理/)).toHaveCount(0);
});

for (const systemAdmin of [true, false]) {
  test(`workspace creation opens the correct catalog for ${systemAdmin ? "platform" : "organization"} admins`, async ({ page }) => {
    const team = creationWorkspace();
    const { state } = await fixture(page, {
      systemAdmin,
      actions: { "org-a": { ...admin, "workspace.create": true } },
      workspaces: [],
      personalWorkspaces: [],
    });
    await page.route("**/api/v1/orgs/org-a/workspaces", async (route) => {
      expect(route.request().method()).toBe("POST");
      expect(route.request().postDataJSON()).toEqual({ name: team.name });
      state.workspaces.push(team);
      state.personalWorkspaces.push(team);
      await route.fulfill({ status: 201, json: team });
    });
    await page.goto(origin + "/?page=workspaces&workspace=org-a");
    await page.getByRole("button", { name: "创建工作空间", exact: true }).click();
    const dialog = page.getByRole("dialog");
    await dialog.getByRole("textbox", { name: "工作空间名称" }).fill(team.name);
    await dialog.getByRole("button", { name: /^创建工作空间/ }).click();
    await expect(page.getByRole("heading", { name: team.name })).toBeVisible();
    expect(new URL(page.url()).searchParams.get("view")).toBeNull();
    await page.getByRole("link", { name: "返回工作空间列表" }).click();
    await expect(page.getByText(team.name)).toBeVisible();
  });
}

test("administrator without memberships never falls back to platform organizations", async ({ page }) => {
  await fixture(page, {
    systemAdmin: true,
    personalOrgs: [],
    personalWorkspaces: [],
    orgs: [organization("org-foreign")],
  });
  await page.goto(origin + "/?view=system&page=orgs");
  await expect(page.getByRole("button", { name: "切换组织: org-foreign" })).toBeVisible();
  await page.getByRole("button", { name: "返回组织", exact: true }).click();
  await expect(page.getByRole("heading", {name:"你还没有加入任何组织"})).toBeVisible();
  await expect(page.getByText("org-foreign")).toHaveCount(0);
  await expect(page).not.toHaveURL(/org-foreign/);
});

test("organization invitation explains separate workspace grants", async ({ page }) => {
  await fixture(page, { actions: { "org-a": { ...admin, "member.manage": true, "iam.grant": true } } });
  await page.route("**/api/v1/orgs/org-a/members", route => route.fulfill({ json: {items: [
    { user_id: "usr-example", name: "部门同事", status: "active", source_id: "SSO", membership: "member", directory_synced:true, directory_only: true },
  ]} }));
  await page.goto(origin + "/?page=members&workspace=org-a");
  const identity = page.getByRole("row").filter({hasText:"usr-example"}).getByText("组织成员", { exact: true });
  await expect(identity).toBeVisible();
  await expect(page.getByRole("button", { name: "移除", exact: true })).toHaveCount(0);
  await markPlatform(page, "department-member", [identity, page.getByText("由部门同步", { exact: true })]);
  await page.getByRole("button", { name: "邀请成员", exact: true }).click();
  const dialog = page.getByRole("dialog");
  const role = dialog.getByText("组织成员", { exact: true });
  await expect(role).toBeVisible();
  await markPlatform(page, "organization-invite", [role, dialog.getByText("更多设置"), dialog.getByRole("button", { name: "生成邀请链接" })]);
});

test("workspace hub distinguishes names, grants and product access", async ({ page }) => {
  const own = { ...creationWorkspace(), name: "数据看板" };
  const shared = { ...own, name: "指标归档", workspace_id: "ws-b", manage_members: false };
  const { requests } = await fixture(page, {
    actions: { "org-a": { "organization.read": true, "workspace.create": true } },
    orgs: [{ ...organization("org-a"), name: "数据平台" }],
    workspaces: [own, shared],
    directory: { "org-a": [{ name: "业务报表" }] },
    workspaceActions: { "ws-b": { "storage.object.read": true } },
  });
  await page.goto(origin + "/?page=workspaces&workspace=org-a");
  const nav = page.locator("aside").getByRole("button", { name: "工作空间", exact: true });
  await expect(nav).toHaveAttribute("aria-current", "page");
  const search = page.getByRole("searchbox", { name: "搜索工作空间名称或 ID" });
  await expect(page.getByText("可管理协作者")).toBeVisible();
  await expect(page.getByText("仅名称可见", { exact: false })).toBeVisible();
  const create = page.getByRole("button", { name: "创建工作空间", exact: true });
  await markPlatform(page, "workspace-hub", [nav, search, page.getByText("可管理协作者"), create]);
  await create.click();
  const dialog = page.getByRole("dialog");
  const name = dialog.getByRole("textbox", { name: "工作空间名称" });
  await name.fill("   ");
  const save = dialog.getByRole("button", { name: "创建工作空间" });
  await expect(save).toBeDisabled();
  await name.fill("订单服务");
  await expect(save).toBeEnabled();
  await markPlatform(page, "workspace-create", [dialog.getByText(/在 数据平台 创建工作空间/), name, save]);
  await dialog.getByRole("button", { name: "取消" }).click();
  await expect(dialog).toBeHidden();
  await search.fill("报表");
  await expect(page.getByText("业务报表")).toBeVisible();
  await expect(page.getByText(shared.name)).toHaveCount(0);
  await search.fill("WS-B");
  await expect(page.getByText("业务报表")).toHaveCount(0);
  expect(requests.some(path => path.includes("/workspaces/ws-"))).toBe(false);
  await page.getByText(shared.name).click();
  const resources = page.getByRole("region", { name: "工作空间资源" });
  await expect(resources.getByRole("link")).toHaveCount(1);
  await expect(resources.getByRole("link", { name: "对象存储" })).toHaveAttribute("href", /workspace_filter=ws-b/);
  await expect(page.locator("aside").getByRole("link", { name: "对象存储" })).toHaveAttribute("href", /workspace_filter=ws-b/);
  await expect(page.getByText("工作空间角色授权")).toHaveCount(0);
  await resources.getByRole("link").click();
  await expect(page).toHaveURL(/workspace_resource=buckets/);
  await expect(page.getByRole("combobox", {name:"按工作空间筛选"})).toHaveValue("ws-b");
  await nav.click();
  await expect(search).toBeVisible();
  await page.getByRole("button", { name: "切换深色主题", exact: true }).click();
  await page.setViewportSize({ width: 390, height: 740 });
  await expect(page.getByText(own.name)).toBeVisible();
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
});

test("workspace administrators delegate independent product roles", async ({ page }) => {
  const workspace = { ...creationWorkspace(), name: "数据看板", organization_name: "数据平台" };
  const workspace_roles = {
    workers_read: ["worker.read"], developer: ["worker.create"], hyperdrive_read: ["hyperdrive.read"],
    workspace_admin: ["workspace.member.manage"],
  };
  await fixture(page, { ...createFixture, workspaces: [workspace], orgs: [{ ...organization("org-a"), name: "数据平台" }],
    workspaceActions: { "ws-a": { ...admin, "worker.hostname.read": true } }, permissionCatalog: {
    actions: {}, environments: ["global"], workspace_roles,
  } });
  const assignments = [{ assignment_id: "a", subject_name: "项目维护人", subject_id: "usr-owner", role_id: "workspace_admin", revoke_blocked: true }];
  await page.route("**/workspaces/ws-a/role-assignments", async (route) => {
    if (route.request().method() === "POST") {
      const data = route.request().postDataJSON();
      expect(data).toEqual({ subject_kind: "user", subject_id: "usr-example", role_id: "hyperdrive_read" });
      assignments.push({ ...data, assignment_id: "b" });
    }
    await route.fulfill({ json: {items: assignments} });
  });
  await page.goto(origin + "/?page=workspaces&workspace=org-a&account=ws-a");
  const heading = page.getByText("工作空间角色授权", {exact:true});
  const products = page.getByRole("region", { name: "工作空间资源" });
  await expect(products.getByRole("link")).toHaveCount(4);
  await markPlatform(page, "workspace-detail", [page.getByText(/工作空间 ID ws-a/), products, heading, page.getByText("工作空间协作者", { exact: true })]);
  await heading.click();
  const panel = page.locator("details").filter({ has: heading });
  const select = panel.getByRole("combobox", {name:"角色",exact:true});
  await expect(select.locator("option")).toHaveCount(3);
  await select.selectOption("hyperdrive_read");
  const user = panel.getByRole("textbox");
  await page.route("**/workspaces/ws-a/users/search?*", async route=>{
    expect(new URL(route.request().url()).searchParams.get("q")).toBe("lin");
    await route.fulfill({json:{items:[
      {user_id:"usr-same-name",name:"林晓",source_id:"SSO",external_id:"linxiao2"},
      {user_id:"usr-example",name:"林晓",source_id:"SSO",external_id:"linxiao"}
    ]}});
  });
  await user.fill("lin");
  await expect(panel.getByRole("option",{name:/usr-example/})).toBeVisible();
  await user.press("ArrowDown");
  await user.press("ArrowDown");
  await user.press("Enter");
  await expect(user).toHaveValue("usr-example");
  const save = panel.getByRole("button", {name:"授予角色"});
  await markPlatform(page,"workspace-product-roles",[heading,user,select,save]);
  await save.click();
  await expect(panel.getByRole("button",{name:"撤销角色"})).toHaveCount(1);
  await page.getByRole("button", {name:"切换深色主题",exact:true}).click();
  await page.setViewportSize({width:390,height:600});
  await expect(panel.getByText("usr-example")).toBeVisible();
  expect(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth)).toBe(true);
});

test("organization administrators grant a product role at workspace scope", async ({ page }) => {
  await fixture(page,{...createFixture,permissionCatalog:{actions:{},roles:["organization_super_admin","organization_admin","organization_read","organization_audit","all_workspaces_admin","resource_editor","viewer"],organization_roles:{organization_super_admin:["organization.read","organization.update","organization.delete","member.read","member.manage","iam.read","iam.grant","iam.revoke","audit.read","workspace.create"]},environments:["global","production"],workspace_roles:{workers_read:["worker.read"],r2_read:["storage.object.read"]}}});
  await page.goto(origin+"/?page=roles&workspace=org-a");
  await page.getByRole("button",{name:"授予角色",exact:true}).first().click();
  const form=page.getByRole("dialog");
  await page.route("**/orgs/org-a/users/search?*", async route=>{
    const q=new URL(route.request().url()).searchParams.get("q");
    await route.fulfill({json:{items:q==="lin"?[
      {user_id:"usr-3472d84fca560b21c9a044df",name:"林晓",source_id:"SSO",external_id:"linxiao"},
      {user_id:"usr-9804f2dd23174132a88fd403",name:"林晓",source_id:"SSO",external_id:"linxiao2"}
    ]:[]}});
  });
  const lookup=form.getByRole("textbox",{name:"本地用户 ID"});
  await lookup.fill("no-match");
  await expect(form.getByText("未找到可选用户，请核对账号和授权范围。")).toBeVisible();
  await lookup.fill("lin");
  const candidate=form.getByRole("option",{name:/linxiao2/});
  await expect(candidate).toBeVisible();
  await markPlatform(page,"user-search",[lookup,candidate]);
  await candidate.click();
  await expect(lookup).toHaveValue("usr-9804f2dd23174132a88fd403");
  await expect(form.getByRole("listbox")).toHaveCount(0);
  const identity=form.getByText("林晓 · linxiao2 · SSO",{exact:true});
  await expect(identity).toBeVisible();
  await markPlatform(page,"user-selected",[lookup,identity,form.getByRole("button",{name:"保存",exact:true})]);
  await lookup.fill("usr-example");
  const role = form.getByRole("combobox",{name:"角色",exact:true});
  await role.selectOption("organization_super_admin");
  const notice=form.getByText("管理组织、成员和授权。访问工作空间需要另行授权。");
  await expect(notice).toBeVisible();
  await markPlatform(page,"organization-admin-scope",[form.getByRole("combobox",{name:"资源范围"}),role,notice]);
  await role.selectOption("all_workspaces_admin");
  await expect(form.getByText("管理本组织现有和未来的全部工作空间，不授予组织管理权限。")).toBeVisible();
  await form.getByRole("combobox",{name:"资源范围"}).selectOption("workspace");
  await form.getByRole("textbox",{name:"工作空间 ID"}).fill("ws-a");
  await form.getByRole("combobox",{name:"角色",exact:true}).selectOption("r2_read");
  await expect(form.getByRole("checkbox")).toHaveCount(0);
  const request=page.waitForRequest(r=>r.method()==="POST"&&r.url().endsWith("/role-assignments"));
  await markPlatform(page,"organization-product-roles",[form.getByRole("combobox",{name:"资源范围"}),form.getByRole("textbox",{name:"工作空间 ID"}),form.getByRole("combobox",{name:"角色",exact:true})]);
  await form.getByRole("button",{name:"保存"}).click();
  expect((await request).postDataJSON()).toMatchObject({role_id:"r2_read",scope_kind:"workspace",scope_id:"ws-a",conditions:{environments:[]}});
});

test("workspace route permissions are limited to the selected zone", async ({ page }) => {
  const zone = { id: "1234567890abcdef1234567890abcdef", name: "apps.example.com", can_edit: true };
  const workspace = { ...creationWorkspace(), name: "订单服务", organization_name: "数据平台" };
  const workspace_roles = { workers_read: ["worker.read"], zone_routes_read: ["worker.hostname.read"], zone_routes_edit: ["worker.hostname.manage"] };
  const { state } = await fixture(page, { ...createFixture, orgs: [{...organization("org-a"), name:"数据平台"}], workspaces:[workspace],
    permissionCatalog: {actions:{}, environments:["global"], workspace_roles} });
  await page.route("**/workspaces/ws-a/permissions?view=mine",route=>route.fulfill({json:{actions:workspace.manage_members?{...admin,"worker.hostname.read":true}:{},route_zones:[zone]}}));
  await page.route("**/zones/*/workers/routes",route=>route.fulfill({json:{success:true,result:[{id:"r1",pattern:"shop.apps.example.com/api/*",script:"orders"}]}}));
  const grants=[];
  await page.route("**/workspaces/ws-a/role-assignments", async route=>{
    if(route.request().method()==="POST") grants.push({...route.request().postDataJSON(),assignment_id:"a"});
    await route.fulfill({json:{items:grants}});
  });
  await page.goto(origin+"/?page=workspaces&workspace=org-a&account=ws-a");
  await page.getByText("工作空间角色授权", {exact:true}).click();
  const user=page.getByRole("textbox", {name:"用户 ID"});
  await user.fill("usr-example");
  const role=page.getByRole("combobox",{name:"角色",exact:true});
  await role.selectOption("zone_routes_read");
  const save=page.getByRole("button", {name:"授予角色"});
  await expect(save).toBeDisabled();
  const zones=page.getByRole("combobox",{name:"Workers 路由区域"});
  await zones.selectOption(zone.id);
  await markPlatform(page,"zone-grant",[user,role,zones,save]);
  await save.click();
  await expect(page.getByRole("button",{name:"撤销角色"})).toBeVisible();
  expect(grants[0]).toMatchObject({role_id:"zone_routes_read",conditions:{zone_id:zone.id}});
  state.workspaces[0].manage_members=false;
  zone.can_edit=false;
  await page.reload();
  await page.getByText("apps.example.com · 只读").click();
  const route=page.getByText("shop.apps.example.com/api/* → orders");
  await expect(route).toBeVisible();
  await expect(page.getByText("工作空间角色授权")).toHaveCount(0);
  await expect(page.getByRole("region",{name:"工作空间资源"}).getByRole("link")).toHaveCount(0);
  await markPlatform(page,"zone-routes",[page.getByText("apps.example.com · 只读"),page.getByText(/Zone ID · /),route]);
});
