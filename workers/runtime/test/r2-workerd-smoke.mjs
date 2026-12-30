import { configHead, configBundle, serveConfigFixture } from "./config-coordinator-fixture.mjs";
import { fixtureConfigEpoch } from "./entry-source.mjs";
import { fixtureRead, readObjectURL } from "./read-grant.mjs";
import assert from "node:assert/strict";
import { createHash, createHmac } from "node:crypto";
import { readFileSync, writeFileSync, appendFileSync, mkdtempSync, rmSync } from "node:fs";
import http from "node:http";
import net from "node:net";
import { tmpdir } from "node:os";
import path from "node:path";
import { spawn } from "node:child_process";
import { gzipSync } from "node:zlib";
import { fileURLToPath } from "node:url";
import { runProject } from "./r2-project-scenarios.mjs";

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const liveFile = process.argv
  .find((value) => value.startsWith("--grant-file="))
  ?.slice("--grant-file=".length);
const liveGrant = liveFile ? JSON.parse(readFileSync(liveFile, "utf8")) : null;
const projectFile = process.argv
  .find((value) => value.startsWith("--project-file="))
  ?.slice("--project-file=".length);
const project = projectFile ? JSON.parse(readFileSync(projectFile, "utf8")) : null;
const directory = mkdtempSync(path.join(tmpdir(), "krun-r2-smoke-"));
const sha = (value) => createHash("sha256").update(value).digest("hex");
const hmac = (key, value) => createHmac("sha256", key).update(value).digest();
const encode = (value) =>
  encodeURIComponent(value).replace(
    /[!'()*]/g,
    (c) => "%" + c.charCodeAt(0).toString(16).toUpperCase(),
  );
const listen = (server) =>
  new Promise((resolve) => server.listen(0, "127.0.0.1", () => resolve(server.address().port)));
const freePort = async () => {
  const server = net.createServer();
  const port = await listen(server);
  await new Promise((resolve) => server.close(resolve));
  return port;
};
function tar(files) {
  const chunks = [];
  for (const [name, value] of Object.entries(files)) {
    const bytes = Buffer.from(value);
    const header = Buffer.alloc(512);
    header.write(name, 0, 100);
    header.write("0000644\0", 100, 8);
    header.write("0000000\0", 108, 8);
    header.write("0000000\0", 116, 8);
    header.write(bytes.length.toString(8).padStart(11, "0") + "\0", 124, 12);
    header.fill(32, 148, 156);
    header[156] = 48;
    header.write("ustar\0", 257, 6);
    const checksum = header.reduce((a, b) => a + b, 0);
    header.write(checksum.toString(8).padStart(6, "0") + "\0 ", 148, 8);
    chunks.push(header, bytes, Buffer.alloc((512 - (bytes.length % 512)) % 512));
  }
  return gzipSync(Buffer.concat([...chunks, Buffer.alloc(1024)]));
}
const sharedValidator = process.argv.includes("--shared-validator");
const supervisor = process.env.KRUN_TEST_SUPERVISOR;
assert.ok(!(supervisor && sharedValidator), "supervisor is only for serving runtimes");
let servingAcknowledgements = 0;
const sharedSource = `import {env, WorkerEntrypoint} from 'cloudflare:workers';
if (env.FAIL) {
  throw new Error('Rejected candidate fixture');
}
let owner = null;
export class KrunValidation extends WorkerEntrypoint {
  async ping() {
    const marker = this.env.MARKER;
    if (owner !== null && owner !== marker) {
      throw new Error('Candidate loader state crossed versions');
    }
    owner = marker;
    if (this.env[this.env.SECRET_BINDING] !== marker + '-secret' ||
        this.env[this.env.OTHER_BINDING] !== undefined) {
      throw new Error('Candidate secrets crossed services');
    }
    const key = 'https://shared-validator.test/identical-key';
    const previous = await caches.default.match(key);
    if (previous && await previous.text() !== marker) {
      throw new Error('Candidate cache crossed versions');
    }
    await caches.default.put(key, new Response(marker));
    await new Promise(resolve => setTimeout(resolve, 20));
    const current = await caches.default.match(key);
    if (!current || await current.text() !== marker) {
      throw new Error('Concurrent candidate changed cache');
    }
    let denied = false;
    try {
      await this.env.BUCKET.put('shared-validator-must-not-write', marker);
    } catch (error) {
      denied = error.message === 'Storage signer unavailable';
    }
    if (!denied) {
      throw new Error('Shared validator obtained storage access');
    }
    return true;
  }
}
export default {fetch() {return new Response('unused');}};
`;
const source = sharedValidator
  ? sharedSource
  : project
    ? readFileSync(project.source, "utf8")
    : `import { env as imported, WorkerEntrypoint } from 'cloudflare:workers';
const atModuleScope = imported.BUCKET;
let validationTouched = false;
export default class extends WorkerEntrypoint {
  async fetch(request) {
    if (atModuleScope !== this.env.BUCKET || typeof atModuleScope.resumeMultipartUpload !== 'function') {
      throw new Error('binding initialization mismatch');
    }
    if (new URL(request.url).pathname === '/access-cache') {
      return Response.json({
        sub: request.headers.get("x-krun-access-sub"),
        assertion: request.headers.get("cf-access-jwt-assertion")
      }, { headers: { "cache-control": "public, max-age=600" } });
    }
    if (new URL(request.url).pathname === '/access-benchmark') {
      return new Response('ok');
    }
    if (/^\\/(healthz|webhook|access-fixture)/.test(new URL(request.url).pathname)) {
      return Response.json(Object.fromEntries(request.headers), {
        headers: { "set-cookie": "CF_Authorization=overwritten", "cache-control":"public" }
      });
    }
    if (new URL(request.url).pathname === '/origin-check') {
      const url = new URL(request.url);
      return Response.json({
        method: request.method,
        url: request.url,
        protocol: url.protocol,
        port: url.port,
        matchesUrl: request.headers.get("origin") === url.origin,
        forwardedProto: request.headers.get("x-forwarded-proto"),
        forwarded: request.headers.get("forwarded"),
        tlsVersion: request.cf?.tlsVersion ?? "",
        body: await request.text(),
      });
    }
    if (new URL(request.url).pathname === '/websocket') {
      const [client, server] = Object.values(new WebSocketPair());
      server.accept();
      server.addEventListener('message', ({data}) => server.send('echo:' + data));
      return new Response(null, {status: 101, webSocket: client});
    }
    if (new URL(request.url).pathname === '/validation-storage-prime') {
      return Response.json(await this.env.BUCKET.head('validation-must-not-write'));
    }
    if (new URL(request.url).pathname === '/validation-state') {
      const cached = await caches.default.match('https://cached.fixture.test/item');
      return Response.json({
        validationTouched,
        secret: this.env.TEST_SECRET ?? null,
        cached: cached ? await cached.text() : null,
      });
    }
    if (new URL(request.url).pathname === '/download') {
      const object = await this.env.BUCKET.get('large.bin');
      return new Response(object.body);
    }
    if (new URL(request.url).pathname === '/direct-fixture') {
      const object = await this.env.BUCKET.get('console.txt');
      try {
        return Response.json({
          text: await object.text(),
          custom: object.customMetadata,
          type: object.httpMetadata.contentType,
        });
      } finally {
        await this.env.BUCKET.delete('console.txt');
      }
    }
    if (new URL(request.url).pathname === '/cache-fixture') {
      const key = 'https://cached.fixture.test/item';
      if (request.method === 'POST') {
        const custom = new Request(key, {cf:{cacheKey:'fixture-key'}});
        await caches.default.put(custom, new Response('custom', {headers:{'Cache-Control':'max-age=60'}}));
        await caches.default.put(key, new Response('0123456789', {
          headers: {'Cache-Control':'max-age=60','Content-Length':'10','ETag':'"cache-v1"'},
        }));
        const hit = await caches.default.match(custom);
        if (await hit?.text() !== 'custom' || !await caches.default.delete(custom)) {
          throw new Error('Custom cache key did not isolate entries');
        }
        return new Response(null, {status:204});
      }
      if (request.method === 'DELETE') {
        return Response.json({deleted:await caches.default.delete(key)});
      }
      return await caches.default.match(new Request(key, {headers:request.headers})) || new Response(null, {status:404});
    }
    if (new URL(request.url).pathname === '/multipart-abort') {
      const url = new URL(request.url);
      const key = 'explorer/abort-fixture';
      if (url.searchParams.get('action') === 'create') {
        const upload = await this.env.BUCKET.createMultipartUpload(key);
        return Response.json({key,uploadId:upload.uploadId});
      }
      const upload = this.env.BUCKET.resumeMultipartUpload(key,url.searchParams.get('uploadId'));
      if (url.searchParams.get('action') === 'abort') {
        await upload.abort();
        return new Response(null,{status:204});
      }
      try {
        return Response.json(await upload.uploadPart(1,'discard'));
      } catch {
        return new Response(null,{status:400});
      }
    }
    try {
      const put = await this.env.BUCKET.put('hello.txt', request.body, {
        customMetadata: { '中文': '保留大小写' },
        httpMetadata: { contentType: 'text/plain' },
      });
      const get = await this.env.BUCKET.get('hello.txt');
      const text = await get.text();
      const dated = await this.env.BUCKET.get('hello.txt', {
        onlyIf: { uploadedBefore: new Date(get.uploaded.getTime() + 60123) },
      });
      if (await dated.text() !== text) {
        throw new Error('subsecond conditional GET changed the response');
      }
      const conditional = await this.env.BUCKET.get('hello.txt', {
        onlyIf: new Headers({ 'if-none-match': get.httpEtag }),
      });
      const createConflict = await this.env.BUCKET.put('hello.txt', 'must-not-overwrite', {
        onlyIf: { etagDoesNotMatch: '*' },
      });
      const staleWrite = await this.env.BUCKET.put('hello.txt', 'must-not-overwrite', {
        onlyIf: { etagMatches: '00000000000000000000000000000000' },
      });
      const range = await this.env.BUCKET.get('hello.txt', { range: { offset: 0, length: 8 } });
      await this.env.BUCKET.put('range-copy.txt', range.body);
      const rangeText = await (await this.env.BUCKET.get('range-copy.txt')).text();
      await this.env.BUCKET.delete('range-copy.txt');
      const gzipBytes = new Uint8Array([31, 139, 8, 0, 0, 0, 0, 0, 2, 255, 75, 175, 202, 44, 80, 72, 203, 172, 40, 41, 45, 74, 5, 0, 54, 88, 60, 135, 12, 0, 0, 0]);
      await this.env.BUCKET.put('encoded.txt', gzipBytes, {httpMetadata:{contentEncoding:'gzip'}});
      const compressed = await this.env.BUCKET.get('encoded.txt');
      const compressedBytes = new Uint8Array(await compressed.arrayBuffer());
      if (compressedBytes.length !== gzipBytes.length || !compressedBytes.every((value,index)=>value===gzipBytes[index])) {
        throw new Error('compressed object bytes changed during transport');
      }
      await this.env.BUCKET.delete('encoded.txt');
      const list = await this.env.BUCKET.list({ include: ['customMetadata'] });
      for (const key of ['page-a','page-b','page-c']) {
        await this.env.BUCKET.put(key, '');
      }
      const firstPage = await this.env.BUCKET.list({prefix:'page-',limit:1});
      const pageKeys = firstPage.objects.map(object=>object.key);
      let cursor = firstPage.cursor;
      while (cursor) {
        const page = await this.env.BUCKET.list({prefix:'page-',limit:1,cursor});
        pageKeys.push(...page.objects.map(object=>object.key));
        cursor = page.cursor;
      }
      let tamperRejected = false;
      try {
        await this.env.BUCKET.list({prefix:'other',limit:1,cursor:firstPage.cursor});
      } catch {tamperRejected = true;}
      await this.env.BUCKET.delete(['page-a','page-b','page-c']);

      await this.env.BUCKET.delete('hello.txt');
      return Response.json({
        size: put.size,
        versionMatches: put.version === get.version,
        bodyUsed: get.bodyUsed,
        textLength: text.length,
        custom: get.customMetadata,
        listed: list.objects.map(o => o.key),
        conditionalBodyAbsent: !('body' in conditional),
        createConflict: createConflict === null,
        staleWriteConflict: staleWrite === null,
        range: rangeText,
        pageKeys,
        tamperRejected,
        missing: await this.env.BUCKET.head('hello.txt'),
      });
    } finally {
      await this.env.BUCKET.delete(['hello.txt','encoded.txt','page-a','page-b','page-c']);
    }
  }
}
export class KrunValidation extends WorkerEntrypoint {
  async ping() {
    validationTouched = true;
    if (this.env.TEST_SECRET !== 'candidate-only') {
      throw new Error('Candidate secret was not supplied');
    }
    const key = 'https://cached.fixture.test/item';
    if (await caches.default.match(key)) {
      throw new Error('Serving cache leaked into validation');
    }
    await caches.default.put(key, new Response('candidate-cache'));
    let denied = false;
    try {
      await this.env.BUCKET.put('validation-must-not-write', 'candidate');
    } catch (error) {
      denied = error.message === 'Storage signer unavailable';
    }
    if (!denied) {
      throw new Error('Validation obtained object storage access');
    }
    return { ok: true };
  }
}
`;

const manifest = {
  schema_version: 2,
  profile: "workerd-bundle-v2",
  compatibility_date: project?.compatibility_date ?? "2026-09-28",
  compatibility_flags: [],
  main_module: "index.js",
  modules: [
    {
      name: "index.js",
      path: "modules/index.js",
      type: "esm",
      sha256: sha(source),
      size_bytes: Buffer.byteLength(source),
    },
  ],
};
const archive = tar({ "manifest.json": JSON.stringify(manifest), "modules/index.js": source });
const descriptor = {
  id: "version-r2",
  organization_id: "org-test",
  worker_id: "svc-test",
  environment: "production",
  artifact_id: "artifact-r2",
  profile: manifest.profile,
  compatibility_date: manifest.compatibility_date,
  compatibility_flags: [],
  module_sha256: sha(source),
  variables: project?.variables ?? {},
  r2_buckets: {
    [project?.binding ?? "BUCKET"]: {
      bucket_id: "bucket-test",
      bucket_name: "test",
      store_id: "primary",
    },
  },
};
let grantRequests = 0;
let staticGrantRequests = 0;
let staticObjectRequests = 0;
const staticBody = Buffer.from("<!doctype html><title>STS static fixture</title>");
let secretRequests = 0;
let servingRequests = 0;
let firstStorageData;
const storageStarted = new Promise((resolve) => {
  firstStorageData = resolve;
});
const objects = new Map();
let invalidSignature = false;
let largeFinished = false;
let largeCancelled;
const largeClosed = new Promise((resolve) => {
  largeCancelled = resolve;
});
function verify(request) {
  const url = new URL(request.url, "http://" + request.headers.host);
  const signature = url.searchParams.get("X-Amz-Signature");
  const credential = url.searchParams.get("X-Amz-Credential");
  const stamp = url.searchParams.get("X-Amz-Date");
  const names = url.searchParams.get("X-Amz-SignedHeaders");
  if (
    !signature ||
    !credential ||
    !stamp ||
    !names ||
    url.searchParams.get("X-Amz-Security-Token") !== "test-session" ||
    url.searchParams.get("X-Amz-Expires") !== "60"
  ) {
    return false;
  }
  url.searchParams.delete("X-Amz-Signature");
  const query = [...url.searchParams]
    .map(([k, v]) => [encode(k), encode(v)])
    .sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0))
    .map(([k, v]) => k + "=" + v)
    .join("&");
  const scope = credential.split("/").slice(1).join("/");
  const canonical = [
    request.method,
    url.pathname,
    query,
    names
      .split(";")
      .map((name) => name + ":" + String(request.headers[name]).trim().replace(/\s+/g, " ") + "\n")
      .join(""),
    names,
    "UNSIGNED-PAYLOAD",
  ].join("\n");
  let key = "AWS4test-secret";
  for (const component of scope.split("/")) {
    key = hmac(key, component);
  }
  return (
    hmac(key, "AWS4-HMAC-SHA256\n" + stamp + "\n" + scope + "\n" + sha(canonical)).toString(
      "hex",
    ) === signature
  );
}
const storage = http.createServer(async (request, response) => {
  if (!verify(request)) {
    invalidSignature = true;
    response.writeHead(403);
    response.end();
    return;
  }
  const url = new URL(request.url, "http://storage.test");
  const key = decodeURIComponent(url.pathname);
  if (request.method === "PUT") {
    // MinIO rejects a streamed PUT without a known Content-Length.
    if (key.endsWith("/range-copy.txt") && request.headers["content-length"] !== "8") {
      request.resume();
      response.writeHead(411);
      response.end();
      return;
    }
    const current = objects.get(key);
    if (
      (request.headers["if-none-match"] === "*" && current) ||
      (request.headers["if-match"] && request.headers["if-match"] !== current?.etag)
    ) {
      request.resume();
      response.writeHead(412);
      response.end();
      return;
    }
    const chunks = [];
    for await (const chunk of request) {
      firstStorageData();
      chunks.push(chunk);
    }
    const bytes = Buffer.concat(chunks);
    objects.set(key, {
      bytes,
      metadata: request.headers["x-amz-meta-krun-v1"],
      etag: '"' + createHash("md5").update(bytes).digest("hex") + '"',
    });
    response.writeHead(200);
    response.end();
    return;
  }
  if (request.method === "DELETE") {
    objects.delete(key);
    response.writeHead(204);
    response.end();
    return;
  }
  if (url.searchParams.has("list-type")) {
    const prefix = "/test-bucket/" + url.searchParams.get("prefix");
    const all = [...objects.keys()].filter((key) => key.startsWith(prefix)).sort();
    const offset = Number(url.searchParams.get("continuation-token") ?? "0");
    const limit = Number(url.searchParams.get("max-keys"));
    const batch = all.slice(offset, offset + limit);
    const contents = batch
      .map((key) => "<Contents><Key>" + key.slice("/test-bucket/".length) + "</Key></Contents>")
      .join("");
    const truncated = offset + limit < all.length;
    response.writeHead(200, { "content-type": "application/xml" });
    response.end(
      "<ListBucketResult>" +
        contents +
        "<IsTruncated>" +
        truncated +
        "</IsTruncated>" +
        (truncated
          ? "<NextContinuationToken>" + (offset + limit) + "</NextContinuationToken>"
          : "") +
        "</ListBucketResult>",
    );
    return;
  }
  const object = objects.get(key);
  if (!object) {
    response.writeHead(404);
    response.end();
    return;
  }
  if (request.headers["if-none-match"] === object.etag) {
    response.writeHead(304);
    response.end();
    return;
  }
  if (key.endsWith("/large.bin")) {
    response.once("finish", () => {
      largeFinished = true;
    });
    response.once("close", () => {
      largeCancelled();
    });
  }
  let bytes = object.bytes;
  const headers = {
    "content-length": bytes.length,
    "last-modified": new Date().toUTCString(),
    etag: object.etag,
    "x-amz-meta-krun-v1": object.metadata,
  };
  if (request.headers.range) {
    const match = request.headers.range.match(/^bytes=(\d+)-(\d*)$/);
    const offset = Number(match[1]);
    const end = match[2] ? Number(match[2]) : bytes.length - 1;
    bytes = bytes.subarray(offset, end + 1);
    headers["content-length"] = bytes.length;
    headers["content-range"] = "bytes " + offset + "-" + end + "/" + object.bytes.length;
    response.writeHead(206, headers);
  } else {
    response.writeHead(200, headers);
  }
  if (key.endsWith("/large.bin") && request.method === "GET") {
    let offset = 0;
    let timer;
    const pump = () => {
      if (response.destroyed) {
        return;
      }
      if (offset >= bytes.length) {
        response.end();
        return;
      }
      const chunk = bytes.subarray(offset, offset + 64 * 1024);
      offset += chunk.length;
      if (response.write(chunk)) {
        timer = setTimeout(pump, 5);
      } else {
        response.once("drain", () => {
          timer = setTimeout(pump, 5);
        });
      }
    };
    response.once("close", () => clearTimeout(timer));
    pump();
    return;
  }
  response.end(request.method === "HEAD" ? undefined : bytes);
});
const storagePort = await listen(storage);
const mockGrant = {
  version_id: descriptor.id,
  binding: "BUCKET",
  bucket_id: "bucket-test",
  store_id: "primary",
  endpoint: "http://127.0.0.1:" + storagePort,
  region: "us-east-1",
  bucket: "test-bucket",
  prefix: "worker-data/org/test/buckets/test/",
  addressing_style: "path",
  access_key_id: "test-access",
  secret_access_key: "test-secret",
  session_token: "test-session",
  lease_until: new Date(Date.now() + 300000),
  expires_at: new Date(Date.now() + 3600000),
  cursor_key: "test-cursor-key",
};
const grant = liveGrant
  ? {
      ...liveGrant,
      version_id: descriptor.id,
      binding: project?.binding ?? "BUCKET",
      bucket_id: "bucket-test",
      store_id: "primary",
    }
  : mockGrant;
