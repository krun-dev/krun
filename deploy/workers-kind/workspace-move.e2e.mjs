import assert from "node:assert/strict";
import { execFileSync, spawn } from "node:child_process";
import { randomUUID } from "node:crypto";
import { mkdtempSync, mkdirSync, writeFileSync } from "node:fs";
import { request } from "node:http";
import { resolve, join } from "node:path";
import { setTimeout as delay } from "node:timers/promises";

const {
  KUBECONFIG: kubeconfig,
  KIND_CLUSTER_NAME: cluster,
  KRUN_UI_ORIGIN: origin,
  KRUN_CF_E2E_GATEWAY_ORIGIN: gateway,
  KRUN_TEST_WRANGLER_JS,
} = process.env;
assert(
  kubeconfig && cluster && origin && gateway,
  "Set the isolated kind context and both local origins",
);
for (const endpoint of [origin, gateway]) {
  assert.equal(new URL(endpoint).hostname, "127.0.0.1", "The fixture endpoints must be loopback");
}
const kube = (...args) =>
  execFileSync("kubectl", ["--kubeconfig", kubeconfig, ...args], {
    encoding: "utf8",
    timeout: 30000,
  });
assert.equal(kube("config", "current-context").trim(), "kind-" + cluster);
const binary = resolve(
  KRUN_TEST_WRANGLER_JS || "workers/builder/node_modules/wrangler/bin/wrangler.js",
);
mkdirSync(".data", { recursive: true });
const dir = mkdtempSync(resolve(".data/workspace-move-e2e-"));
const cookies = new Map();
let csrf;
async function http(path, { method = "GET", body, status = 200, token } = {}) {
  const headers = { origin, accept: "application/json" };
  if (token) headers.authorization = "Bearer " + token;
  else {
    headers.cookie = [...cookies.values()].join("; ");
    if (csrf) headers["x-csrf-token"] = csrf;
  }
  const form = body instanceof URLSearchParams;
  if (body !== undefined)
    headers["content-type"] = form ? "application/x-www-form-urlencoded" : "application/json";
  const response = await fetch(origin + path, {
    method,
    headers,
    redirect: "manual",
    body: body === undefined || form ? body : JSON.stringify(body),
    signal: AbortSignal.timeout(15000),
  });
  for (const cookie of response.headers.getSetCookie()) {
    const pair = cookie.split(";")[0];
    cookies.set(pair.split("=")[0], pair);
  }
  const text = await response.text();
  assert.equal(response.status, status, method + " " + path + " " + text.slice(0, 1600));
  if (response.status === 204) return null;
  return response.headers.get("content-type")?.includes("application/json")
    ? JSON.parse(text)
    : null;
}
const nonce = randomUUID().slice(0, 8);
const cf = "/api/v1/cloudflare/client/v4";
csrf = (await http("/api/auth/csrf", { method: "POST" })).csrf_token;
const login = await http("/api/auth/local/login", {
  method: "POST",
  body: new URLSearchParams({ return_to: "/" }),
});
const callback = new URL(login.redirect_url, origin);
await http(callback.pathname + callback.search, { status: 303 });
const me = await http("/api/auth/me");
if (!me.system_admin) {
  kube(
    "exec",
    "-n",
    "workers-mvp",
    "deploy/backend",
    "-c",
    "backend",
    "--",
    "/app/krun-server",
    "bootstrap",
    "--config",
    "/config/control.yaml",
    "--user",
    me.user.user_id,
  );
}
csrf = (await http("/api/auth/csrf", { method: "POST" })).csrf_token;
const createOrg = (name) =>
  http("/api/v1/orgs", { method: "POST", status: 201, body: { name: name + " " + nonce } });
const source = await createOrg("Source");
const target = await createOrg("Destination");
const sourceOrg = "/api/v1/orgs/" + source.id;
const targetOrg = "/api/v1/orgs/" + target.id;
const { workspace_id: workspace } = await http(sourceOrg + "/workspaces", {
  method: "POST",
  status: 201,
  body: { name: "Move " + nonce },
});
const scope = "/workspaces/" + workspace;
const script = "workspace-move-" + nonce;
const account = cf + "/accounts/" + workspace;
const scriptPath = account + "/workers/scripts/" + script;
const oldPath = sourceOrg + scope;
const newPath = targetOrg + scope;
const workerPath = "/workers/" + script;

