import { test, expect } from "@playwright/test";
import { createServer } from "node:http";
import { readFile } from "node:fs/promises";
import { resolve, extname } from "node:path";

// Use the built static SPA at one origin. API fixtures cover UI feedback and
// races; workers_versions_test.go covers snapshot creation and deployment.
let server;
let origin;
const cfWorker = "/api/v1/cloudflare/client/v4/accounts/ws-versions/workers/workers/worker-versions";
const workerBase = "/api/v1/orgs/org-versions/workspaces/ws-versions/workers/worker-versions";
const location = "/?page=workspaces&workspace_resource=workers&workspace=org-versions&account=ws-versions&resource=worker-versions";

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

async function fixture(page) {
  const errors = [];
  page.on("pageerror", (error) => errors.push(error.message));
  await page.addInitScript(() => localStorage.setItem("krun.language", "zh-CN"));
  const environment = (name) => ({
    name,
    enabled: true,
    domains: [],
    hosts: [],
    configuration_revision: 4,
    deployment_revision: 3,
    variables: { MODE: "reviewed" },
    secret_names: ["API_TOKEN"],
    r2_buckets: { FILES: { bucket_id: "bucket-files", bucket_name: "files" } },
  });
  const production = {
    ...environment("production"),
    version_id: "version-current",
    confirmed_version_id: "version-current",
  };
  const state = {
    environments: [production, environment("preview")],
    versions: {
      "version-current": {
        id: "version-current",
        environment: "production",
        artifact_id: "artifact-live",
        variables: { MODE: "live" },
        configuration_revision: 1,
        created_at: "2026-01-01T00:00:00Z",
        created_by: "user-versions",
        created_by_name: "Version tester",
      },
    },
    builds: [
      {
        id: "build-candidate",
        state: "succeeded",
        environment: "production",
        artifact_id: "artifact-candidate",
        entrypoint: "index.ts",
        created_at: "2026-01-03T00:00:00Z",
        repository_source: {
          repository: "example/worker",
          ref: "feature/candidate",
          commit: "abc123abc123000",
        },
      },
      {
        id: "build-live",
        state: "succeeded",
        environment: "production",
        artifact_id: "artifact-live",
        entrypoint: "index.ts",
        created_at: "2026-01-02T00:00:00Z",
      },
      {
        id: "build-failed",
        state: "failed",
        environment: "production",
        entrypoint: "index.ts",
        created_at: "2026-01-01T00:00:00Z",
      },
    ],
    configurations: [],
    operations: [],
    deployments: [],
    listRequests: [],
    historyRequests: [],
    waitForDeploy: null,
    creates: [],
    deploys: [],
    failCreate: false,
    failDeploy: false,
    waitForCreate: null,
    repository: null,
    logHistory: false,
    logRequests: [],
    extraLogEntries: 0,
  };
  await page.route("**/api/**", async (route) => {
    const request = route.request();
    const path = new URL(request.url()).pathname;
    let data = { items: [] };
    let status = 200;
    if (path === "/api/auth/me") {
      data = {
        user: {
          user_id: "user-versions",
          name: "Version tester",
          source_id: "test",
          status: "active",
        },
        system_admin: false,
        workers_configured: true,
        revision: 1,
      };
    } else if (path === "/api/auth/providers") {
      data = { providers: [], development: false };
    } else if (path === "/api/auth/csrf") {
      data = { csrf_token: "test-csrf" };
    } else if (path === "/api/v1/orgs") {
      data = {
        items: [{ id: "org-versions", name: "Version workflow", allowed_sources: [], revision: 1 }],
      };
    } else if (path === "/api/v1/me/workspaces") {
      data = { items: [{ workspace_id: "ws-versions", organization_id: "org-versions", name: "Example", organization_name: "Version workflow" }] };
    } else if (path.endsWith("/permissions")) {
      data = {
        organization_id: "org-versions",
        actions: { "organization.read": true, "worker.list": true, "worker.create": true },
        revision: 1,
      };
    } else if (path.endsWith("/network-profiles")) {
      data = { items: [] };
    } else if (path === "/api/v1/orgs/org-versions/workspaces/ws-versions/workers") {
      data = {
        items: [
          {
            id: "worker-versions",
            workspace_id: "ws-versions",
            name: "Version workflow",
            created_at: "2026-01-01T00:00:00Z",
            network_profile: {},
            environments: state.environments,
          },
        ],
      };
    } else if (path === workerBase + "/environments/production" && request.method() === "PATCH") {
      state.servicePatch = request.postDataJSON();
      const bindings = structuredClone(state.servicePatch.service_bindings);
      for (const binding of Object.values(bindings ?? {})) {
        binding.environment ||= "production";
        binding.worker_id ||= "worker-orders";
        if (binding.entrypoint === "default") delete binding.entrypoint;
      }
      Object.assign(production,{ service_bindings:bindings,configuration_revision:production.configuration_revision+1 });
      data=production;
    } else if (path.endsWith("/preflight")) {
      data = state.preflight ?? { ready: true, checks: [] };
    } else if (path.endsWith("/script-settings")) {
      if (request.method() === "PATCH") state.settings = request.postDataJSON();
      data = { success: true, result: state.settings ?? {tags:["team:orders"],observability:{enabled:true,head_sampling_rate:1}} };
    } else if (path === workerBase + "/overview") {
      state.overviewReads = (state.overviewReads ?? 0) + 1;
      const query = new URL(request.url()).searchParams;
      expect(query.get("view")).toBe("summary");
      const active = state.environments.flatMap((e) => [e.version_id, e.confirmed_version_id, e.candidate_version]);
      data = {
        builds: state.builds.filter((b) => b.id === query.get("watch_build")),
        versions: Object.fromEntries(Object.entries(state.versions).filter(([id]) => active.includes(id))),
        environments: state.environments.map((environment) => ({ environment, history: (state.histories?.[environment.name] || []).slice(0, 1) })),
        operations: state.operations,
        domains_revision: 1,
      };
    } else if (request.method() === "GET" && (path === workerBase + "/builds" || path.endsWith("/history") || path.endsWith("/configurations"))) {
      const query = new URL(request.url()).searchParams;
      state.historyRequests.push({ path, query: Object.fromEntries(query) });
      const size = Number(query.get("per_page"));
      let number = Number(query.get("page"));
      expect(size).toBeGreaterThan(0);
      expect(number).toBeGreaterThan(0);
      const name = query.get("environment") || path.split("/").at(-2);
      const env = state.environments.find((e) => e.name === name);
      const history = state.histories?.[name] || [];
      let rows;
      data = {};
      if (path.endsWith("/builds")) {
        rows = state.builds.filter((b) => (!query.has("state") || b.state === query.get("state")) &&
          (!query.has("artifact_id") || b.artifact_id === query.get("artifact_id")));
        const artifacts = new Map();
        for (const b of rows) {
          const key = b.state === "succeeded" && b.artifact_id || b.id;
          if (!artifacts.has(key)) artifacts.set(key, []);
          artifacts.get(key).push(b);
        }
        if (env) rows = [...artifacts.values()].flat();
        data.artifact_counts = Object.fromEntries([...artifacts].map(([id, builds]) => [id, builds.length]));
        data.version_ids = {};
        const ids = new Set([env?.version_id, env?.confirmed_version_id, env?.candidate_version, ...history.map((h) => h.version_id)]);
        for (const id of ids) {
          const version = state.versions[id];
          if (version && artifacts.has(version.artifact_id)) (data.version_ids[version.artifact_id] ??= []).push(id);
        }
        data.version_count = Object.values(data.version_ids).flat().length;
      } else if (path.endsWith("/history")) {
        rows = history.map((h) => ({ ...h, tag: state.versions[h.version_id]?.tag }));
      } else {
        rows = state.configurations;
        const current = state.versions[env?.confirmed_version_id]?.configuration_id;
        data.current_name = rows.find((c) => c.id === current)?.name;
        data.published = history.map((h) => state.versions[h.version_id]?.configuration_id);
        const selected = rows.findIndex((c) => c.id === query.get("selected"));
        if (selected >= 0) number = 1 + Math.floor(selected / size);
        data.page = number;
      }
      data.total_count = rows.length;
      data.items = rows.slice((number - 1) * size, number * size);
    } else if (path === workerBase + "/metrics" || path === workerBase + "/logs") {
      const dashboard = path.endsWith("/metrics") ? "metrics" : "logs";
      data = {
        dashboard_url: `https://grafana.example.test/d/${dashboard}?var-organization=org-versions&var-worker=worker-versions`,
      };
    } else if (path.startsWith(workerBase + "/environments/") && path.endsWith("/log-entries")) {
      const environment = path.split("/").at(-2);
      const query = new URL(request.url()).searchParams;
      state.logRequests.push({ environment, from: query.get("from"), to: query.get("to"), level: query.get("level") });
      const entries = [
        { _time: "2026-12-10T09:33:08Z", _msg: `${environment}: request failed`, level: "error", kind: "exception", version: "version-candidate", stack: "Error: upstream timeout\n    at GET (index.js:42:9)" },
        { _time: "2026-12-10T09:32:21Z", _msg: `${environment}: request completed`, level: "info", kind: "console", version: "version-candidate" },
        ...Array.from({ length: state.extraLogEntries }, (_, index) => ({
          _time: new Date(Date.parse("2026-12-10T09:32:20Z") - index * 1000).toISOString(),
          _msg: `${environment}: request ${index + 1} completed`,
          level: "info",
          version: "version-candidate",
        })),
      ];
      data = { enabled: state.logHistory, entries: state.logHistory ? entries.filter((entry) => !query.get("level") || entry.level === query.get("level")) : [] };
    } else if (path === workerBase + "/repository") {
      data = { source: state.repository, revision: 1 };
    } else if (path.endsWith("/workers/repository-providers")) {
      data = { items: [] };
    } else if (path === workerBase + "/domains") {
      data = { selected: [], catalog: [], revision: 1, network_profile: {} };
    } else if (
      (path === workerBase + "/versions" || path === workerBase + "/deployments") &&
      request.method() === "GET"
    ) {
      const query = new URL(request.url()).searchParams;
      state.listRequests.push({ path, query: Object.fromEntries(query) });
      const source = path.endsWith("/versions")
        ? Object.values(state.versions)
        : state.deployments.map((deployment) => ({
            ...deployment,
            state:
              state.operations.find((operation) => operation.id === deployment.operation_id)
                ?.state || deployment.state,
          }));
      const search = (query.get("q") || "").toLowerCase();
      const items = source
        .filter(
          (item) =>
            item.environment === query.get("environment") &&
            JSON.stringify(item).toLowerCase().includes(search),
        )
        .sort((a, b) => b.created_at.localeCompare(a.created_at) || a.id.localeCompare(b.id));
      const after = query.get("after");
      const offset = after ? items.findIndex((item) => item.id === after) + 1 : 0;
      const limit = Number(query.get("limit") || 100);
      data = {
        items: items.slice(offset, offset + limit).map((item) => {
          if (!query.has("include_sources")) return item;
          const builds = state.builds.filter((build) => build.artifact_id === item.artifact_id);
          return { ...item, source_build: builds[0], source_build_count: builds.length,
            previously_deployed: state.histories?.[item.environment]?.some((h) => h.version_id === item.id) };
        }),
        next_after: items.length > offset + limit ? items[offset + limit - 1].id : "",
      };
    } else if (path.startsWith(workerBase + "/versions/") && request.method() === "GET") {
      data = state.versions[decodeURIComponent(path.slice((workerBase + "/versions/").length))];
      if (!data) {
        status = 404;
        data = { error: { code: "RESOURCE_NOT_FOUND", message: "Version not found" } };
      }
    } else if (
      path.includes("/configurations/") &&
      path.endsWith("/deployments") &&
      request.method() === "POST"
    ) {
      const input = request.postDataJSON();
      state.deploys.push(input);
      const env = state.environments[0];
      if (
        input.expected_revision !== env.deployment_revision ||
        input.expected_configuration_revision !== env.configuration_revision
      ) {
        status = 409;
        data = {
          error: {
            code: "REVISION_CONFLICT",
            message: "Environment configuration or deployment changed",
          },
        };
      } else {
        const configuration = state.configurations.find((item) =>
          path.includes("/" + item.id + "/"),
        );
        state.versions["configuration-release"] = {
          ...state.versions[input.code_version_id],
          id: "configuration-release",
          configuration_id: configuration.id,
          variables: configuration.variables,
          tag: configuration.name,
        };
        data = {
          id: "configuration-operation",
          kind: "publish",
          environment: env.name,
          version_id: "configuration-release",
          state: "queued",
          created_at: "2026-01-04T01:00:00Z",
          steps: [{ name: "candidate", state: "pending" }],
        };
        state.operations.unshift(data);
        status = 202;
      }
    } else if (path.endsWith("/versions") && request.method() === "POST") {
      const input = request.postDataJSON();
      state.creates.push({ path, input });
      if (state.waitForCreate) await state.waitForCreate;
      const env = state.environments.find((item) =>
        path.endsWith(`/environments/${item.name}/versions`),
      );
      if (input.expected_configuration_revision !== env.configuration_revision) {
        status = 409;
        data = {
          error: { code: "REVISION_CONFLICT", message: "Environment configuration changed" },
        };
      } else if (state.failCreate) {
        status = 503;
        data = { error: { code: "UNAVAILABLE", message: "Try again" } };
      } else {
        status = 201;
        data = {
          id: "version-candidate",
          environment: env.name,
          artifact_id: state.builds.find((build) => build.id === input.build_id).artifact_id,
          variables: structuredClone(env.variables),
          configuration_revision: env.configuration_revision,
          r2_buckets: env.r2_buckets,
          secret_digest: "frozen-secret-digest",
          tag: input.tag,
          message: input.message,
          created_at: "2026-01-04T00:00:00Z",
          created_by: "user-versions",
          created_by_name: "Version tester",
        };
        state.versions[data.id] = data;
      }
    } else if (path.endsWith("/deployments") && request.method() === "POST") {
      const input = request.postDataJSON();
      state.deploys.push(input);
      if (state.waitForDeploy) await state.waitForDeploy;
      if (state.failDeploy) {
        status = 409;
        data = { error: { code: "REVISION_CONFLICT", message: "Environment version changed" } };
      } else {
        status = 202;
        data = {
          id: "op-candidate",
          kind: "publish",
          environment: "production",
          version_id: input.version_id,
          state: "queued",
          created_at: "2026-01-04T01:00:00Z",
          steps: [{ name: "artifact", state: "pending" }],
        };
        state.operations.unshift(data);
        state.deployments.unshift({
          id: "dep-candidate",
          environment: "production",
          version_id: input.version_id || "version-current",
          operation_id: data.id,
          state: "queued",
          hosts: [],
          created_at: data.created_at,
          expires_at: "2026-02-04T01:00:00Z",
        });
      }
    }
    await route.fulfill({ status, json: data });
  });
  return { state, errors };
}