const benchmark = process.argv.includes("--access-benchmark");
const access =
  benchmark || process.argv.includes("--access")
    ? (await import("./access-fixture.mjs")).accessFixture(descriptor)
    : null;
if (access) assert.ok(supervisor, "--access requires KRUN_TEST_SUPERVISOR");
const platform = http.createServer((request, response) => {
  if (access && request.url.startsWith("/api/internal/workers/access/")) {
    void access.handle(request, response);
    return;
  }
  if (request.url.endsWith("/secrets")) {
    secretRequests++;
  }
  response.setHeader("content-type", "application/json");
  const url = readObjectURL(
    new URL(request.url, "http://127.0.0.1:" + platform.address().port),
    request.method,
  );
  if (url.pathname.startsWith("/config/")) {
    servingRequests++;
  }
  if (url.pathname.includes("/static-assets/") && url.pathname.endsWith("/credentials")) {
    staticGrantRequests++;
    response.end(
      JSON.stringify(
        fixtureRead("http://127.0.0.1:" + platform.address().port + "/index.html").storage,
      ),
    );
    return;
  }
  if (url.pathname === "/index.html" || url.pathname === "/about.html") {
    staticObjectRequests++;
    response.setHeader("content-type", "text/html; charset=utf-8");
    response.setHeader("content-length", staticBody.length);
    response.setHeader("x-amz-meta-krun-sha256", sha(staticBody));
    response.end(staticBody);
    return;
  }
  if (url.pathname === "/archive") {
    response.end(archive);
    return;
  }
  if (url.pathname === "/config/head") {
    serveConfigFixture(response, configHead());
    return;
  }
  if (url.pathname === "/config/resolve") {
    const host = request.headers["x-krun-host"];
    serveConfigFixture(
      response,
      configBundle(
        {
          host,
          worker_id: descriptor.worker_id,
          environment: descriptor.environment,
          enabled: true,
          version: descriptor.id,
        },
        { [descriptor.id]: descriptor },
      ),
    );
    return;
  }
  if (url.pathname.endsWith("/assets")) {
    response.end(JSON.stringify({ config: null, files: [] }));
    return;
  }
  if (url.pathname.endsWith("/credentials")) {
    grantRequests++;
    response.end(JSON.stringify(grant));
    return;
  }
  if (url.pathname.includes("/artifacts/")) {
    response.end(
      JSON.stringify({
        ...fixtureRead("http://127.0.0.1:" + platform.address().port + "/archive"),
        size: archive.length,
        archive_sha256: sha(archive),
      }),
    );
    return;
  }
  response.writeHead(404);
  response.end("{}");
});
let resourceStream = null;
if (supervisor) {
  const { resourceStreamFixture } = await import("./resource-stream-fixture.mjs");
  resourceStream = resourceStreamFixture(
    platform,
    descriptor,
    () => servingAcknowledgements++,
    async (identity) => {
      // Verify the real supervisor before welcome/config bootstrap or readiness.
      const url = `http://127.0.0.1:${managementPort}/config-session`;
      let denied;
      for (let i = 0; i < 100; i++) {
        try {
          denied = await fetch(url, { headers: { authorization: "Bearer test" } });
          break;
        } catch {
          await new Promise((resolve) => setTimeout(resolve, 20));
        }
      }
      assert.equal(denied?.status, 403, "pool runtime token must not expose session proof");
      const missingProof = await fetch(url, {
        headers: { authorization: "Bearer test-management" },
      });
      assert.equal(
        missingProof.status,
        403,
        "management token alone must not expose session proof",
      );
      const response = await fetch(url, {
        headers: {
          authorization: "Bearer test-management",
          "x-krun-session-proof": identity.session_proof,
        },
      });
      assert.equal(response.status, 200);
      assert.deepEqual(await response.json(), { pod_uid: identity.pod_uid, pool: identity.pool });
    },
    access?.policy,
  );
}
const platformPort = await listen(platform);
const port = await freePort();
const moduleNames = [
  "entry.js",
  "assets.js",
  "site-bar.js",
  "service.js",
  "otlp.js",
  "manifest.js",
  "cache.js",
  ...["binding", "metadata", "xml", "signature", "signer"].map((name) => "storage/" + name + ".js"),
];
const modules = moduleNames
  .map(
    (name) =>
      `(name=${JSON.stringify(name)},esModule=embed ${JSON.stringify(path.join(root, name))})`,
  )
  .join(",");
