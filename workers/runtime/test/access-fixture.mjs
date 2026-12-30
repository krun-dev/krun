// Drive the real serving Supervisor and workerd with an isolated control-plane fixture.
// Run r2-workerd-smoke.mjs --access in the same Linux environment as the serving smoke.
import assert from "node:assert/strict";
import { createHash, generateKeyPairSync, randomBytes, sign } from "node:crypto";

const prefix = "/cdn-cgi/access/";
const issuer = "https://issuer.fixture.test";
const aud = "b".repeat(64);
const encode = (value) => Buffer.from(JSON.stringify(value)).toString("base64url");

export function accessFixture(descriptor) {
  const { publicKey, privateKey } = generateKeyPairSync("rsa", { modulusLength: 2048 });
  const secret = randomBytes(32).toString("base64url");
  const at = Date.now();
  const exp = Math.floor(at / 1000) + 3600;
  const identity = { sub: "u1", user_id: "alice", email: "alice@example.org" };
  const target = {
    worker_id: descriptor.worker_id,
    environment: descriptor.environment,
    aud,
    policy_version: 3,
  };
  const policy = {
    ...target,
    issuer,
    mode: "restricted",
    identity_delivery: "signed_jwt",
    identity_fields: ["email", "groups"],
    revoked_before_ms: at - 1,
    jwks: {
      keys: [{ ...publicKey.export({ format: "jwk" }), kid: "k1", alg: "RS256", use: "sig" }],
    },
    service_tokens: [],
    bypass_paths: ["/healthz", "/webhook/*", "/cdn-cgi/*"],
  };
  const jwt = (claims = {}, typ = "krun-access-session+jwt") => {
    const header = encode({ alg: "RS256", kid: "k1", typ });
    const payload = encode({
      ...identity,
      sid: "session",
      aud: [aud],
      iss: issuer,
      exp,
      iat_ms: at,
      krun_host: "fixture.test",
      krun_pv: policy.policy_version,
      ...claims,
    });
    const text = header + "." + payload;
    return text + "." + sign("RSA-SHA256", Buffer.from(text), privateKey).toString("base64url");
  };
  let session = jwt();
  const secondUser = { sub: "u2", sid: "other", user_id: "bob", email: "bob@example.org" };
  const secondSession = jwt(secondUser);
  const authenticated = { headers: { "cf-access-token": session } };
  const service = { "cf-access-client-id": "ci", "cf-access-client-secret": secret };
  let state;
  let assertions = 0;
  let exchanges = 0;
  let allowStatic = false;
  async function handle(request, response) {
    assert.equal(request.method, "POST");
    assert.equal(request.headers["x-runtime-pool"], "default");
    assert.equal(request.headers.authorization, "Bearer test");
    const chunks = [];
    for await (const chunk of request) chunks.push(chunk);
    const body = JSON.parse(Buffer.concat(chunks));
    const send = (value) => response.end(JSON.stringify(value));
    const action = request.url.split("/").pop();
    if (action === "static") {
      assert.equal(body.host, "static.fixture.test");
      assert.equal(body.service, "worker");
      return send({ allowed: allowStatic });
    }
    for (const [key, value] of Object.entries({
      ...target,
      policy_version: policy.policy_version,
      route_generation: 1,
      host: "fixture.test",
    })) {
      assert.equal(body[key], value, key);
    }
    switch (action) {
      case "assertion": {
        assertions++;
        const machine = body.client_id === "ci";
        if (machine) assert.equal(body.client_secret, secret);
        else if (body.token === secondSession) {
          // Give simultaneous cold requests time to join the same in-flight call.
          await new Promise((resolve) => setTimeout(resolve, 40));
        } else assert.equal(body.token, session);
        const user = body.token === secondSession ? secondUser : identity;
        return send({
          assertion: jwt(
            machine ? { sub: "", type: "app", common_name: "ci" } : user,
            "krun-access-assertion+jwt",
          ),
          expires_at: exp,
        });
      }
      case "identity":
        assert.equal(body.token, session);
        return send({ sub: identity.sub, groups: ["engineering"] });
      case "start":
        if (body.cli_callback) {
          assert.equal(body.cli_callback, "http://127.0.0.1:5555/callback");
          assert.equal(body.cli_state, "state");
          assert.equal(body.code_challenge, "challenge");
        } else {
          state = body.state;
          assert.equal(body.redirect_path, "/access-fixture?q=1");
        }
        return send({ location: issuer + prefix + "login?request=fixture" });
      case "exchange":
        exchanges++;
        if (body.code === "browser") assert.equal(body.state, state);
        else assert.equal(body.code_verifier, "verifier");
        return send({ token: session, redirect_path: "/access-fixture?q=1", expires_at: exp });
      default:
        assert.fail("unknown access operation");
    }
  }
  async function run(request, updateAccess, benchmark) {
    const get = (path, headers) => request(path, { headers });
    const app = "/access-fixture";
    const denied = await get(app);
    assert.equal(denied.status, 401);
    assert.equal(denied.headers.get("cache-control"), "no-store");
    // The same route can receive requests on multiple public HTTPS ports.
    for (const [host, origin, allowed] of [
      ["fixture.test:8443", "https://fixture.test:8443", true],
      ["fixture.test:8443", "https://fixture.test", false],
      ["fixture.test", "https://fixture.test:8443", false],
      ["fixture.test:443", "https://fixture.test", true],
    ]) {
      const logout = await request(prefix + "logout", {
        method: "POST",
        headers: { host, origin },
      });
      assert.equal(logout.status, allowed ? 303 : 403);
      // Same-origin upgrades proceed to credential validation.
      const upgrade = await get("/websocket", {
        host,
        origin,
        connection: "Upgrade",
        upgrade: "websocket",
      });
      assert.equal(upgrade.status, allowed ? 401 : 403);
    }
    const redirect = await get(app + "?q=1", { accept: "text/html" });
    assert.equal(redirect.status, 302);
    const start = await get(redirect.headers.get("location"));
    assert.equal(start.status, 302);
    assert.equal(start.headers.get("location"), issuer + prefix + "login?request=fixture");
    const stateCookie = start.headers.get("set-cookie").split(";")[0];
    const cb = prefix + "callback?code=browser&state=" + state;
    assert.equal((await get(cb)).status, 403);
    assert.equal(exchanges, 0);
    const callback = await get(cb, { cookie: stateCookie });
    assert.equal(callback.status, 303);
    assert.equal(callback.headers.get("location"), app + "?q=1");
    assert.ok(callback.headers.get("set-cookie").includes("CF_Authorization=" + session + ";"));
    assert.doesNotMatch(callback.headers.get("set-cookie"), /Domain=/i);
    const login = await get(
      prefix +
        "login?cli_callback=http%3A%2F%2F127.0.0.1%3A5555%2Fcallback&cli_state=state&code_challenge=challenge",
    );
    assert.equal(login.status, 302);
    const personal = await request(prefix + "token", {
      method: "POST",
      body: JSON.stringify({ code: "cli", code_verifier: "verifier" }),
    });
    assert.equal((await personal.json()).token, session);
    const spoof = {
      "cf-access-jwt-assertion": "forged",
      "x-krun-access-sub": "forged",
      "x-krun-access-private": "1",
      "cf-access-future": "forged",
    };
    const browser = {
      ...spoof,
      cookie: "theme=dark; CF_Authorization=" + session + "; " + stateCookie,
    };
    const result = await get(app, browser);
    assert.equal(result.status, 200, await result.clone().text());
    assert.match(result.headers.get("cache-control"), /private/);
    assert.equal(result.headers.get("set-cookie"), null);
    const seen = await result.json();
    assert.equal(seen["x-krun-access-sub"], "u1");
    assert.equal(seen["cf-access-authenticated-user-email"], identity.email);
    assert.equal(seen["x-krun-access-user-id"], undefined);
    assert.equal(seen.cookie, "theme=dark");
    assert.equal(seen["x-krun-access-private"], undefined);
    assert.equal(seen["cf-access-future"], undefined);
    assert.ok(seen["cf-access-jwt-assertion"]?.startsWith("ey"));
    assert.equal((await request(app, authenticated)).status, 200);
    assert.equal(assertions, 1);
    assert.equal(
      (await get(app, { "cf-access-token": seen["cf-access-jwt-assertion"] })).status,
      401,
    );
    const profile = await request(prefix + "get-identity", authenticated);
    assert.deepEqual(await profile.json(), { sub: "u1", groups: ["engineering"] });
    // Only update the service-token list. Keep the original browser cookie
    // and policy version across both generation changes.
    assert.equal((await get(app, service)).status, 401);
    policy.service_tokens.push({
      client_id: "ci",
      secret_hash: createHash("sha256").update(secret).digest("hex"),
      expires_at: new Date(exp * 1000).toISOString(),
    });
    await updateAccess();
    const machine = await (await get(app, service)).json();
    assert.equal(machine["x-krun-access-sub"], undefined);
    assert.ok(machine["cf-access-jwt-assertion"]);
    assert.equal(machine["cf-access-client-secret"], undefined);
    assert.equal(machine["cf-access-client-id"], undefined);
    assert.equal((await get(app, service)).status, 200);
    assert.equal(assertions, 2, "second machine request should hit the assertion cache");
    assert.equal((await get(app, { ...service, "cf-access-client-secret": "bad" })).status, 401);
    assert.equal((await (await get(app, browser)).json())["x-krun-access-sub"], "u1");
    const beforeRevoke = assertions;
    policy.service_tokens = [];
    await updateAccess();
    assert.equal((await get(app, service)).status, 401);
    assert.equal(assertions, beforeRevoke, "revoked credential must be rejected locally");
    assert.equal((await (await get(app, browser)).json())["x-krun-access-sub"], "u1");
    const beforeConcurrent = assertions;
    // The Worker explicitly marks this response as publicly cacheable. No
    // request has an app cookie or Authorization to force the private path.
    const readUser = async (token, expected) => {
      const result = await get("/access-cache", { "cf-access-token": token });
      assert.equal(result.status, 200);
      assert.match(result.headers.get("cache-control"), /private/);
      const body = await result.json();
      const claims = JSON.parse(Buffer.from(body.assertion.split(".")[1], "base64url"));
      assert.equal(body.sub, expected);
      assert.equal(claims.sub, expected);
    };
    await readUser(session, "u1");
    await Promise.all([
      readUser(secondSession, "u2"),
      readUser(secondSession, "u2"),
      readUser(session, "u1"),
    ]);
    assert.equal(
      assertions,
      beforeConcurrent + 1,
      "concurrent misses must share one assertion request",
    );
    for (const claims of [
      { aud: ["other"] },
      { aud: [aud, "other"] },
      { iss: "other" },
      { krun_host: "other.test" },
      { exp: 0 },
      { krun_pv: 2 },
      { iat_ms: at - 1 },
    ]) {
      assert.equal((await get(app, { "cf-access-token": jwt(claims) })).status, 401);
    }
    assert.equal((await get(app, { "cf-access-token": jwt({ krun_pv: 4 }) })).status, 503);
    for (const path of ["/healthz", "/webhook/order", "/webhook/batch/job"]) {
      const bypass = await get(path, {
        ...browser,
        ...service,
        authorization: "Bearer application",
      });
      assert.equal(bypass.status, 200);
      const headers = await bypass.json();
      assert.equal(headers.authorization, "Bearer application");
      assert.equal(headers.cookie, "theme=dark");
      assert.equal(
        Object.keys(headers).some((h) => /^(cf|x-krun)-access-/.test(h)),
        false,
      );
    }
    const webhook = await request("/webhook/event", { method: "POST", body: "payload" });
    assert.equal(webhook.status, 200);
    assert.equal((await request("/webhook", { method: "POST" })).status, 401);
    for (const path of [
      "/healthz/",
      "/healthz-extra",
      "/webhook",
      "/webhook-v2/order",
      prefix + "get-identity",
    ]) {
      assert.equal((await get(path)).status, 401, path);
    }
    for (const path of [
      "/webhook/%2e%2e/private",
      "/webhook/a%2fb",
      "/webhook//x",
      "/webhook/%255c",
    ]) {
      assert.equal((await get(path)).status, 400, path);
    }
    const staticPath = "/org/worker/" + "a".repeat(64) + "/index.html";
    const headers = { host: "static.fixture.test" };
    assert.equal((await get(staticPath, headers)).status, 403);
    allowStatic = true;
    assert.equal((await get(staticPath, headers)).status, 200);
    allowStatic = false;
    assert.equal((await get(staticPath, headers)).status, 403);
    console.log("KRUN ACCESS LOGIN, CLI, SERVICE, IDENTITY, BYPASS AND STATIC GATE PASSED");
    // Transition a hot route in place. Each update waits for the exact
    // WebSocket snapshot ACK rather than sleeping for a propagation interval.
    const originalSession = session;
    const timings = {};
    for (const mode of ["public", "none", "headers", "signed_jwt"]) {
      const old = session;
      policy.policy_version++;
      policy.mode = mode === "public" ? "public" : "restricted";
      policy.identity_delivery = mode === "public" ? "none" : mode;
      policy.identity_fields = ["user_id"];
      policy.bypass_paths = [];
      await updateAccess();
      session = jwt();
      authenticated.headers["cf-access-token"] = session;
      if (mode !== "public") {
        assert.equal((await get(app, { "cf-access-token": old })).status, 401);
        assert.equal((await get("/healthz")).status, 401);
        assert.equal((await get(app, service)).status, 401);
      }
      const res = await get(app, { ...spoof, ...authenticated.headers });
      assert.equal(res.status, 200);
      const seen = await res.json();
      const deliver = ["headers", "signed_jwt"].includes(mode);
      assert.equal(seen["x-krun-access-sub"], deliver ? "u1" : undefined);
      assert.equal(seen["x-krun-access-user-id"], deliver ? "alice" : undefined);
      assert.equal(seen["cf-access-authenticated-user-email"], undefined);
      assert.equal(seen["cf-access-token"], undefined);
      assert.equal(!!seen["cf-access-jwt-assertion"], mode === "signed_jwt");
      if (mode === "none") {
        assert.equal((await request(prefix + "get-identity", authenticated)).status, 403);
      }
      if (benchmark) {
        const before = assertions;
        timings[mode] = await measure(request, mode === "public" ? {} : authenticated);
        assert.equal(assertions, before, "hot requests must not fetch assertions");
      }
    }
    assert.equal(assertions, beforeConcurrent + 2);
    // Returning to the original mode must not revive its previous credential.
    assert.equal((await get(app, { "cf-access-token": originalSession })).status, 401);
    console.log("KRUN ACCESS HOT POLICY ACK, REVOCATION AND DELIVERY TRANSITIONS PASSED");
    if (benchmark) console.table(timings);
  }
  return { policy, handle, run, authenticated };
}

// End-to-end loopback HTTP, including Node, Pingora and workerd. Keep the
// response constant so differences in the echoed identity do not skew results.
async function measure(request, options) {
  const samples = [];
  for (let i = 0; i < 1100; i++) {
    const start = performance.now();
    const response = await request("/access-benchmark", options);
    assert.equal(response.status, 200);
    assert.equal(await response.text(), "ok");
    if (i >= 100) samples.push(performance.now() - start);
  }
  samples.sort((a, b) => a - b);
  const percentile = (q) => Number(samples[Math.ceil(samples.length * q) - 1].toFixed(3));
  return {
    n: samples.length,
    p50_ms: percentile(0.5),
    p95_ms: percentile(0.95),
    p99_ms: percentile(0.99),
  };
}