async function openCreate(page) {
  await page.getByRole("button", { name: "更多构建操作", exact: true }).first().click();
  await page.getByRole("menuitem", { name: "创建待部署版本", exact: true }).click();
  return page.getByRole("dialog", { name: "创建待部署版本", exact: true });
}

test("create, find after refresh, inspect and deploy a frozen version", async ({ page }) => {
  const { state, errors } = await fixture(page);
  await page.goto(origin + location);
  await expect(page.getByRole("button", { name: "保存版本", exact: true })).toHaveCount(0);
  await expect(
    page.getByRole("button", { name: "更多构建操作", exact: true }).last(),
  ).toBeDisabled();
  const dialog = await openCreate(page);
  await expect(dialog).toContainText("production");
  await expect(dialog).toContainText("feature/candidate");
  await expect(dialog).toContainText("API_TOKEN");
  await expect(dialog).toContainText("FILES → files");
  await dialog.getByText("普通变量（1）", { exact: true }).click();
  await expect(dialog.locator("pre")).toContainText('"MODE": "reviewed"');
  await dialog.getByRole("textbox", { name: "版本标签（可选）" }).fill("release-candidate");
  await dialog.getByRole("textbox", { name: "版本说明（可选）" }).fill("Prepare now, deploy later");
  await page.screenshot({ path: ".data/version-flow/create-desktop.png", fullPage: false });

  let release;
  state.waitForCreate = new Promise((resolve) => {
    release = resolve;
  });
  await dialog.getByRole("button", { name: "创建待部署版本", exact: true }).click();
  await expect(dialog.getByRole("button", { name: "创建中…", exact: true })).toBeDisabled();
  await page.keyboard.press("Escape");
  await expect(dialog).toBeVisible();
  await expect.poll(() => state.creates.length).toBe(1);
  release();
  await expect(dialog).toHaveCount(0);
  await expect(page.getByRole("tab", { name: "版本与流量", exact: true })).toHaveAttribute(
    "data-state",
    "active",
  );
  const candidate = page.locator('[aria-label="版本 version-candidate"]');
  await expect(candidate).toBeVisible();
  await expect(candidate).toBeFocused();
  await expect(candidate).toContainText("待部署版本已创建，线上部署未改变。");
  await expect(candidate).toContainText("release-candidate");
  await expect(candidate).toContainText("build-candidate");
  await expect(candidate).toContainText("待部署");
  await expect(candidate.locator("time")).toHaveAttribute("datetime", "2026-01-04T00:00:00Z");
  expect(state.environments[0].version_id).toBe("version-current");
  expect(state.deploys).toHaveLength(0);
  expect(state.creates[0].input).toMatchObject({
    build_id: "build-candidate",
    expected_configuration_revision: 4,
    tag: "release-candidate",
    message: "Prepare now, deploy later",
  });

  state.environments[0].variables.MODE = "changed-after-creation";
  state.environments[0].configuration_revision = 5;
  await page.reload();
  await expect(page.getByRole("tab", { name: "版本与流量", exact: true })).toHaveAttribute(
    "data-state",
    "active",
  );
  await expect(candidate).toBeVisible();
  await candidate.getByRole("button", { name: "详情" }).click();
  const frozen = page.getByRole("dialog", { name: "版本详情" });
  await frozen.getByText("普通变量（1）", { exact: true }).click();
  await expect(frozen.locator("pre")).toContainText('"MODE": "reviewed"');
  await expect(frozen).not.toContainText("changed-after-creation");
  await page.keyboard.press("Escape");
  await page.setViewportSize({ width: 390, height: 844 });
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
  await candidate.getByRole("button", { name: "部署此版本" }).scrollIntoViewIfNeeded();
  await page.screenshot({ path: ".data/version-flow/versions-mobile.png", fullPage: true });
  await expect(candidate.getByRole("button", { name: "部署此版本" })).toBeInViewport();
  await page.setViewportSize({ width: 1440, height: 1000 });
  await candidate.getByRole("button", { name: "部署此版本" }).click();
  const confirm = page.getByRole("dialog", { name: "部署已保存版本" });
  await expect(confirm).toContainText("production");
  await confirm.getByText("普通变量（1）", { exact: true }).click();
  await expect(confirm.locator("pre")).toContainText('"MODE": "reviewed"');
  expect(state.deploys).toHaveLength(0);
  await confirm.getByRole("button", { name: "确认部署" }).click();
  await expect(confirm).toHaveCount(0);
  expect(state.deploys).toHaveLength(1);
  expect(state.deploys[0]).toMatchObject({ version_id: "version-candidate", expected_revision: 3 });
  expect(state.deploys[0].build_id).toBeUndefined();
  await expect(candidate).toContainText("部署中");
  await expect(page.getByRole("heading", { name: "发布进度 · production" })).toBeVisible();
  await expect(page.getByText("op-candidate · publish", { exact: true })).toHaveCount(0);
  await expect(page.getByText("待部署版本已创建，线上部署未改变。", { exact: true })).toHaveCount(
    0,
  );
  await page.screenshot({ path: ".data/version-flow/deployment-desktop.png", fullPage: true });
  expect(errors).toEqual([]);
});

