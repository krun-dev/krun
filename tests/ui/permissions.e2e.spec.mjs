import { test, expect } from "@playwright/test";
import { randomUUID } from "node:crypto";

// Real static SPA, session cookies/CSRF, Go and PostgreSQL. Run through
// scripts/test-object-browser.sh, which provides isolated identities and data.
test.skip(!process.env.KRUN_IAM_E2E, "Requires the isolated IAM browser fixture");
test.describe.configure({ mode: "serial" });

let admin;
let member;
let viewer;
let organization;
let viewerID;
const errors = [];
const cfBuckets = () => `/api/v1/cloudflare/client/v4/accounts/${organization.id}/r2/buckets`;
const orgPath = () => `/api/v1/orgs/${organization.id}`;

async function api(context, path, method = "GET", data, expected = 200) {
  const headers = { origin: new URL(process.env.KRUN_UI_ORIGIN).origin };
  if (method !== "GET") {
    const csrf = await context.request.post("/api/auth/csrf", { headers });
    expect(csrf.ok()).toBeTruthy();
    headers["X-CSRF-Token"] = (await csrf.json()).csrf_token;
  }
  const response = await context.request.fetch(path, { method, headers, data });
  expect(response.status(), `${method} ${path}: ${await response.text()}`).toBe(expected);
  return response.status() === 204 ? undefined : response.json();
}

async function login(browser, provider) {
  const context = await browser.newContext({ baseURL: process.env.KRUN_UI_ORIGIN });
  await context.addInitScript(() => localStorage.setItem("krun.language", "zh-CN"));
  const page = await context.newPage();
  page.on("pageerror", (error) => errors.push(error.message));
  await page.goto("/?page=login");
  await page.locator(`form[action="/api/auth/${provider}/login"]`).getByRole("button").click();
  await expect(page.getByRole("button", { name: "退出登录", exact: true })).toBeVisible();
  return { context, page };
}

test.beforeAll(async ({ browser }) => {
  admin = await login(browser, "ui-dev");
  member = await login(browser, "ui-member");
  viewer = await login(browser, "ui-viewer");
});
test.afterEach(() => expect(errors).toEqual([]));
test.afterAll(async () => {
  await Promise.all([admin?.context.close(), member?.context.close(), viewer?.context.close()]);
});

test("ordinary users create their own organization without gaining system or cross-organization access", async () => {
  const page = member.page;
  await expect(page.getByRole("heading", { name: "你还没有加入任何组织" })).toBeVisible();
  await expect(page.locator("aside nav button")).toHaveText(["概览", "工作空间"]);
  expect((await api(member.context, "/api/auth/me")).system_admin).toBe(false);

  await page.getByRole("button", { name: "创建组织", exact: true }).click();
  const name = "Self-service IAM " + randomUUID().slice(0, 8);
  const dialog = page.getByRole("dialog");
  await dialog.getByRole("textbox", { name: "组织名称", exact: true }).fill(name);
  await dialog.getByRole("button", { name: "创建组织", exact: true }).click();
  await expect(dialog).not.toBeVisible();
  await expect(page.getByRole("heading", { name: "工作空间", exact: true })).toBeVisible();
  organization = (await api(member.context, "/api/v1/orgs")).items.find((org) => org.name === name);
  expect(organization).toBeTruthy();
  const permissions = await api(member.context, orgPath() + "/permissions");
  expect(permissions.actions["iam.read"]).toBe(true);
  expect(permissions.actions["storage.object.read"]).toBe(false);
  expect(permissions.actions["workspace.create"]).toBe(true);
  expect(permissions.actions["audit.read"]).toBe(true);
  await api(member.context, orgPath() + "/audit");
  await expect(
    page.locator("aside nav").getByRole("button", { name: "组织成员", exact: true }),
  ).toBeVisible();
  await expect(page.getByRole("button", { name: "平台管理", exact: true })).toHaveCount(0);
  await api(member.context, "/api/v1/system/users", "GET", undefined, 403);
  await api(member.context, "/api/v1/system/role-assignments", "GET", undefined, 403);

  const other = await api(
    admin.context,
    "/api/v1/orgs",
    "POST",
    { name: "Other isolated team" },
    201,
  );
  await api(member.context, `/api/v1/orgs/${other.id}/permissions`, "GET", undefined, 404);
  await api(member.context, `/api/v1/orgs/${other.id}/members`, "GET", undefined, 403);
  expect((await api(member.context, "/api/auth/me")).system_admin).toBe(false);
});