async function deployKey(base) {
  const policy = {
    schema_version: 1,
    statements: [
      {
        effect: "allow",
        resource: { kind: "workspace", ids: [workspace] },
        actions: [
          "workspace.read",
          "worker.list",
          "worker.create",
          "worker.hostname.read",
          "worker.hostname.manage",
        ],
      },
      {
        effect: "allow",
        resource: { kind: "worker", all_in_workspace: true },
        actions: [
          "worker.read",
          "worker.update",
          "worker.version.read",
          "worker.version.create",
          "worker.publish",
        ],
      },
    ],
  };
  return (
    await http(base + "/api-keys", {
      method: "POST",
      status: 201,
      body: { name: "Wrangler deploy", expires_in: 3600, policy },
    })
  ).key;
}

const config = join(dir, "wrangler.json");
writeFileSync(
  config,
  JSON.stringify({
    name: script,
    account_id: workspace,
    main: "index.js",
    compatibility_date: "2026-09-28",
    workers_dev: true,
    vars: { MARKER: "first" },
    assets: { directory: "public", binding: "ASSETS", run_worker_first: ["/assert"] },
  }),
);
writeFileSync(
  join(dir, "index.js"),
  `
export default {
  fetch(request, env) {
    if (new URL(request.url).pathname === "/assert") {
      return Response.json({ marker: env.MARKER, secret: env.TRANSFER_SECRET === "fixture-value" });
    }
    return env.ASSETS.fetch(request);
  },
};`,
);
mkdirSync(join(dir, "public"));
writeFileSync(join(dir, "public", "index.html"), "<!doctype html><p>Workspace fixture</p>");

let commands = 0;
async function wrangler(token, args, input = "") {
  const child = spawn(process.execPath, [binary, ...args, "--config", config], {
    cwd: dir,
    env: {
      ...process.env,
      NO_PROXY: "127.0.0.1",
      CI: "true",
      CLOUDFLARE_ACCOUNT_ID: workspace,
      CLOUDFLARE_API_BASE_URL: origin + cf,
      CLOUDFLARE_API_TOKEN: token,
      WRANGLER_SEND_METRICS: "false",
      XDG_CONFIG_HOME: dir,
      WRANGLER_LOG_PATH: join(dir, "wrangler-private.log"),
    },
    stdio: ["pipe", "pipe", "pipe"],
  });
  let output = "";
  child.stdout.on("data", (data) => {
    output += data;
  });
  child.stderr.on("data", (data) => {
    output += data;
  });
  child.stdin.end(input);
  const timer = setTimeout(() => child.kill("SIGTERM"), 180000);
  const status = await new Promise((resolve, reject) => {
    child.once("error", reject);
    child.once("close", resolve);
  }).finally(() => clearTimeout(timer));
  output = output.replaceAll(token, "[redacted]");
  writeFileSync(join(dir, "command-" + ++commands + ".log"), output, { mode: 0o600 });
  assert.equal(status, 0, args.join(" ") + " failed: " + output.slice(-7000));
  return output;
}

async function waitRelease(base, version) {
  let operation;
  for (let attempt = 0; attempt < 80; attempt++) {
    const { items } = await http(base + workerPath + "/operations");
    operation = items.find((item) => item.version_id === version);
    if (operation?.state === "available") return;
    assert(!["failed", "superseded"].includes(operation?.state), JSON.stringify(operation));
    await delay(500);
  }
  assert.fail("Serving did not confirm the release: " + JSON.stringify(operation));
}

const oldKey = await deployKey(oldPath);
const publish = await wrangler(oldKey, ["deploy"]);
const first = (await http(scriptPath + "/versions", { token: oldKey })).result.items[0].id;
assert(publish.includes("Current Version ID: " + first));
await waitRelease(oldPath, first);
console.log("PASS Wrangler deploy uploaded modules and assets and published Version " + first);
await wrangler(oldKey, ["secret", "put", "TRANSFER_SECRET"], "fixture-value\n");

const worker = await http(oldPath + workerPath);
const production = (await http(oldPath + workerPath + "/environments")).items.find(
  (environment) => environment.name === "production",
);
const host = production.hosts[0];
assert(host, "Production Worker has no Gateway hostname");