test("configuration changes block creation until reviewed again in the same environment", async ({
  page,
}) => {
  const { state, errors } = await fixture(page);
  await page.goto(origin + location);
  await page
    .getByRole("button", { name: /preview/ })
    .first()
    .click();
  const dialog = await openCreate(page);
  await expect(dialog).toContainText("preview");
  state.environments[1].configuration_revision++;
  state.environments[1].variables.MODE = "updated-preview";
  await dialog.getByRole("button", { name: "创建待部署版本", exact: true }).click();
  await expect(dialog.getByRole("alert")).toHaveText(
    "环境配置已改变，请关闭后重新创建并核对配置。",
  );
  await expect(dialog.getByRole("button", { name: "创建待部署版本", exact: true })).toBeDisabled();
  expect(state.versions["version-candidate"]).toBeUndefined();
  await Promise.all([
    page.waitForResponse((response) => new URL(response.url()).pathname.endsWith("/overview")),
    dialog.getByRole("button", { name: "取消", exact: true }).click(),
  ]);
  const refreshed = await openCreate(page);
  await refreshed.getByText("普通变量（1）", { exact: true }).click();
  await expect(refreshed.locator("pre")).toContainText("updated-preview");
  await refreshed.getByRole("button", { name: "创建待部署版本", exact: true }).click();
  const candidate = page.locator('[aria-label="版本 version-candidate"]');
  await expect(candidate).toBeVisible();
  expect(state.creates[1].path).toBe(workerBase + "/environments/preview/versions");
  expect(state.creates[1].input.expected_configuration_revision).toBe(5);
  await expect(page.locator('[aria-label="版本 version-current"]')).toHaveCount(0);
  await page.reload();
  await expect(candidate).toBeVisible();
  await expect(page.getByRole("region", { name: "当前部署", exact: true })).toContainText("preview");
  expect(errors).toEqual([]);
});