const sources = ["binding", "metadata", "xml"]
  .map(
    (name) =>
      `(name="R2_${name.toUpperCase()}_SOURCE",text=embed ${JSON.stringify(path.join(root, "storage", name + ".js"))})`,
  )
  .join(",");
const target = new URL(grant.endpoint);
if (grant.addressing_style === "virtual") {
  target.hostname = grant.bucket + "." + target.hostname;
}
const objectOptions =
  '(injectRequestHeaders=[(name="Host",value=' + JSON.stringify(target.host) + ")])";
const address =
  target.hostname + ":" + (target.port || (target.protocol === "https:" ? "443" : "80"));
const protocol =
  target.protocol === "https:"
    ? "https=(options=" +
      objectOptions +
      ",certificateHost=" +
      JSON.stringify(target.hostname) +
      ",tlsOptions=(trustBrowserCas=true))"
    : "http=" + objectOptions;
const objectService =
  '(name="objects",external=(address=' + JSON.stringify(address) + "," + protocol + "))";
const managementPort = await freePort();
const metricsPort = await freePort();
const coordinatorPort = supervisor ? await freePort() : null;
const staticDomains = JSON.stringify(JSON.stringify({ "static.fixture.test": "int" }));
const objectBindings = sharedValidator
  ? '(name="VALIDATOR_ONLY",text="true")'
  : `(name="OBJECT_STORES",text=${JSON.stringify(JSON.stringify({ primary: { binding: "OBJECT_STORE_0" } }))}),(name="OBJECT_STORE_0",service="objects")`;