test("viewer permissions drive navigation and cannot be bypassed through URLs or API requests", async () => {
  viewerID = (await api(viewer.context, "/api/auth/me")).user.user_id;
  await api(admin.context, orgPath() + "/members", "POST", { user_id: viewerID }, 201);
  await api(
    admin.context,
    orgPath() + "/role-assignments",
    "POST",
    {
      subject_kind: "user",
      subject_id: viewerID,
      role_id: "viewer",
      scope_kind: "organization",
      scope_id: organization.id,
      conditions: {},
    },
    201,
  );
  const page = viewer.page;
  await page.goto(`/?page=workspaces&workspace_resource=workers&workspace=${organization.id}`);
  await expect(page.getByRole("heading", { name: "Workers", exact: true })).toBeVisible();
  await expect(page.locator("aside nav button")).toHaveText([
    "概览",
    "工作空间",
    "权限检查",
    "API 密钥",
    "Git 仓库授权",
  ]);
  await expect(page.getByRole("button", { name: "创建 Worker", exact: true })).toHaveCount(0);
  const permissions = await api(viewer.context, orgPath() + "/permissions");
  expect(permissions.actions["worker.list"]).toBe(true);
  expect(permissions.actions["iam.read"]).toBe(false);
  expect(permissions.actions["storage.object.read"]).toBe(true);
  expect(permissions.actions["storage.object.write"]).toBe(false);

  const { result: bucket } = await api(
    admin.context,
    cfBuckets(),
    "POST",
    { name: "viewer-" + randomUUID().slice(0, 8) },
    200,
  );
  await page.goto(`/?page=buckets&workspace=${organization.id}&bucket=${bucket.name}`);
  await expect(page.getByRole("button", { name: "创建桶", exact: true })).toHaveCount(0);
  await expect(page.getByRole("heading", { name: bucket.name, exact: true })).toBeVisible();
  await expect(page.getByRole("button", { name: "停用", exact: true })).toHaveCount(0);
  await expect(page.getByText("目录为空", { exact: true })).toBeVisible();
  await expect(page.getByRole("button", { name: "上传文件", exact: true })).toHaveCount(0);
  await api(viewer.context, cfBuckets(), "POST", { name: "cannot-create" }, 403);
  await api(
    viewer.context,
    `${orgPath()}/buckets/${bucket.name}/objects/access`,
    "POST",
    { operation: "upload", key: "denied.txt", size: 1 },
    403,
  );

  for (const section of ["members", "roles", "audit", "users"]) {
    await page.goto(`/?page=${section}&workspace=${organization.id}&view=system`);
    await expect(page.getByRole("heading", { name: "组织概览", exact: true })).toBeVisible();
  }
  for (const path of [
    orgPath() + "/members",
    orgPath() + "/role-assignments",
    "/api/v1/system/users",
  ]) {
    await api(viewer.context, path, "GET", undefined, 403);
  }
  await api(
    viewer.context,
    orgPath() + "/role-assignments",
    "POST",
    {
      subject_kind: "user",
      subject_id: viewerID,
      role_id: "org_admin",
      scope_kind: "organization",
      scope_id: organization.id,
      conditions: {},
    },
    403,
  );
});