test("a failed request can be retried without creating a new idempotency key", async ({ page }) => {
  const { state, errors } = await fixture(page);
  state.failCreate = true;
  await page.goto(origin + location);
  const dialog = await openCreate(page);
  await dialog.getByRole("button", { name: "创建待部署版本", exact: true }).click();
  await expect(dialog.getByRole("alert")).toContainText("Try again");
  await expect(dialog.getByRole("button", { name: "创建待部署版本", exact: true })).toBeEnabled();
  state.failCreate = false;
  await dialog.getByRole("button", { name: "创建待部署版本", exact: true }).click();
  const candidate = page.locator('[aria-label="版本 version-candidate"]');
  await expect(candidate).toBeVisible();
  expect(state.creates).toHaveLength(2);
  expect(state.creates[1].input.idempotency_key).toBe(state.creates[0].input.idempotency_key);
  state.failDeploy = true;
  await candidate.getByRole("button", { name: "部署此版本" }).click();
  const confirm = page.getByRole("dialog", { name: "部署已保存版本" });
  await confirm.getByRole("button", { name: "确认部署" }).click();
  await expect(confirm.getByRole("alert")).toBeVisible();
  await expect(confirm.getByRole("button", { name: "确认部署" })).toBeDisabled();
  await confirm.getByRole("button", { name: "取消", exact: true }).click();
  expect(state.environments[0].version_id).toBe("version-current");
  expect(errors).toEqual([]);
});

test("project deployment keeps local upload available alongside Git builds", async ({ page }) => {
  const { state } = await fixture(page);
  await page.goto(origin + location);
  const deployment = page.getByRole("region", { name: "部署项目", exact: true });
  const git = deployment.getByRole("region", { name: "Git 仓库", exact: true });
  const upload = deployment.getByRole("region", { name: "上传部署", exact: true });
  await expect(upload.getByRole("button", { name: "选择 ZIP" })).toBeEnabled();
  await git.getByRole("button", { name: "绑定代码仓库" }).click();
  await expect(page.getByText(/管理员尚未配置 Git 仓库来源/)).toBeVisible();
  await page.getByRole("tab", { name: "构建", exact: true }).click();
  await expect(upload.getByRole("button", { name: "选择文件夹" })).toBeEnabled();

  state.repository = {
    provider_id: "github",
    repository: "example/worker",
    ref: "main",
    root_directory: ".",
  };
  await page.reload();
  await expect(upload.getByRole("button", { name: "选择 ZIP" })).toBeEnabled();
  await git.getByRole("button", { name: "从仓库构建" }).click();
  await expect(page.getByRole("dialog", { name: "从仓库构建" })).toBeVisible();
  await expect(page.getByRole("textbox", { name: "分支 / Tag / Commit" })).toHaveValue("main");
  await page.keyboard.press("Escape");

  await page.setViewportSize({ width: 430, height: 900 });
  await expect
    .poll(() => deployment.evaluate((el) => Math.ceil(el.getBoundingClientRect().right)), {
      timeout: 3000,
    })
    .toBeLessThanOrEqual(430);
});

test("direct publishing stays available without creating an undeployed version first", async ({
  page,
}) => {
  const { state, errors } = await fixture(page);
  await page.goto(origin + location + "&worker_tab=versions&environment=preview");
  await expect(
    page.getByText("此环境还没有版本。可以直接发布成功构建，或先创建待部署版本。", { exact: true }),
  ).toBeVisible();
  await page
    .getByRole("button", { name: /production/ })
    .first()
    .click();
  await page.getByRole("tab", { name: "构建", exact: true }).click();
  const draft = await openCreate(page);
  await draft.getByRole("button", { name: "取消", exact: true }).click();
  expect(state.creates).toHaveLength(0);
  await page.getByRole("button", { name: "发布", exact: true }).first().click();
  const confirm = page.getByRole("dialog", { name: "发布构建版本", exact: true });
  await expect(confirm.getByRole("combobox", { name: "目标环境" })).toHaveValue("production");
  await expect(confirm.getByText("build-candidate", { exact: true })).toBeVisible();
  await expect(confirm).not.toContainText("/ r3");
  await confirm.getByText("环境配置", { exact: true }).click();
  await confirm.getByText("普通变量（1）", { exact: true }).click();
  await expect(confirm.getByText(/"MODE": "reviewed"/)).toBeVisible();
  await confirm.getByRole("button", { name: "确认发布", exact: true }).click();
  await expect(confirm).toHaveCount(0);
  expect(state.creates).toHaveLength(0);
  expect(state.deploys).toHaveLength(1);
  expect(state.deploys[0]).toMatchObject({ build_id: "build-candidate", expected_revision: 3 });
  expect(state.deploys[0].version_id).toBeUndefined();
  expect(errors).toEqual([]);
});

test("versions and deployments paginate independently and open version details outside the current page", async ({
  page,
}) => {
  const { state, errors } = await fixture(page);
  for (let i = 0; i < 25; i++) {
    const id = `version-page-${String(i).padStart(3, "0")}`;
    state.versions[id] = {
      ...state.versions["version-current"],
      id,
      tag: `release-${i}`,
      message: `Release message ${i}`,
      created_by: "author-123",
      created_by_name: "Release Author",
      created_at: "2026-01-05T00:00:00Z",
    };
    state.deployments.push({
      id: `deployment-${String(i).padStart(3, "0")}`,
      version_id: id,
      environment: "production",
      operation_id: `operation-${i}`,
      state: "available",
      hosts: [],
      created_at: "2026-01-05T01:00:00Z",
      expires_at: "2026-02-05T01:00:00Z",
    });
  }
  await page.goto(origin + location + "&worker_tab=versions");
  const versions = page.getByRole("region", { name: "版本列表", exact: true });
  const deployments = page.getByRole("region", { name: "部署记录与固定地址", exact: true });
  await expect(versions.locator('[aria-label^="版本 version-"]')).toHaveCount(20);
  await expect(versions).toContainText("Release Author");
  const showDeployments = page.getByRole("tab", { name: "部署记录与固定地址" });
  const showVersions = page.getByRole("tab", { name: "版本列表" });
  await versions.getByRole("button", { name: "下一页", exact: true }).click();
  await expect(versions).toContainText("第 2 页");
  await expect(versions.locator('[aria-label^="版本 version-"]')).toHaveCount(6);
  await showDeployments.click();
  await expect(deployments.getByRole("button", { name: /^version-page-/ })).toHaveCount(20);
  await expect(deployments).toContainText("第 1 页");
  await deployments.getByRole("button", { name: "下一页", exact: true }).click();
  await expect(deployments.getByRole("button", { name: /^version-page-/ })).toHaveCount(5);
  await expect(deployments.getByRole("button", { name: "下一页", exact: true })).toBeDisabled();
  await deployments.getByRole("button", { name: "version-page-024", exact: true }).click();
  const detail = page.getByRole("dialog", { name: "版本详情", exact: true });
  await expect(detail).toContainText("Release Author");
  await expect(detail).not.toContainText("author-123");
  await expect(detail).toContainText("Release message 24");
  await expect(detail.locator("time")).toHaveAttribute("datetime", "2026-01-05T00:00:00Z");
  await expect(detail).toContainText("查看冻结配置");
  await page.keyboard.press("Escape");
  await showVersions.click();
  await versions.getByRole("button", { name: "上一页", exact: true }).click();
  await expect(versions.locator('[aria-label^="版本 version-"]')).toHaveCount(20);
  await expect(versions.locator('[aria-label="版本 version-current"]')).toHaveCount(0);
  const current = page.getByRole("region", { name: "当前部署", exact: true });
  await current.getByRole("button", { name: "version-current", exact: true }).click();
  await expect(detail).toContainText("当前生效版本");
  await expect(detail).toContainText("Version tester");
  await page.keyboard.press("Escape");
  await versions
    .getByRole("textbox", { name: "搜索版本 ID、标签、说明或保存者" })
    .fill("release-24");
  await versions.getByRole("button", { name: "搜索", exact: true }).click();
  await expect(versions.locator('[aria-label^="版本 version-"]')).toHaveCount(1);
  await expect(versions).toContainText("第 1 页");
  await showDeployments.click();
  await expect(deployments).toContainText("第 2 页");
  await showVersions.click();
  await versions.getByRole("button", { name: "清除", exact: true }).click();
  await versions.getByRole("combobox", { name: "每页条数", exact: true }).selectOption("50");
  await expect(versions.locator('[aria-label^="版本 version-"]')).toHaveCount(26);
  await page.setViewportSize({ width: 390, height: 844 });
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
  expect(state.listRequests.some(({ query }) => query.limit === "20" && query.after)).toBeTruthy();
  expect(errors).toEqual([]);
});