function callServing(path, hostname = host) {
  return new Promise((resolve, reject) => {
    const req = request(
      new URL(path, gateway),
      {
        headers: { host: hostname },
        signal: AbortSignal.timeout(5000),
      },
      (response) => {
        let body = "";
        response.setEncoding("utf8");
        response.on("data", (part) => {
          body += part;
        });
        response.on("end", () => resolve({ status: response.statusCode, body }));
        response.on("error", reject);
      },
    );
    req.on("error", reject);
    req.end();
  });
}
async function waitServing(marker) {
  for (let i = 0; i < 60; i++) {
    const response = await callServing("/assert");
    if (response.status === 200 && JSON.parse(response.body).marker === marker) {
      assert.equal(JSON.parse(response.body).secret, true);
      return;
    }
    await delay(500);
  }
  assert.fail("Worker did not serve " + marker);
}
await waitServing("first");
await waitRelease(oldPath, production.version_id);
assert.match((await callServing("/")).body, /Workspace fixture/);

// Self-service creation grants the creator workspace_admin. Only remove
// that fixture grant, since workspace policies must block a transfer.
const grants = await http(oldPath + "/role-assignments");
assert.equal(grants.items.length, 1);
const creator = grants.items[0];
assert.equal(creator.role_id, "workspace_admin");
assert.equal(creator.subject_kind, "user");
assert.equal(creator.subject_id, me.user.user_id);
assert.equal(creator.scope_kind, "workspace");
assert.equal(creator.scope_id, workspace);
await http(sourceOrg + "/role-assignments/" + creator.assignment_id, {
  method: "DELETE",
  status: 204,
});

const transfer = "/api/v1/workspace-transfers";
let plan = await http(transfer, {
  method: "POST",
  status: 201,
  body: {
    workspace_id: workspace,
    source_organization_id: source.id,
    target_organization_id: target.id,
  },
});
for (
  let attempt = 0;
  plan.blockers.includes("WORKER_RELEASE_IN_PROGRESS") && attempt < 60;
  attempt++
) {
  await delay(500);
  plan = await http(transfer + "/" + plan.transfer_id);
}
assert.deepEqual(plan.blockers, []);
for (const side of ["source", "target"]) {
  plan = await http(transfer + "/" + plan.transfer_id + "/approvals", {
    method: "POST",
    body: { side, plan_digest: plan.plan_digest, expected_revision: plan.revision },
  });
}
let moving = true;
const during = (async () => {
  const samples = [];
  for (let count = 0; moving || count < 10; count++) {
    samples.push(await callServing("/assert"));
    await delay(75);
  }
  return samples;
})();
let moved;
try {
  moved = await http(account + "/move", {
    method: "POST",
    body: { destination_organization_id: target.id },
  });
} finally {
  moving = false;
}
const samples = await during;
assert.equal(moved.result.account_id, workspace);
assert.equal(moved.result.destination_organization_id, target.id);
for (const sample of samples) {
  assert.equal(sample.status, 200);
  assert.deepEqual(JSON.parse(sample.body), { marker: "first", secret: true });
}

await http(oldPath + workerPath, { status: 404 });
await http(scriptPath + "/versions", { token: oldKey, status: 401 });
assert.equal((await http(newPath + workerPath)).id, worker.id);
assert.equal(
  (await http(newPath + workerPath + "/environments")).items.find(
    (env) => env.name === "production",
  ).version_id,
  production.version_id,
);
const newKey = await deployKey(newPath);
assert(
  (await http(scriptPath + "/versions", { token: newKey })).result.items.some(
    (v) => v.id === first,
  ),
);
await waitServing("first");
assert.match((await callServing("/")).body, /Workspace fixture/);
console.log(
  "PASS Workspace move kept the Worker, Version, assets, Secret and Gateway hostname (" +
    samples.length +
    " successful traffic samples during cutover)",
);
await wrangler(newKey, ["deploy", "--var", "MARKER:second"]);
const latest = (await http(scriptPath + "/versions", { token: newKey })).result.items[0].id;
await waitRelease(newPath, latest);
await waitServing("second");
console.log("PASS Wrangler deploy after move used the same Cloudflare Account ID");