const privateSocket = sharedValidator
  ? ""
  : `,(name="private",address="127.0.0.1:${port}",http=(forwardedProtoHeader="x-forwarded-proto"),service=(name="entry",entrypoint="Private"))`;
const executionBindings = supervisor
  ? ',(name="POOL_SLOT",text="krun-unassigned-slot"),(name="POOL_COORDINATOR",service="pool-coordinator")'
  : ',(name="POOL_COORDINATOR",service="platform")';
const executionService = supervisor
  ? `(name="pool-coordinator",external=(address="127.0.0.1:${coordinatorPort}",http=())),`
  : "";
const metricsSocket = `,(name="metrics",address="127.0.0.1:${metricsPort}",http=(),service=(name="entry",entrypoint="Metrics"))`;
const config = `using W=import "/workerd/workerd.capnp";
const config :W.Config=(services=[
 (name="entry",worker=(modules=[${modules}],compatibilityDate="2026-09-28",compatibilityFlags=["experimental","enable_ctx_exports","enable_request_signal","request_signal_passthrough"],bindings=[${sources},(name="CACHE_SOURCE",text=embed ${JSON.stringify(path.join(root, "cache.js"))}),
 (name="LOADER",workerLoader=(id="r2-smoke")),(name="PLATFORM",service="platform"),(name="POD_UID",text="uid"),(name="POD_NAME",text="pod"),(name="RUNTIME_POOL",text="${sharedValidator ? "validation" : "default"}"),(name="RUNTIME_TOKEN",text="${sharedValidator ? "validator-only-token" : "test"}"),(name="MANAGEMENT_TOKEN",text="test-management"),
 ${objectBindings},(name="STATIC_DOMAINS",text=${staticDomains})${executionBindings}],globalOutbound="network")),
 (name="platform",external=(address="127.0.0.1:${platformPort}",http=())),
 ${sharedValidator ? "" : objectService + ","}
 ${executionService}
 (name="network",network=(allow=["127.0.0.1/32"]))],
 sockets=[(name="management",address="127.0.0.1:${managementPort}",http=(),service=(name="entry",entrypoint="Management"))${privateSocket}${metricsSocket}]);`;