test("deployment stays visible while submitting, then reports progress, failure and confirmed success", async ({
  page,
}) => {
  const { state, errors } = await fixture(page);
  state.versions["version-candidate"] = {
    ...state.versions["version-current"],
    id: "version-candidate",
    created_at: "2026-01-05T00:00:00Z",
  };
  await page.goto(origin + location + "&worker_tab=versions");
  const candidate = page.locator('[aria-label="版本 version-candidate"]');
  await candidate.getByRole("button", { name: "部署此版本", exact: true }).click();
  const confirm = page.getByRole("dialog", { name: "部署已保存版本" });
  let release;
  state.waitForDeploy = new Promise((resolve) => {
    release = resolve;
  });
  await confirm.getByRole("button", { name: "确认部署", exact: true }).click();
  await expect(confirm.getByRole("button", { name: "提交中…", exact: true })).toBeDisabled();
  await page.keyboard.press("Escape");
  await expect(confirm).toBeVisible();
  await expect.poll(() => state.deploys.length).toBe(1);
  release();
  await expect(confirm).toHaveCount(0);
  await expect(
    page.getByText("部署请求已受理，正在排队或验证，请等待生效。", { exact: true }),
  ).toBeVisible();
  await expect(candidate.getByRole("button", { name: "部署此版本", exact: true })).toBeDisabled();
  const operation = state.operations[0];
  operation.state = "failed";
  operation.error = "Candidate validation failed: missing binding";
  await expect(page.getByText("部署失败，请查看下方错误详情。", { exact: true })).toBeVisible();
  await expect(page.getByRole("alert")).toContainText(operation.error);
  await expect(candidate.getByRole("button", { name: "部署此版本", exact: true })).toBeEnabled();
  await expect(page.getByRole("region", { name: "当前部署", exact: true })).toContainText(
    "version-current",
  );
  // Exercise the committed -> runtime acknowledgement transition independently
  // from HTTP acceptance, which must never be presented as success.
  operation.state = "committed";
  delete operation.error;
  state.environments[0].version_id = "version-candidate";
  await page.reload();
  await expect(page.getByText("部署已提交，正在等待运行侧准备探测。", { exact: true })).toBeVisible();
  const current = page.getByRole("region", { name: "当前部署", exact: true });
  await expect(current).toContainText("正在生效的版本");
  await expect(current.getByRole("button", { name: "version-current", exact: true })).toBeVisible();
  operation.state = "available";
  state.environments[0].confirmed_version_id = "version-candidate";
  await expect(page.getByText("部署已可用，配置传播进度单独确认。", { exact: true })).toBeVisible();
  await expect(
    current.getByTitle("version-candidate", { exact: true }),
  ).toBeVisible();
  await expect(current.getByRole("button", { name: "version-current", exact: true })).toHaveCount(
    0,
  );
  expect(errors).toEqual([]);
});

test("configuration publication preserves code and updates the active marker only after confirmation", async ({
  page,
}) => {
  const { state, errors } = await fixture(page);
  state.configurations = [
    {
      id: "config-candidate",
      name: "XXX 测试",
      environment: "production",
      variables: { MODE: "candidate" },
      secret_names: [],
      created_at: "2026-01-02T00:00:00Z",
    },
    {
      id: "config-live",
      name: "正式基线",
      environment: "production",
      variables: { MODE: "live" },
      secret_names: [],
      created_at: "2026-01-01T00:00:00Z",
    },
  ];
  state.versions["version-current"].configuration_id = "config-live";
  await page.goto(origin + location + "&worker_tab=configurations");
  const active = page
    .getByRole("tabpanel", { name: "配置版本" })
    .locator('[data-slot="card"]')
    .first();
  await expect(active).toContainText("正式基线");
  const detail = page.getByRole("region", { name: "配置版本详情" });
  await detail.getByRole("button", { name: "发布并生效", exact: true }).click();
  const dialog = page.getByRole("dialog", { name: "确认发布到生产环境", exact: true });
  await expect(dialog).toContainText("version-current");
  await expect(dialog).toContainText("XXX 测试");
  await dialog.getByRole("button", { name: "确认发布", exact: true }).click();
  await expect(dialog).not.toBeVisible();
  expect(state.deploys[0].code_version_id).toBe("version-current");
  expect(state.deploys[0].expected_configuration_revision).toBe(4);
  expect(state.versions["configuration-release"].artifact_id).toBe("artifact-live");
  await expect(active).toContainText("正式基线");
  state.environments[0].version_id = "configuration-release";
  state.operations[0].state = "committed";
  await page.evaluate(() => document.dispatchEvent(new Event("visibilitychange")));
  await expect(page.getByRole("heading", { name: /发布进度/ })).toBeVisible();
  await expect(active).toContainText("正式基线");
  state.environments[0].confirmed_version_id = "configuration-release";
  state.environments[0].deployment_revision++;
  state.operations[0].state = "available";
  await page.evaluate(() => document.dispatchEvent(new Event("visibilitychange")));
  await expect(active).toContainText("XXX 测试");
  await expect(detail.getByRole("button", { name: "当前已生效", exact: true })).toBeDisabled();
  expect(errors).toEqual([]);
});

test("deploys a saved version at a fractional canary percentage", async ({ page }) => {
  const { state } = await fixture(page);
  state.versions["version-canary"] = {
    ...state.versions["version-current"],
    id: "version-canary",
    tag: "canary",
  };
  await page.goto(origin + location);
  await page.getByRole("tab", { name: "版本与流量", exact: true }).click();
  await page
    .getByLabel("版本 version-canary", { exact: true })
    .getByRole("button", { name: "部署此版本" })
    .click();
  const dialog = page.getByRole("dialog", { name: "部署已保存版本" });
  await dialog.getByLabel("此版本流量百分比").fill("5.125");
  await dialog.getByRole("button", { name: "确认部署" }).click();
  await expect(dialog).toHaveCount(0);
  expect(state.deploys).toHaveLength(1);
  expect(state.deploys[0]).toMatchObject({
    expected_revision: 3,
    versions: [
      { version_id: "version-current", percentage: 94.875 },
      { version_id: "version-canary", percentage: 5.125 },
    ],
  });
});