test("the role picker separates organization and workspace roles and a member can work without organization management", async () => {
  const roles = await api(admin.context, "/api/v1/roles");
  expect(roles.roles).toEqual(["system_admin", "organization_super_admin", "organization_admin", "organization_read", "organization_audit", "all_workspaces_admin", "resource_editor", "viewer"]);
  const ownerPage = member.page;
  await ownerPage.goto(`/?page=roles&workspace=${organization.id}`);
  await ownerPage.getByRole("button", { name: "授予角色", exact: true }).click();
  const dialog = ownerPage.getByRole("dialog");
  const roleSelect = dialog.getByRole("combobox", { name: "角色", exact: true });
  await expect(roleSelect.locator("option")).toHaveText([
    "组织管理员",
    "组织设置管理员",
    "组织只读",
    "组织审计",
    "全部工作空间管理员",
    "组织直属资源编辑",
    "只读",
  ]);
  const lookup = dialog.getByRole("textbox", { name: /本地用户 ID/ });
  const person = (await api(viewer.context, "/api/auth/me")).user;
  await lookup.fill(person.name);
  await dialog.getByRole("option", { name: new RegExp(viewerID) }).click();
  await expect(lookup).toHaveValue(viewerID);
  await roleSelect.selectOption("resource_editor");
  await dialog.getByRole("button", { name: "保存", exact: true }).click();
  await expect(dialog).not.toBeVisible();
  const grants = await api(member.context, orgPath() + "/role-assignments");
  const grant = grants.items.find((item) => item.subject_id === viewerID && item.role_id === "resource_editor");
  expect(grant).toBeTruthy();
  const permissions = await api(viewer.context, orgPath() + "/permissions");
  expect(permissions.actions["worker.create"]).toBeUndefined();
  expect(permissions.actions["storage.bucket.create"]).toBe(true);
  expect(permissions.actions["iam.grant"]).toBe(false);
  expect(permissions.actions["organization.update"]).toBe(false);
  const workspace = await api(member.context, orgPath() + "/workspaces", "POST", { name: "Member workspace" }, 201);
  const scope = orgPath() + "/workspaces/" + workspace.workspace_id;
  const invite = await api(member.context, scope + "/invitations", "POST", { user_id: viewerID, role: "workspace_admin" }, 201);
  await api(viewer.context, scope + "/invitations/" + invite.invitation_id + "/accept", "POST", undefined, 201);
  await viewer.page.goto(`/?page=workspaces&workspace=${organization.id}&workspace_resource=workers`);
  await expect(viewer.page.getByRole("button", { name: "创建 Worker", exact: true })).toBeVisible();
  await expect(viewer.page.locator("aside nav").getByRole("button", { name: "组织成员", exact: true })).toHaveCount(0);
  await api(viewer.context, orgPath() + "/members", "GET", undefined, 403);
  await api(viewer.context, "/api/v1/system/users", "GET", undefined, 403);
  const resource = await api(viewer.context, scope + "/workers", "POST", { name: "member-resource" }, 201);
  await api(viewer.context, `/api/v1/cloudflare/client/v4/accounts/${workspace.workspace_id}/workers/workers/${resource.id}`, "DELETE", undefined, 200);
  const { result } = await api(viewer.context, cfBuckets(), "POST", { name: "member-" + randomUUID().slice(0, 8) });
  const bucket = await api(viewer.context, orgPath() + "/buckets/" + result.name);
  await api(viewer.context, `${orgPath()}/buckets/${bucket.id}`, "PATCH", { enabled: false, revision: bucket.revision });
  await viewer.page.goto(`/?page=workspaces&workspace=${organization.id}&workspace_resource=buckets`);
  await expect(viewer.page.getByRole("button", { name: "创建桶", exact: true })).toBeVisible();

  await api(member.context, scope + "/members/" + viewerID, "DELETE", undefined, 204);
  await api(member.context, `${orgPath()}/role-assignments/${grant.assignment_id}`, "DELETE", undefined, 204);
  await viewer.page.evaluate(() => window.dispatchEvent(new Event("focus")));
  await expect(viewer.page.getByRole("button", { name: "创建桶", exact: true })).toHaveCount(0);
  await api(viewer.context, scope + "/workers", "POST", { name: "write-after-revoke" }, 403);
  for (const role of ["developer", "publisher", "member"]) {
    await api(member.context, orgPath() + "/role-assignments", "POST", {
      subject_kind: "user", subject_id: viewerID, role_id: role,
      scope_kind: "organization", scope_id: organization.id, conditions: {},
    }, 422);
  }
});