// Use JSON escaping for the nested text binding instead of Cap'n Proto escapes.
const configPath = path.join(directory, "runtime.capnp");
let renderedConfig = config;
if (supervisor) {
  const tokenFile = path.join(directory, "runtime-token");
  const podFile = path.join(directory, "pod-uid");
  writeFileSync(tokenFile, "test", { mode: 0o600 });
  writeFileSync(podFile, "uid", { mode: 0o600 });
  renderedConfig =
    "# krun-config-agent " +
    JSON.stringify({
      control_url: `http://127.0.0.1:${platformPort}/api/internal/workers/config/watch`,
      pool: "default",
      token_file: tokenFile,
      pod_file: podFile,
      static_hosts: ["static.fixture.test"],
      limits: {
        frame_bytes: 262144,
        resource_bytes: 4194304,
        pod_cache_bytes: 67108864,
        pod_cache_entries: 65536,
        pod_cold_concurrency: 4,
      },
    }) +
    "\n" +
    config;
}
writeFileSync(configPath, renderedConfig);
const workerd = process.env.KRUN_TEST_WORKERD || path.join(root, "node_modules/.bin/workerd");
const managementTokenFile = path.join(directory, "management");
writeFileSync(managementTokenFile, "test-management", { mode: 0o600 });
const child = spawn(
  supervisor || workerd,
  supervisor
    ? ["--serving", workerd, configPath]
    : ["serve", configPath, "-I", "/", "--experimental"],
  {
    stdio: ["ignore", "pipe", "pipe"],
    env: supervisor
      ? {
          ...process.env,
          POOL_BIND_ADDRESS: "127.0.0.1",
          POOL_PORT: String(port),
          POOL_MANAGEMENT_PORT: String(managementPort),
          POOL_METRICS_PORT: String(metricsPort),
          POOL_COORDINATOR_PORT: String(coordinatorPort),
          POOL_MANAGEMENT_TOKEN_FILE: managementTokenFile,
          // Keep the cache checks on one slot despite short CPU spikes on shared runners.
          POOL_CPU_HIGH_MCPU: "5000",
          POOL_STREAMS_ENABLED: "1",
          POOL_STREAM_SLOT_LIMIT: "1",
          POOL_STREAM_POD_LIMIT: "1",
          POOL_STREAM_INGRESS_LIMIT: "1",
          POOL_CPU_RESERVE_MCPU: "100",
          POOL_MEMORY_RESERVE_MIB: "64",
        }
      : process.env,
  },
);
let output = "";
child.stdout.on("data", (chunk) => (output += chunk));
child.stderr.on("data", (chunk) => (output += chunk));
const terminate = () => {
  child.kill("SIGTERM");
  process.exit(143);
};
process.once("SIGTERM", terminate);
const requestWorker = async (pathname, options = {}) => {
  // Undici may replace Host with the URL host. Use a real HTTP request so
  // the same private ingress and route resolution as the runtime smoke run.
  const input = new Request("http://fixture.test" + pathname, options);
  const bytes = input.body ? Buffer.from(await input.arrayBuffer()) : null;
  return new Promise((resolve, reject) => {
    const headers = Object.fromEntries(input.headers);
    headers.host = input.headers.get("host") || "fixture.test";
    if (bytes) {
      headers["content-length"] = bytes.length;
    }
    const outgoing = http.request(
      {
        hostname: "127.0.0.1",
        port,
        method: input.method,
        path: pathname,
        headers,
      },
      (response) => {
        const chunks = [];
        response.on("data", (chunk) => chunks.push(chunk));
        response.on("error", reject);
        response.on("end", () =>
          resolve(
            new Response(
              [204, 304].includes(response.statusCode) || input.method === "HEAD"
                ? null
                : Buffer.concat(chunks),
              { status: response.statusCode, headers: response.headers },
            ),
          ),
        );
      },
    );
    outgoing.on("error", reject);
    outgoing.setTimeout(15000, () =>
      outgoing.destroy(new Error("upstream HTTP scenario timed out")),
    );
    outgoing.end(bytes);
  });
};
try {
  // A serving smoke starts four workerd processes and authenticates the
  // resource stream. Allow for emulation on non-x86 development machines.
  const startupDeadline = Date.now() + (supervisor ? 30000 : 3000);
  while (Date.now() < startupDeadline) {
    if (child.exitCode !== null) {
      throw new Error("workerd exited: " + output);
    }
    try {
      const probeURL =
        sharedValidator || supervisor
          ? `http://127.0.0.1:${managementPort}/ready`
          : "http://127.0.0.1:" + port + "/";
      const response = await fetch(probeURL, {
        headers: { host: "unknown.test" },
      });
      await response.body?.cancel();
      if (!supervisor || response.ok) {
        break;
      }
    } catch {
      // Allow the test listener and all execution processes to start.
    }
    await new Promise((resolve) => setTimeout(resolve, 30));
  }
  if (supervisor) {
    const response = await fetch(`http://127.0.0.1:${managementPort}/ready`);
    assert.equal(response.status, 200, output);
    assert.equal((await response.json()).config_epoch, fixtureConfigEpoch);
  }
  if (sharedValidator) {
    const readyResponse = await fetch(`http://127.0.0.1:${managementPort}/ready`);
    assert.equal(readyResponse.status, 200, output);
    const ready = await readyResponse.json();
    assert.equal(ready.pool, "validation");
    assert.equal(ready.role, "validator");
    assert.equal(ready.validation_protocol, 1);
    const validateShared = async (marker, service, options = {}) => {
      const candidate = {
        ...descriptor,
        id: options.id ?? "version-" + marker,
        worker_id: service,
        archive_sha256: sha(archive),
        secret_digest: "digest-" + marker,
        variables: {
          MARKER: marker,
          SECRET_BINDING: "SECRET_" + marker,
          OTHER_BINDING: marker === "a" ? "SECRET_b" : "SECRET_a",
          FAIL: options.fail ?? false,
        },
      };
      const response = await fetch(`http://127.0.0.1:${managementPort}/validate`, {
        method: "POST",
        headers: { authorization: "Bearer test-management", "content-type": "application/json" },
        body: JSON.stringify({
          version: candidate,
          artifact: {
            ...fixtureRead(`http://127.0.0.1:${platformPort}/archive`),
            size: archive.length,
            archive_sha256: sha(archive),
          },
          secrets: {
            version_id: candidate.id,
            secret_digest: candidate.secret_digest,
            values: { ["SECRET_" + marker]: marker + "-secret" },
          },
        }),
      });
      const result = await response.json();
      assert.equal(response.status, options.fail ? 503 : 200, JSON.stringify(result) + output);
      if (!options.fail) {
        assert.equal(result.version_id, candidate.id);
        assert.equal(result.archive_sha256, candidate.archive_sha256);
        assert.equal(result.pod_uid, "uid");
      }
    };
    // Same cache key and interleaved RPCs on one dedicated validator. Include
    // different services and different versions of the same service. Source-pool
    // selection and authorization are checked by the controller HTTP tests.
    for (let round = 0; round < 3; round++) {
      await Promise.all([
        validateShared("a", "service-a"),
        validateShared("b", "service-b"),
        validateShared("a-next", "service-a"),
        validateShared("bad", "service-b", { fail: true }),
      ]);
    }
    await validateShared("a", "service-a");
    await validateShared("b", "service-b");
    assert.equal(secretRequests, 0, "shared validator read source-pool secrets");
    assert.equal(grantRequests, 0, "shared validator requested object credentials");
    assert.equal(servingRequests, 0, "shared validator followed serving config or acknowledged it");
    assert.equal(objects.size, 0, "shared validator changed objects");
    console.log(
      "Shared validator: concurrent services/versions, secrets/cache isolation and candidate failure passed",
    );
  } else if (access) {
    await access.run(requestWorker, resourceStream.updateAccess, benchmark);
  } else if (project) {
    await runProject(project, requestWorker);
    console.log(project.name + " upstream HTTP scenarios completed");
  } else {
    if (process.argv.includes("--direct-fixture")) {
      const response = await requestWorker("/direct-fixture");
      assert.equal(response.status, 200, "console upload was not readable by the R2 binding");
      assert.deepEqual(await response.json(), {
        text: "console direct upload: 中文",
        custom: { source: "console" },
        type: "text/plain",
      });
    }
    const staticPath = "/org/worker/" + "a".repeat(64) + "/";
    const staticOptions = { headers: { host: "static.fixture.test" } };
    const firstStatic = await requestWorker(staticPath + "index.html", staticOptions);
    assert.equal(firstStatic.status, 200, output);
    assert.equal(await firstStatic.text(), staticBody.toString());
    const secondStatic = await requestWorker(staticPath + "about.html", staticOptions);
    assert.equal(secondStatic.status, 200, output);
    assert.equal(await secondStatic.text(), staticBody.toString());
    const cachedStatic = await requestWorker(staticPath + "index.html", staticOptions);
    assert.equal(cachedStatic.status, 200, output);
    assert.equal(staticGrantRequests, 1, "static files did not reuse the directory grant");
    assert.equal(staticObjectRequests, 2, "static file cache did not survive requests");
    // Validate on an already-serving Pod with a cached storage grant. Candidate
    // bindings and loader state must remain separate from the serving instance.
    await requestWorker("/cache-fixture", { method: "POST" });
    const beforeValidation = await (await requestWorker("/validation-state")).json();
    assert.deepEqual(
      beforeValidation,
      {
        validationTouched: false,
        secret: null,
        cached: "0123456789",
      },
      output,
    );
    const prime = await requestWorker("/validation-storage-prime");
    assert.equal(prime.status, 200, await prime.text());
    const grantsBefore = grantRequests;
    assert.ok(grantsBefore > 0, "serving did not cache storage credentials");
    const readiness = await (await fetch(`http://127.0.0.1:${managementPort}/ready`)).json();
    assert.equal(readiness.validation_protocol, 1);
    assert.equal(readiness.role, "runtime");
    const candidate = { ...descriptor, secret_digest: "candidate-digest" };
    const validateCandidate = (version, secrets) =>
      fetch(`http://127.0.0.1:${managementPort}/validate`, {
        method: "POST",
        headers: { authorization: "Bearer test-management", "content-type": "application/json" },
        body: JSON.stringify({
          version,
          artifact: {
            ...fixtureRead(`http://127.0.0.1:${platformPort}/archive`),
            size: archive.length,
            archive_sha256: sha(archive),
          },
          secrets,
        }),
      });
    const rejected = await validateCandidate(
      { ...candidate, id: "bad-secret" },
      {
        version_id: "different-version",
        secret_digest: candidate.secret_digest,
        values: { TEST_SECRET: "candidate-only" },
      },
    );
    assert.equal(rejected.status, 503, await rejected.text());
    const validation = await validateCandidate(candidate, {
      version_id: candidate.id,
      secret_digest: candidate.secret_digest,
      values: { TEST_SECRET: "candidate-only" },
    });
    assert.equal(validation.status, 200, (await validation.text()) + output);
    assert.equal(grantRequests, grantsBefore, "validation requested storage credentials");
    assert.equal(secretRequests, 0, "validation fetched source-pool secrets with the target token");
    assert.ok(![...objects.keys()].some((key) => key.endsWith("/validation-must-not-write")));
    assert.deepEqual(
      await (await requestWorker("/validation-state")).json(),
      beforeValidation,
      "validation changed serving loader, environment, or cache",
    );

    const bytes = 256 * 1024;
    const result = new Promise((resolve, reject) => {
      const request = http.request(
        {
          hostname: "127.0.0.1",
          port,
          method: "POST",
          path: "/",
          headers: { host: "fixture.test", "content-length": bytes },
        },
        (response) => {
          const chunks = [];
          response.on("data", (chunk) => chunks.push(chunk));
          response.on("end", () =>
            resolve({ status: response.statusCode, text: Buffer.concat(chunks).toString() }),
          );
        },
      );
      request.on("error", reject);
      if (liveGrant) {
        firstStorageData();
      }
      request.write(Buffer.alloc(64 * 1024, 65));
      Promise.race([
        storageStarted,
        new Promise((_, reject) =>
          setTimeout(
            () => reject(new Error("upload was buffered or never reached storage: " + output)),
            5000,
          ),
        ),
      ]).then(
        () => request.end(Buffer.alloc(bytes - 64 * 1024, 65)),
        (error) => {
          request.destroy();
          reject(error);
        },
      );
    });
    const response = await result;
    assert.equal(response.status, 200, response.text + "\n" + output);
    const body = JSON.parse(response.text);
    assert.deepEqual(body, {
      size: bytes,
      versionMatches: true,
      bodyUsed: true,
      textLength: bytes,
      custom: { 中文: "保留大小写" },
      listed: ["hello.txt"],
      conditionalBodyAbsent: true,
      createConflict: true,
      staleWriteConflict: true,
      range: "AAAAAAAA",
      pageKeys: ["page-a", "page-b", "page-c"],
      tamperRejected: true,
      missing: null,
    });
    if (!liveGrant) {
      assert.equal(invalidSignature, false, "signature or fixed Host mismatch");
    }
    assert.equal(grantRequests, 1, "completed grant was not cached across signer RPC calls");
    assert.equal(objects.size, 0, "fixture was not deleted");
    assert.equal((await requestWorker("/cache-fixture", { method: "POST" })).status, 204);
    assert.equal(await (await requestWorker("/cache-fixture")).text(), "0123456789");
    const cachedRange = await requestWorker("/cache-fixture", { headers: { range: "bytes=3-5" } });
    assert.equal(cachedRange.status, 206);
    assert.equal(cachedRange.headers.get("cf-cache-status"), "HIT");
    const multi = await requestWorker("/cache-fixture", { headers: { range: "bytes=0-1,8-9" } });
    assert.equal(multi.status, 206);
    assert.match(await multi.text(), /Content-Range: bytes 8-9\/10\r\n\r\n89/);
    assert.equal(await cachedRange.text(), "345");
    assert.equal(
      (await requestWorker("/cache-fixture", { headers: { "if-none-match": '"cache-v1"' } }))
        .status,
      304,
    );
    assert.equal(
      (await (await requestWorker("/cache-fixture", { method: "DELETE" })).json()).deleted,
      true,
    );
    assert.equal((await requestWorker("/cache-fixture")).status, 404);
    if (liveGrant) {
      const created = await requestWorker("/multipart-abort?action=create");
      assert.equal(created.status, 200);
      const upload = await created.json();
      appendFileSync(
        path.join(path.dirname(liveFile), "multipart.jsonl"),
        JSON.stringify({ key: upload.key, token: upload.uploadId }) + "\n",
        { mode: 0o600 },
      );
      const query = "&uploadId=" + encodeURIComponent(upload.uploadId);
      assert.equal((await requestWorker("/multipart-abort?action=part" + query)).status, 200);
      assert.equal((await requestWorker("/multipart-abort?action=abort" + query)).status, 204);
      assert.equal((await requestWorker("/multipart-abort?action=abort" + query)).status, 204);
      assert.equal((await requestWorker("/multipart-abort?action=part" + query)).status, 400);
    }
    if (!liveGrant) {
      const largeKey = "/test-bucket/" + grant.prefix + "large.bin";
      objects.set(largeKey, {
        bytes: Buffer.alloc(32 * 1024 * 1024, 66),
        etag: '"large"',
        metadata: Buffer.from(
          JSON.stringify({ version: "stream-test", customMetadata: {}, httpMetadata: {} }),
        ).toString("base64"),
      });
      await new Promise((resolve, reject) => {
        const request = http.get(
          { hostname: "127.0.0.1", port, path: "/download", headers: { host: "fixture.test" } },
          (response) => {
            assert.equal(response.statusCode, 200);
            response.once("data", () => {
              response.pause();
              setTimeout(() => {
                try {
                  assert.equal(largeFinished, false, "download was drained despite backpressure");
                  response.socket.resetAndDestroy();
                  resolve();
                } catch (error) {
                  reject(error);
                }
              }, 200);
            });
          },
        );
        request.on("error", reject);
      });
      await Promise.race([
        largeClosed,
        new Promise((_, reject) =>
          setTimeout(() => reject(new Error("download cancellation did not reach storage")), 3000),
        ),
      ]);
      assert.equal(largeFinished, false, "cancelled download was fully drained " + output);
      objects.delete(largeKey);
    }

    if (process.env.KRUN_TEST_EXPECT_MEMORY_METRICS === "1") {
      const samples = await (await fetch(`http://127.0.0.1:${metricsPort}/metrics`)).text();
      const sample = Array.from(
        samples.matchAll(
          /^krun_worker_version_v8_memory_bytes\{organization_id="org-test",worker_id="svc-test",environment="production",version_id="version-r2"(?:,[^}]*)?\} (\d+)$/gm,
        ),
      ).find((match) => Number(match[1]) > 0);
      assert.ok(Number(sample?.[1]) > 0, "expected positive V8 memory from the real Worker");
      console.log(`Worker version V8 memory gauge: ${sample[1]} bytes`);
    }

    if (process.env.KRUN_TEST_EXPECT_CPU_METRICS === "1") {
      let cpuSeconds = 0;
      for (let attempt = 0; attempt < 100 && cpuSeconds <= 0; attempt++) {
        const samples = await (await fetch(`http://127.0.0.1:${metricsPort}/metrics`)).text();
        const sample = Array.from(
          samples.matchAll(
            /^krun_worker_version_cpu_seconds_total\{organization_id="org-test",worker_id="svc-test",environment="production",version_id="version-r2"(?:,[^}]*)?\} ([\d.eE+-]+)$/gm,
          ),
        ).find((match) => Number(match[1]) > 0);
        cpuSeconds = sample ? Number(sample[1]) : 0;
        if (cpuSeconds <= 0) await new Promise((resolve) => setTimeout(resolve, 30));
      }
      assert.ok(cpuSeconds > 0, "expected positive per-version CPU metric from the real Worker");
      console.log(`Worker version CPU metric: ${cpuSeconds} seconds`);
    }

    if (!project && !liveGrant) {
      const socket = new WebSocket(`ws://127.0.0.1:${port}/websocket`);
      try {
        const messages = await new Promise((resolve, reject) => {
          const echoed = [];
          const deadline = setTimeout(() => reject(new Error("WebSocket echo timed out")), 3000);
          socket.addEventListener("open", () => socket.send("first"));
          socket.addEventListener("message", ({ data }) => {
            echoed.push(data);
            if (echoed.length === 1) {
              socket.send("second");
            } else {
              clearTimeout(deadline);
              resolve(echoed);
            }
          });
          socket.addEventListener("error", (event) => {
            clearTimeout(deadline);
            reject(event.error ?? new Error("WebSocket upgrade failed"));
          });
        });
        assert.deepEqual(messages, ["echo:first", "echo:second"]);
        if (supervisor) {
          const overflow = await fetch(`http://127.0.0.1:${port}/websocket`, {
            headers: { Accept: "text/event-stream" },
          });
          assert.equal(overflow.status, 503);
          await overflow.body?.cancel();
          assert.equal((await requestWorker("/validation-state")).status, 200);
          const stats = await (await fetch(`http://127.0.0.1:${metricsPort}/metrics`)).text();
          assert.match(stats, /^krun_execution_stream_ingress_in_flight 1$/m);
          assert.match(stats, /^krun_execution_stream_execution_in_flight 1$/m);
        }
        console.log("WORKERD WEBSOCKET SMOKE PASSED");
      } finally {
        socket.close();
      }
      for (const [method, proto, expectedScheme, expectedTLS] of [
        ["POST", "https", "https:", "TLSv1.3"],
        ["POST", "http", "http:", ""],
      ]) {
        const payload = JSON.stringify({ method });
        const res = await requestWorker("/origin-check?k=1", {
          method,
          headers: {
            origin: `${expectedScheme}//fixture.test`,
            "content-type": "application/json",
            forwarded: "proto=http;host=evil.test",
            "x-forwarded-proto": proto,
          },
          body: payload,
        });
        assert.equal(res.status, 200);
        assert.deepEqual(await res.json(), {
          method,
          url: `${expectedScheme}//fixture.test/origin-check?k=1`,
          protocol: expectedScheme,
          port: "",
          matchesUrl: true,
          forwardedProto: expectedScheme.slice(0, -1),
          forwarded: null,
          tlsVersion: expectedTLS,
          body: payload,
        });
      }
      // Verify workerd native forwardedProtoHeader preserves GET bodies,
      // explicit :80 ports, and raw query encoding without JS Request cloning.
      const rawHTTP = (method, reqPath, headers, body = "") =>
        new Promise((resolve, reject) => {
          const req = http.request(
            { hostname: "127.0.0.1", port, method, path: reqPath, headers },
            (res) => {
              const chunks = [];
              res.on("data", (c) => chunks.push(c));
              res.on("end", () =>
                resolve({
                  status: res.statusCode,
                  body: JSON.parse(Buffer.concat(chunks).toString("utf8")),
                }),
              );
            },
          );
          req.on("error", reject);
          if (body) req.write(body);
          req.end();
        });
      const getWithBody = await rawHTTP(
        "GET",
        "/origin-check?q='abc'",
        {
          host: "fixture.test:80",
          origin: "https://fixture.test:80",
          "x-forwarded-proto": "https",
          forwarded: "proto=http",
          "content-length": "5",
        },
        "hello",
      );
      assert.equal(getWithBody.status, 200);
      assert.deepEqual(getWithBody.body, {
        method: "GET",
        url: "https://fixture.test:80/origin-check?q='abc'",
        protocol: "https:",
        port: "80",
        matchesUrl: true,
        forwardedProto: "https",
        forwarded: null,
        tlsVersion: "TLSv1.3",
        body: "hello",
      });
    }

    console.log(
      "R2 native WorkerLoader, module env, WorkerEntrypoint env, signed fixed Host, direct streaming and credential caching passed",
    );
  }
  if (supervisor) {
    const metrics = await (await fetch(`http://127.0.0.1:${metricsPort}/metrics`)).text();
    assert.equal(metrics.match(/^krun_execution_slot_ready\{[^}]+\} 1$/gm)?.length, 4, metrics);
    assert.match(metrics, /^krun_execution_slot_cold_loads_total\{[^}]+\} [1-9]\d*$/m);
    assert.match(
      metrics,
      /^krun_execution_slot_loaded\{workerd_slot="ordinary-[01]",execution_group="ordinary"\} [1-9]\d*$/m,
    );
    for (let i = 0; i < 60 && servingAcknowledgements === 0; i++) {
      await new Promise((resolve) => setTimeout(resolve, 100));
    }
    assert.ok(servingAcknowledgements > 0, output);
    {
      const probe = await fetch(`http://127.0.0.1:${managementPort}/config-probe`, {
        method: "POST",
        headers: { authorization: "Bearer test-management", "content-type": "application/json" },
        body: JSON.stringify({
          host: "fixture.test",
          path: "/",
          worker_id: descriptor.worker_id,
          environment: descriptor.environment,
          version_id: descriptor.id,
          generation: 1,
        }),
      });
      assert.equal(probe.status, 200, await probe.clone().text());
      assert.equal((await probe.json()).version_id, descriptor.id);
      const readyState = async () => {
        const response = await fetch(`http://127.0.0.1:${managementPort}/ready`);
        assert.equal(response.status, 200, output);
        return response.json();
      };
      assert.equal((await readyState()).config_fresh, true);
      resourceStream.disconnect();
      // Observe a real Rust update before the five-second freshness TTL expires.
      for (let attempt = 0; attempt < 30 && (await readyState()).config_fresh; attempt++) {
        await new Promise((resolve) => setTimeout(resolve, 100));
      }
      assert.equal((await readyState()).config_fresh, false, output);
      assert.equal((await requestWorker("/validation-state", access?.authenticated)).status, 200);
      console.log("RESOURCE AGENT SERVING PROBE AND OFFLINE HOT SERVICE PASSED");
    }
    console.log("SERVING SUPERVISOR SMOKE PASSED");
  }
} catch (error) {
  if (project || supervisor) {
    let safe = output;
    for (const field of ["access_key_id", "secret_access_key", "session_token", "cursor_key"]) {
      if (grant?.[field]) {
        safe = safe.replaceAll(grant[field], "[redacted]");
      }
    }
    console.error(safe);
  }
  throw error;
} finally {
  process.removeListener("SIGTERM", terminate);
  child.kill("SIGTERM");
  await Promise.race([
    new Promise((resolve) => child.once("exit", resolve)),
    new Promise((resolve) =>
      setTimeout(() => {
        child.kill("SIGKILL");
        resolve();
      }, 2000),
    ),
  ]);
  resourceStream?.close();
  platform.closeAllConnections();
  storage.closeAllConnections();
  platform.close();
  storage.close();
  rmSync(directory, { recursive: true, force: true });
}