test("Preview creation and deletion use Cloudflare with session CSRF", async ({ page }) => {
  const { state, errors } = await fixture(page);
  const previews = cfWorker + "/previews";
  const calls = [];
  await page.route((url) => url.pathname === previews || url.pathname.startsWith(previews + "/"), async (route) => {
    const request = route.request();
    const path = new URL(request.url()).pathname;
    expect(request.headers()["x-csrf-token"]).toBe("test-csrf");
    calls.push([request.method(), path]);
    if (request.method() === "POST") {
      expect(request.postDataJSON()).toEqual({ name: "pr-first" });
      state.environments.push({ ...state.environments[1], name: "pr-first" });
      return route.fulfill({ json: { success: true, result: { name: "pr-first" } } });
    }
    state.environments = state.environments.filter((e) => e.name !== "pr-first");
    return route.fulfill({ json: { success: true, result: null } });
  });
  await page.goto(origin + location);
  await page.getByRole("button", { name: "创建预览环境" }).click();
  const create = page.getByRole("dialog", { name: "创建预览环境" });
  const submit = create.getByRole("button", { name: "创建", exact: true });
  for (const invalid of ["global", "production", "development", "Bad_name", "end-"]) {
    await create.getByLabel("预览名称", { exact: true }).fill(invalid);
    await expect(submit).toBeDisabled();
  }
  await create.getByLabel("预览名称", { exact: true }).fill("pr-first");
  await submit.click();
  const card = page.getByRole("region", { name: "环境管理" }).getByRole("button", { name: /pr-first/ });
  await card.getByRole("button", { name: "删除", exact: true }).click();
  const remove = page.getByRole("dialog", { name: "删除预览环境" });
  await remove.getByRole("button", { name: "确认删除" }).click();
  await expect(remove).toBeHidden();
  await expect(page.getByRole("region", { name: "环境管理" })).toBeVisible();
  await expect(card).toHaveCount(0);
  expect(calls).toEqual([["POST", previews], ["DELETE", previews + "/pr-first"]]);
  expect(errors).toEqual([]);
});

test("delete Worker requires its ID and handles rejection and success", async ({ page }) => {
  const { errors } = await fixture(page);
  let requests = 0;
  await page.route("**" + cfWorker, async (route) => {
    if (route.request().method() !== "DELETE") return route.fallback();
    requests++;
    if (requests === 1) {
      return route.fulfill({ status: 403, json: { success: false, errors: [{code: 10000, message: "No permission"}] } });
    }
    return route.fulfill({ status: 200, json: { success: true, result: null } });
  });
  await page.goto(origin + location);
  const button = page.getByRole("button", { name: "删除 Worker", exact: true });
  await expect(button).toBeVisible();
  if (process.env.KRUN_DELETE_SCREENSHOTS) {
    await button.evaluate((element) => {
      element.style.outline = "4px solid #dc2626";
      element.insertAdjacentHTML("beforebegin", '<span style="color:#fff;background:#dc2626;padding:4px 8px;border-radius:50%;font-weight:bold">①</span>');
    });
    await page.screenshot({ path: "user-docs/public/screenshots/worker-delete/01-entry.png" });
  }
  await button.click();
  const dialog = page.getByRole("dialog", { name: "删除 Worker" });
  if (process.env.KRUN_DELETE_SCREENSHOTS) {
    await dialog.locator("input").evaluate((element) => {
      element.style.outline = "3px solid #dc2626";
      element.insertAdjacentHTML("beforebegin", '<span style="color:#fff;background:#dc2626;padding:4px 8px;border-radius:50%;font-weight:bold;width:fit-content">②</span>');
    });
    await page.screenshot({ path: "user-docs/public/screenshots/worker-delete/02-confirm.png" });
  }
  const confirm = dialog.getByRole("button", { name: "确认删除" });
  await expect(confirm).toBeDisabled();
  await dialog.locator("input").fill("wrong");
  await expect(confirm).toBeDisabled();
  await dialog.locator("input").fill("worker-versions");
  await confirm.click();
  await expect(dialog.getByRole("alert")).toBeVisible();
  await confirm.click();
  await expect(dialog).toBeHidden();
  await expect(page).toHaveURL(/workspace_resource=workers/);
  expect(requests).toBe(2);
  expect(errors).toEqual([]);
});

test("delete confirmation remains usable in a short dark mobile viewport", async ({ page }) => {
  await page.setViewportSize({ width: 375, height: 480 });
  await fixture(page);
  await page.addInitScript(() => localStorage.setItem("krun.theme", "dark"));
  await page.goto(origin + location);
  await page.getByRole("button", { name: "删除 Worker", exact: true }).click();
  const dialog = page.getByRole("dialog", { name: "删除 Worker" });
  await expect(dialog).toBeVisible();
  await dialog.locator("input").fill("worker-versions");
  await expect(dialog.getByRole("button", { name: "确认删除" })).toBeEnabled();
  await expect(page.locator("html")).toHaveClass(/dark/);
  const box = await dialog.boundingBox();
  expect(box.y).toBeGreaterThanOrEqual(0);
  expect(box.y + box.height).toBeLessThanOrEqual(480);
});

test("Worker observability retains environment and absolute time range across dashboards", async ({ page }) => {
  await fixture(page);
  await page.route("https://grafana.example.test/**", (route) =>
    route.fulfill({ contentType: "text/html", body: "<html><body>Grafana dashboard</body></html>" }),
  );
  await page.goto(origin + location + "&worker_tab=metrics&environment=preview");
  await expect(page.getByRole("tab", { name: "可观测" })).toHaveAttribute("aria-selected", "true");
  await expect(page.getByRole("tab", { name: "指标" })).toHaveAttribute("aria-selected", "true");
  const metrics = page.locator('iframe[title="Worker 指标"]');
  await expect(metrics).toHaveAttribute("src", /var-environment=preview/);
  await page.getByLabel("时间范围").selectOption("15");
  await expect.poll(async () => {
    const url = new URL(await metrics.getAttribute("src"));
    return Number(url.searchParams.get("to")) - Number(url.searchParams.get("from"));
  }).toBe(900_000);
  const before = new URL(await metrics.getAttribute("src"));
  await page.getByRole("tab", { name: "日志", exact: true }).click();
  const logs = page.locator('iframe[title="Worker 日志"]');
  await expect(logs).toHaveAttribute("src", /\/d\/logs\?/);
  const after = new URL(await logs.getAttribute("src"));
  for (const key of ["var-worker", "var-organization", "var-environment", "from", "to"]) {
    expect(after.searchParams.get(key)).toBe(before.searchParams.get(key));
  }
  await page.getByLabel("日志级别").selectOption("error");
  await expect(logs).toHaveAttribute("src", /var-level=error/);
  await page.getByRole("tab", { name: "指标", exact: true }).click();
  await expect(metrics).toHaveAttribute("src", before.href);
  await expect(page.getByRole("tab", { name: "链路追踪" })).toHaveCount(0);

  await page.getByRole("button", { name: "切换深色主题" }).click();
  await expect(metrics).toHaveAttribute("src", /theme=dark/);
  await page.setViewportSize({ width: 390, height: 720 });
  await page.getByRole("tab", { name: "日志", exact: true }).click();
  await expect(logs).toHaveAttribute("src", /theme=dark/);
  const frameBounds = await logs.boundingBox();
  expect(frameBounds.x + frameBounds.width).toBeLessThanOrEqual(391);
});