test("group grants and revocations refresh the live page against PostgreSQL", async () => {
  const ownerPage = member.page;
  const ownerID = (await api(member.context, "/api/auth/me")).user.user_id;
  const viewerName = (await api(viewer.context, "/api/auth/me")).user.name;
  await ownerPage.goto(`/?page=roles&workspace=${organization.id}`);
  const ownerGrant = ownerPage.getByRole("row").filter({
    has: ownerPage.getByTitle(ownerID, { exact: true }),
    hasText: "组织管理员",
  });
  const revoke = ownerGrant.getByRole("button", { name: "撤销", exact: true });
  const hint = ownerGrant.getByText("请先将组织管理员角色授予另一名有效成员。");
  await expect(revoke).toBeDisabled();
  await expect(hint).toBeVisible();
  await ownerPage.getByRole("button", { name: "切换深色主题" }).click();
  await expect(ownerPage.locator("html")).toHaveClass(/dark/);
  await expect(revoke).toBeDisabled();
  await expect(hint).toBeVisible();
  await ownerPage.getByRole("button", { name: "切换浅色主题" }).click();
  const viewerGrant = ownerPage.getByRole("row").filter({
    has: ownerPage.getByTitle(viewerID, { exact: true }),
  });
  await expect(viewerGrant.getByRole("button", { name: "撤销", exact: true })).toBeEnabled();
  await expect(viewerGrant.getByText(viewerName, { exact: true })).toBeVisible();
  await expect(viewerGrant.getByText(viewerID, { exact: true })).toBeVisible();

  const group = await api(
    admin.context,
    orgPath() + "/groups",
    "POST",
    { name: "Temporary operators" },
    201,
  );
  await api(admin.context, `${orgPath()}/groups/${group.id}/members/${viewerID}`, "PUT", {});
  const groups = await api(admin.context, orgPath() + "/groups");
  expect(groups.items.find((item) => item.id === group.id).member_names[viewerID]).toBe(viewerName);
  const grant = await api(
    admin.context,
    orgPath() + "/role-assignments",
    "POST",
    {
      subject_kind: "group",
      subject_id: group.id,
      role_id: "org_admin",
      scope_kind: "organization",
      scope_id: organization.id,
      conditions: {},
    },
    201,
  );
  await ownerPage.reload();
  await expect(revoke).toBeEnabled();
  await expect(hint).toHaveCount(0);

  const page = viewer.page;
  await page.reload();
  await page.locator("aside nav").getByRole("button", { name: "组织成员", exact: true }).click();
  await expect(page.getByRole("heading", { name: "组织成员", exact: true })).toBeVisible();
  expect((await api(viewer.context, orgPath() + "/permissions")).actions["iam.read"]).toBe(true);

  await api(
    admin.context,
    `${orgPath()}/role-assignments/${grant.assignment_id}`,
    "DELETE",
    undefined,
    204,
  );
  await ownerPage.reload();
  await expect(revoke).toBeDisabled();
  await expect(hint).toBeVisible();

  await api(viewer.context, orgPath() + "/members", "GET", undefined, 403);
  await page.evaluate(() => window.dispatchEvent(new Event("focus")));
  await expect(page.getByRole("heading", { name: "组织概览", exact: true })).toBeVisible();
  await expect(
    page.locator("aside nav").getByRole("button", { name: "组织成员", exact: true }),
  ).toHaveCount(0);
  expect((await api(viewer.context, orgPath() + "/permissions")).actions["iam.read"]).toBe(false);
});