test("Worker observability shows scoped history and keeps the Grafana link", async ({ page }) => {
  const { state, errors } = await fixture(page);
  state.logHistory = true;
  state.extraLogEntries = 24;
  await page.clock.setFixedTime(new Date("2026-12-10T09:35:08Z"));
  await page.route("https://grafana.example.test/**", (route) => route.fulfill({ status: 200, body: "Grafana" }));
  await page.goto(origin + location + "&worker_tab=observability&environment=preview");
  const observability = page.getByRole("tab", { name: "可观测" });
  const logs = page.getByRole("tab", { name: "日志", exact: true });
  await expect(observability).toHaveAttribute("aria-selected", "true");
  await logs.click();
  await expect(page.getByText("preview: request completed", { exact: true })).toBeVisible();
  await expect(page.getByRole("link", { name: "在 Grafana 中打开" })).toHaveAttribute("href", /var-environment=preview/);
  await expect(page.locator('iframe[title="Worker 日志"]')).toHaveCount(0);
  const rawLog = page.getByText(/preview: request failed/);
  await expect(rawLog).toContainText("Error: upstream timeout");
  const logList = page.getByRole("list", { name: "Worker 日志" });
  const timestamp = logList.locator("time").first();
  await expect(timestamp).toHaveText("2分钟前");
  await expect(timestamp).toHaveAttribute("datetime", "2026-12-10T09:33:08Z");
  await expect(timestamp).toHaveAttribute("title", /2026/);
  if (process.env.KRUN_LOG_HISTORY_SCREENSHOT) {
    for (const [locator, label] of [
      [observability, "①"],
      [logs, "②"],
      [page.getByLabel("时间范围"), "③"],
      [logList, "④"],
    ]) {
      await locator.evaluate((element, label) => {
        const bounds = element.getBoundingClientRect();
        const badge = document.createElement("span");
        badge.textContent = label;
        const left = label === "④" ? bounds.left + 14 : bounds.right - 6;
        badge.style.cssText = `position:absolute;left:${left + window.scrollX}px;top:${bounds.top + window.scrollY - 13}px;z-index:1000;background:#b91c1c;color:white;border-radius:50%;padding:1px 6px;font-weight:700;pointer-events:none`;
        document.body.append(badge);
      }, label);
    }
    await page.screenshot({ path: process.env.KRUN_LOG_HISTORY_SCREENSHOT, fullPage: true });
  }
  await page.clock.setFixedTime(new Date("2026-12-10T09:36:08Z"));
  await expect(timestamp).toHaveText("3分钟前");
  await expect
    .poll(() => logList.evaluate((element) => element.scrollHeight > element.clientHeight))
    .toBe(true);
  await logList.focus();
  await page.keyboard.press("End");
  await expect.poll(() => logList.evaluate((element) => element.scrollTop)).toBeGreaterThan(0);
  await page.getByLabel("时间范围").selectOption("15");
  await page.getByLabel("日志级别").selectOption("error");
  await expect(rawLog).toBeVisible();
  await expect(page.getByText("preview: request completed", { exact: true })).toHaveCount(0);
  const last = state.logRequests.at(-1);
  expect(last.environment).toBe("preview");
  expect(last.level).toBe("error");
  expect(Date.parse(last.to) - Date.parse(last.from)).toBe(900_000);
  await page.getByRole("button", { name: "切换深色主题" }).click();
  await page.setViewportSize({ width: 390, height: 720 });
  const bounds = await page.getByRole("list", { name: "Worker 日志" }).boundingBox();
  expect(bounds.x + bounds.width).toBeLessThanOrEqual(391);
  await page.goto(origin + location + "&worker_tab=observability&environment=production");
  await page.getByRole("tab", { name: "日志", exact: true }).click();
  await expect(page.getByText("production: request completed", { exact: true })).toBeVisible();
  await expect(page.getByText("preview: request completed", { exact: true })).toHaveCount(0);
  expect(errors).toEqual([]);
});

test("build history groups identical outputs without changing the selected build", async ({ page }) => {
  const { state, errors } = await fixture(page);
  const live = state.builds[1];
  state.builds = [
    { ...live, id: "build-repeat", created_at: "2026-01-03T00:00:00Z" },
    live,
    { ...live, id: "build-old", artifact_id: "artifact-old", created_at: "2026-01-01T00:00:00Z" },
  ];
  state.versions["version-old"] = { ...state.versions["version-current"], id: "version-old", artifact_id: "artifact-old" };
  state.histories = { production: ["version-current", "version-current", "version-old"].map((version_id, i) => ({
    version_id, kind: "publish", operation_id: "op-" + i, time: state.builds[i].created_at,
  })) };
  await page.goto(origin + location);
  const table = page.getByRole("table", { name: "构建记录" });
  await expect(table).toBeVisible({ timeout: 5000 });
  await expect(table.locator("tbody")).toHaveCount(2);
  await expect(table.locator("tbody").first()).toContainText("这 2 次构建的产物相同");
  await expect(table.getByText("version-current")).toHaveCount(1);
  await expect(table.locator("td[rowspan='2']")).toContainText("100% 流量");
  await expect(table.locator("tbody").last()).toContainText("历史版本");
  await expect(table.locator("tbody").last()).toContainText("0% 流量");
  await table.getByRole("row").filter({ hasText: "build-live" }).getByRole("button", { name: "发布", exact: true }).click();
  await expect(page.getByRole("dialog")).toContainText("build-live");
  await page.keyboard.press("Escape");
  await page.getByRole("button", { name: /preview/ }).first().click();
  await expect(table).not.toContainText("version-current");
  await expect(table.getByText("未发布")).toHaveCount(2);
  await page.setViewportSize({ width: 390, height: 600 });
  await page.evaluate(() => document.documentElement.classList.add("dark"));
  await expect(table.getByText("build-live")).toBeVisible();
  expect(await table.evaluate((el) => el.scrollWidth <= el.clientWidth)).toBe(true);
  expect(errors).toEqual([]);
});

for (const mode of ["light", "dark", "mobile"]) {
  async function configure(page) {
    if (mode === "mobile") await page.setViewportSize({ width: 390, height: 844 });
    await page.addInitScript((v) => localStorage.setItem("krun.theme", v), mode === "dark" ? "dark" : "light");
    return fixture(page);
  }
  test(`Wrangler preflight blocks a missing binding in ${mode}`, async ({ page }) => {
    const { state } = await configure(page);
    state.preflight = {
      ready: false,
      checks: [
        { kind: "vars", name: "MODE", status: "matched" },
        { kind: "r2_buckets", name: "FILES", status: "matched" },
        { kind: "services", name: "ORDERS", status: "missing" },
        { kind: "services", name: "PAY", entrypoint: "Billing", status: "mismatch" },
      ],
    };
    await page.goto(origin + location);
    await page.getByRole("tab", { name: "构建", exact: true }).click();
    await page.getByRole("button", { name: "发布", exact: true }).first().click();
    const dialog = page.getByRole("dialog", { name: "发布构建版本" });
    await expect(dialog.getByText("缺少绑定")).toBeVisible();
    await expect(dialog.getByText("services.PAY → Billing")).toBeVisible();
    await expect(dialog.getByText("服务入口不匹配")).toBeVisible();
    await expect(dialog.getByRole("button", { name: "确认发布" })).toBeDisabled();
    expect(state.deploys).toHaveLength(0);
  });

  test(`script settings and named service editor in ${mode}`, async ({ page }) => {
    const { state } = await configure(page);
    await page.goto(origin + location + "&worker_tab=configurations");
    await page.getByText("脚本标签与日志采样", { exact: true }).click();
    const tags = page.getByLabel("脚本标签（每行一个）");
    await tags.fill("  team:orders  \n\n");
    await page.getByLabel("日志采样率（0 到 1）").fill("0.25");
    await page.getByRole("button", { name: "保存脚本设置" }).click();
    await expect.poll(() => state.settings?.observability.head_sampling_rate).toBe(0.25);
    await expect(tags).toHaveValue("team:orders");
    await page.getByText("管理环境草稿", { exact: true }).click();
    const editor = page.getByRole("region", { name: "服务绑定", exact: true });
    await editor.getByRole("button", { name: "添加服务绑定" }).click();
    const before = state.overviewReads;
    await editor.getByRole("button", { name: "保存服务绑定" }).click();
    await expect(page.getByText("请填写唯一的绑定名称和目标 Worker。", { exact: true })).toBeVisible();
    expect(state.servicePatch).toBeUndefined();
    await editor.getByLabel("绑定名称").fill("ORDERS");
    await editor.getByLabel("目标 Worker").fill("orders");
    await editor.getByLabel("HTTP 入口").fill("default");
    await editor.getByLabel("目标环境").fill("");
    expect(state.overviewReads).toBe(before);
    await editor.getByRole("button", { name: "保存服务绑定" }).click();
    await expect(editor.getByLabel("目标环境")).toHaveValue("production");
    await expect(editor.getByLabel("HTTP 入口")).toHaveValue("");
    expect(state.servicePatch.expected_revision).toBe(4);
    await editor.getByLabel("HTTP 入口").fill("Billing");
    await editor.getByRole("button", { name: "保存服务绑定" }).click();
    await expect.poll(() => state.servicePatch?.service_bindings?.ORDERS?.entrypoint).toBe("Billing");
    expect(state.servicePatch.expected_revision).toBe(5);
    expect(state.servicePatch.service_bindings.ORDERS.worker_id).toBe("worker-orders");
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
  });
}

test("Worker histories page independently, including repeated builds and linked configurations", async ({ page }) => {
  const { state, errors } = await fixture(page);
  const live = state.builds[1];
  state.builds = Array.from({ length: 23 }, (_, i) => ({
    ...live,
    id: "build-" + (123 - i),
    artifact_id: i < 12 ? live.artifact_id : "artifact-" + i,
    created_at: new Date(Date.UTC(2026, 10, 23 - i, 8)).toISOString(),
  }));
  state.histories = { production: state.builds.map((build, i) => ({
    version_id: i === 0 ? "version-current" : "release-" + (123 - i),
    kind: "publish",
    operation_id: "op-" + i,
    time: build.created_at,
  })) };
  state.configurations = state.builds.map((build, i) => ({
    id: "config-" + i,
    name: "生产配置 " + (123 - i),
    environment: "production",
    variables: { MODE: "production" },
    secret_names: [],
    created_at: build.created_at,
  }));
  state.versions["release-112"] = { ...state.versions["version-current"], id: "release-112", tag: "old-tag", artifact_id: "old" };
  await page.goto(origin + location + "&worker_tab=delivery");
  const table = page.getByRole("table", { name: "构建记录" });
  const builds = page.getByRole("navigation", { name: "构建记录分页" });
  const releases = page.getByRole("navigation", { name: "发布历史分页" });
  const next = (nav) => nav.getByRole("button", { name: "下一页" });
  const previous = (nav) => nav.getByRole("button", { name: "上一页" });
  await expect(table.locator("tbody tr")).toHaveCount(10);
  await expect(previous(builds)).toBeDisabled();
  await next(builds).click();
  await expect(table.locator("td[rowspan='2']")).toContainText("100% 流量");
  await expect(table).toContainText("这 12 次构建的产物相同");
  await expect(previous(releases)).toBeDisabled();
  await next(releases).click();
  await expect(page.getByText("release-113", { exact: true })).toBeVisible();
  await page.locator("div.border-t").filter({ has: page.getByText("old-tag", { exact: true }) }).getByRole("button", { name: "回滚到此版本" }).click();
  await expect(page.getByRole("dialog")).toContainText("old-tag");
  await page.keyboard.press("Escape");
  await expect(page.getByText("release-122", { exact: true })).toHaveCount(0);
  await next(builds).click();
  await expect(table.locator("tbody tr")).toHaveCount(3);
  await expect(next(builds)).toBeDisabled();
  await table.getByRole("row").filter({ hasText: "build-101" }).getByRole("button", { name: "发布", exact: true }).click();
  await expect(page.getByRole("dialog")).toContainText("build-101");
  await page.keyboard.press("Escape");
  await builds.getByRole("combobox").selectOption("20");
  await expect(table.locator("tbody tr")).toHaveCount(20);
  await expect(previous(builds)).toBeDisabled();
  await expect(previous(releases)).toBeEnabled();
  await page.getByRole("button", { name: /preview/ }).first().click();
  await expect(releases).toHaveCount(0);
  await expect(table.locator("tbody tr")).toHaveCount(10);
  await expect(table).not.toContainText("version-current");

  await page.goto(origin + location + "&worker_tab=configurations&configuration=config-21");
  const configs = page.getByRole("navigation", { name: "配置历史分页" });
  const detail = page.getByRole("region", { name: "配置版本详情" });
  await expect(next(configs)).toBeDisabled();
  await expect(detail).toContainText("生产配置 102");
  await expect(page.getByRole("button", { name: /生产配置 102/, pressed: true })).toBeVisible();
  await previous(configs).click();
  await expect(detail).toContainText("生产配置 113");
  await expect(page).toHaveURL(/configuration=config-10/);
  await page.setViewportSize({ width: 375, height: 550 });
  await page.evaluate(() => document.documentElement.classList.add("dark"));
  await next(configs).click();
  await expect(detail).toContainText("生产配置 103");
  await configs.getByRole("combobox").selectOption("20");
  await expect(detail).toContainText("生产配置 103");
  await expect(configs).toContainText("第 2 页，共 2 页");
  const queries = (suffix) => state.historyRequests.filter(({ path }) => path.endsWith(suffix)).map(({ query }) => query);
  expect(queries("/builds")).toContainEqual({ environment: "production", page: "3", per_page: "10" });
  expect(queries("/builds")).toContainEqual({ environment: "production", page: "1", per_page: "20" });
  expect(queries("/history")).toContainEqual({ page: "2", per_page: "10" });
  expect(queries("/configurations")[0]).toEqual({ page: "1", per_page: "10", selected: "config-21" });
  expect(await configs.evaluate((el) => el.scrollWidth <= el.clientWidth)).toBe(true);
  expect(errors).toEqual([]);
});

test("a failed build page retries the same page without resetting release history", async ({ page }) => {
  const { state, errors } = await fixture(page);
  const build = state.builds[1];
  state.builds = Array.from({ length: 11 }, (_, i) => ({ ...build, id: "retry-" + i }));
  state.histories = { production: state.builds.map((item) => ({
    operation_id: item.id, version_id: item.id, kind: "publish", time: item.created_at,
  })) };
  await page.goto(origin + location + "&worker_tab=delivery");
  const builds = page.getByRole("navigation", { name: "构建记录分页" });
  const releases = page.getByRole("navigation", { name: "发布历史分页" });
  await releases.getByRole("button", { name: "下一页" }).click();
  await expect(releases).toContainText("第 2 页");
  await page.route((url) => url.pathname.endsWith("/builds") && url.searchParams.get("page") === "2",
    (route) => route.fulfill({ status: 503, json: { error: { message: "retry page" } } }), { times: 1 });
  await builds.getByRole("button", { name: "下一页" }).click();
  await page.getByRole("alert").getByRole("button", { name: "重试" }).click();
  await expect(builds).toContainText("第 2 页");
  await expect(releases).toContainText("第 2 页");
  await expect(page.getByRole("table", { name: "构建记录" })).toContainText("retry-10");
  await page.setViewportSize({ width: 1000, height: 470 });
  await page.evaluate(() => document.documentElement.style.zoom = "125%");
  expect(await builds.evaluate((el) => el.scrollWidth <= el.clientWidth + 1)).toBe(true);
  expect(errors).toEqual([]);
});
