import assert from "node:assert/strict";
import { prepareStorageRequest, createCursor } from "../storage/signer.js";
import { encodeMetadata, objectMetadata } from "../storage/metadata.js";
import { createR2Bucket } from "../storage/binding.js";

const grant = {
  endpoint: "https://storage.example.com",
  addressing_style: "virtual",
  bucket: "physical-bucket",
  bucket_id: "logical-bucket",
  region: "us-east-1",
  prefix: "worker-data/org/org-a/buckets/bucket-a/",
  access_key_id: "example-access",
  secret_access_key: "secret-never-serialized",
  session_token: "example-session",
  cursor_key: "example-cursor-secret",
};
const signed = await prepareStorageRequest(grant, "get", "目录/a b+%.txt");
const url = new URL(signed.url);
assert.equal(url.hostname, "physical-bucket.storage.example.com");
assert.ok(url.pathname.startsWith("/" + grant.prefix));
assert.ok(url.pathname.endsWith("/a%20b%2B%25.txt"));
assert.equal(url.searchParams.get("X-Amz-Expires"), "60");
assert.equal(url.searchParams.get("response-content-encoding"), "identity");
assert.ok(!JSON.stringify(signed).includes(grant.secret_access_key));
for (const key of ["../escape", "a/../../escape", "a\\escape", "", "a".repeat(1025)]) {
  await assert.rejects(prepareStorageRequest(grant, "get", key), TypeError);
}
const disguised = await prepareStorageRequest(grant, "get", "https://other.example/key");
assert.equal(new URL(disguised.url).hostname, url.hostname);
await assert.rejects(
  prepareStorageRequest(grant, "get", "key", { endpoint: "https://other.example" }),
  TypeError,
);
await assert.rejects(
  prepareStorageRequest(grant, "put", "key", { sha256: "ignored-checksum" }),
  TypeError,
);
await assert.rejects(
  prepareStorageRequest(grant, "put", "key", { onlyIf: { etagDoesNotMatch: "arbitrary" } }),
  TypeError,
);
const combinedGet = await prepareStorageRequest(grant, "get", "key", {
  onlyIf: { etagMatches: "a", uploadedAfter: new Date("2026-01-01T00:00:00Z") },
});
assert.equal(combinedGet.headers["if-match"], '"a"');
assert.equal(combinedGet.headers["if-modified-since"], "Thu, 01 Jan 2026 00:00:00 GMT");
for (const [field, header] of [
  ["uploadedBefore", "if-unmodified-since"],
  ["uploadedAfter", "if-modified-since"],
]) {
  const date = new Date("2026-01-01T00:00:00.999Z");
  const read = await prepareStorageRequest(grant, "get", "key", {
    onlyIf: { [field]: date, etagMatches: "a" },
  });
  assert.equal(read.headers[header], "Thu, 01 Jan 2026 00:00:00 GMT");
  assert.equal(read.headers["if-match"], '"a"');
  for (const invalid of [new Date(NaN), null]) {
    await assert.rejects(
      prepareStorageRequest(grant, "get", "key", { onlyIf: { [field]: invalid } }),
      /Invalid date condition/,
    );
  }
  await assert.rejects(
    prepareStorageRequest(grant, "put", "key", { onlyIf: { [field]: date } }),
    /Date conditions on writes/,
  );
}
await assert.rejects(
  prepareStorageRequest(grant, "put", "key", {
    onlyIf: { etagMatches: "a", etagDoesNotMatch: "*" },
  }),
  TypeError,
);
const startAfterList = await prepareStorageRequest(grant, "list", "", {
  prefix: "folder/",
  startAfter: "folder/item-1",
});
assert.equal(
  new URL(startAfterList.url).searchParams.get("start-after"),
  grant.prefix + "folder/item-1",
);
await assert.rejects(
  prepareStorageRequest(grant, "list", "", {
    prefix: "folder/",
    startAfter: "folder/item-1",
    cursor: "some-cursor",
  }),
  TypeError,
);
const conditional = await prepareStorageRequest(grant, "put", "key", {
  onlyIf: { etagDoesNotMatch: "*" },
});
assert.equal(conditional.headers["if-none-match"], "*");
assert.match(conditional.version, /^[0-9a-f]{32}$/);

let attemptedWrites = 0;
const guarded = createR2Bucket(
  { sign: (op, key, opts) => prepareStorageRequest(grant, op, key, opts) },
  {
    fetch() {
      attemptedWrites++;
      return new Response(null, { status: 412 });
    },
  },
);
for (const onlyIf of [
  { etagDoesNotMatch: "specific" },
  { uploadedBefore: new Date(0) },
  { uploadedAfter: new Date(0) },
  { etagMatches: "specific", uploadedAfter: new Date(0) },
  new Headers({ "if-none-match": '"specific"' }),
  new Headers({ "if-modified-since": "Wed, 04 Nov 2026 01:00:00 GMT" }),
]) {
  await assert.rejects(guarded.put("key", "body", { onlyIf }), TypeError);
}
assert.equal(attemptedWrites, 0);
for (const onlyIf of [{ etagMatches: "specific" }, { etagDoesNotMatch: "*" }]) {
  assert.equal(await guarded.put("key", "body", { onlyIf }), null);
}
assert.equal(attemptedWrites, 2);

const options = { prefix: "folder/", delimiter: "/", include: ["customMetadata"] };
const flatList = await prepareStorageRequest(grant, "list", "", { delimiter: "" });
assert.equal(new URL(flatList.url).searchParams.has("delimiter"), false);
const colonList = await prepareStorageRequest(grant, "list", "", { delimiter: ":" });
assert.equal(new URL(colonList.url).searchParams.get("delimiter"), ":");
await assert.rejects(prepareStorageRequest(grant, "list", "", { delimiter: "a\nb" }), TypeError);
const cursor = await createCursor(grant, "opaque+/=upstream-token", options);
const page = await prepareStorageRequest(grant, "list", "", { ...options, cursor });
const pageURL = new URL(page.url);
assert.equal(pageURL.searchParams.get("continuation-token"), "opaque+/=upstream-token");
assert.equal(pageURL.searchParams.get("prefix"), grant.prefix + options.prefix);
const continued = await prepareStorageRequest(grant, "list", "", {
  ...options,
  cursor,
  startAfter: "folder/item-1",
});
assert.equal(new URL(continued.url).searchParams.has("start-after"), false);
assert.equal(
  new URL(continued.url).searchParams.get("continuation-token"),
  "opaque+/=upstream-token",
);
const [payload, signature] = cursor.split(".");
// Changing the final Base64URL character can change only unused padding bits.
const tampered = payload + "." + (signature[0] === "A" ? "B" : "A") + signature.slice(1);
await assert.rejects(
  prepareStorageRequest(grant, "list", "", { ...options, cursor: tampered }),
  TypeError,
);
await assert.rejects(
  prepareStorageRequest({ ...grant, bucket_id: "another-bucket" }, "list", "", {
    ...options,
    cursor,
  }),
  TypeError,
);
await assert.rejects(
  prepareStorageRequest(grant, "list", "", { ...options, prefix: "other/", cursor }),
  TypeError,
);

const expiry = new Date("2030-01-01T00:00:00.123Z");
const metadata = encodeMetadata("version-test", {
  customMetadata: { MixedCase: "保留" },
  httpMetadata: { cacheExpiry: expiry, contentType: "text/plain" },
});
const headers = {
  ...metadata,
  "content-length": "0",
  "last-modified": "Wed, 04 Nov 2026 01:00:00 GMT",
  etag: '"opaque-etag"',
};
// LIST reads richer timestamps without an extra storage request. If the
// object changed between LIST and HEAD, return the confirmed HEAD metadata.
const precise = "2026-11-04T01:00:00.321Z";
const wholeSecond = "2026-11-04T01:00:00.000Z";
for (const [modified, tag, size, expected] of [
  [precise, "opaque-etag", "0", precise],
  [wholeSecond, "opaque-etag", "0", wholeSecond],
  [precise, "previous-etag", "0", wholeSecond],
  [precise, "opaque-etag", "1", wholeSecond],
  ["2026-11-04T00:59:59.999Z", "opaque-etag", "0", wholeSecond],
  ["invalid", "opaque-etag", "0", wholeSecond],
]) {
  const methods = [];
  const bucket = createR2Bucket(
    { sign: (op, key, opts) => prepareStorageRequest(grant, op, key, opts) },
    {
      fetch: (url, init) => {
        methods.push(init.method);
        if (init.method === "HEAD") {
          return new Response(null, { headers });
        }
        return new Response(
          "<ListBucketResult><Contents><Key>" +
            grant.prefix +
            "item</Key>" +
            "<LastModified>" +
            modified +
            "</LastModified>" +
            "<ETag>&quot;" +
            tag +
            "&quot;</ETag><Size>" +
            size +
            "</Size>" +
            "</Contents></ListBucketResult>",
        );
      },
    },
  );
  const result = await bucket.list();
  assert.equal(result.objects[0].uploaded.toISOString(), expected);
  assert.deepEqual(methods, ["GET", "HEAD"]);
}

const object = objectMetadata("empty", new Response(new Uint8Array(), { headers }), true);
assert.equal(object.size, 0);
assert.equal(object.version, "version-test");
assert.equal(object.httpMetadata.cacheExpiry.valueOf(), expiry.valueOf());
assert.deepEqual(object.customMetadata, { MixedCase: "保留" });
assert.deepEqual(object.checksums.toJSON(), {});
assert.equal(object.bodyUsed, false);
assert.equal((await object.arrayBuffer()).byteLength, 0);
assert.equal(object.bodyUsed, true);
const outputHeaders = new Headers();
object.writeHttpMetadata(outputHeaders);
assert.equal(outputHeaders.get("expires"), expiry.toUTCString());
for (const missing of ["last-modified", "content-length"]) {
  const invalid = new Headers(headers);
  invalid.delete(missing);
  assert.throws(() => objectMetadata("bad", new Response(null, { headers: invalid })), /metadata/);
}
// Native S3 object without x-amz-meta-krun-v1 falls back gracefully.
const nativeHeaders = new Headers({
  "content-length": "5",
  "last-modified": "Wed, 04 Nov 2026 01:00:00 GMT",
  etag: '"native-etag"',
  "content-type": "application/json",
  "x-amz-meta-author": "alice",
});
const nativeObj = objectMetadata(
  "native.json",
  new Response("hello", { headers: nativeHeaders }),
  true,
);
assert.equal(nativeObj.version, "native-etag");
assert.equal(nativeObj.httpMetadata.contentType, "application/json");
assert.deepEqual(nativeObj.customMetadata, { author: "alice" });
// Malformed krun envelope still fails.
const badEnvelope = new Headers(headers);
badEnvelope.set("x-amz-meta-krun-v1", "not-valid-base64!!!");
assert.throws(
  () => objectMetadata("bad-env", new Response(null, { headers: badEnvelope })),
  /metadata/,
);
assert.throws(
  () => encodeMetadata("version", { customMetadata: { huge: "x".repeat(4096) } }),
  TypeError,
);
const weakConditional = await prepareStorageRequest(grant, "get", "key", {
  onlyIf: new Headers({ "if-none-match": 'W/"opaque-etag"' }),
});
assert.equal(weakConditional.headers["if-none-match"], 'W/"opaque-etag"');

const noRangeHeaders = createR2Bucket(
  { sign: (operation, key, opts) => prepareStorageRequest(grant, operation, key, opts) },
  {
    fetch: (target, init) => {
      assert.equal(init.headers?.range, undefined);
      return new Response("hello", {
        status: 200,
        headers: {
          ...metadata,
          "content-length": "5",
          "last-modified": "Wed, 04 Nov 2026 01:00:00 GMT",
          etag: '"opaque-etag"',
        },
      });
    },
  },
);
const plainGet = await noRangeHeaders.get("key", {
  range: new Headers(),
  onlyIf: new Headers(),
});
assert.deepEqual(plainGet.range, { offset: 0, length: 5 });
assert.equal(await plainGet.text(), "hello");
assert.equal(plainGet.uploaded.getTime(), Date.parse("Wed, 04 Nov 2026 01:00:00 GMT"));

const notModified = createR2Bucket(
  { sign: (operation, key, opts) => prepareStorageRequest(grant, operation, key, opts) },
  {
    fetch: (target, init) => {
      if (init.method === "GET") {
        if (init.headers["if-modified-since"]) {
          assert.equal(init.headers["if-modified-since"], "Wed, 04 Nov 2026 01:00:00 GMT");
        } else {
          assert.equal(init.headers["if-none-match"], 'W/"opaque-etag"');
        }
        return new Response(null, { status: 304 });
      }
      return new Response(null, {
        status: 200,
        headers: {
          ...metadata,
          "content-length": "5",
          "last-modified": "Wed, 04 Nov 2026 01:00:00 GMT",
          etag: '"opaque-etag"',
        },
      });
    },
  },
);
for (const onlyIf of [
  new Headers({ "if-none-match": 'W/"opaque-etag"' }),
  { uploadedAfter: new Date("2026-11-04T01:00:00.123Z") },
]) {
  const conditionalMiss = await notModified.get("key", { onlyIf });
  assert.equal(conditionalMiss.etag, "opaque-etag");
  assert.equal(conditionalMiss.body, undefined);
}

const forbidden = createR2Bucket(
  { sign: () => prepareStorageRequest(grant, "get", "key") },
  { fetch: () => new Response("AccessDenied", { status: 403 }) },
);
await assert.rejects(forbidden.get("key"), /403/);

let deletes = 0;
const bulk = createR2Bucket(
  { sign: (operation, key) => prepareStorageRequest(grant, operation, key) },
  {
    fetch: () => {
      deletes++;
      return new Response(null, { status: 204 });
    },
  },
);
const keys = Array.from({ length: 1001 }, (_, i) => "key-" + i);
await assert.rejects(bulk.delete(keys), {
  name: "TypeError",
  message: "At most 1000 keys may be deleted",
});
assert.equal(deletes, 0);
await assert.rejects(bulk.delete(["valid", "汉".repeat(342)]), /delete: .*10020/);
assert.equal(deletes, 0);
await bulk.delete(keys.slice(1));
assert.equal(deletes, 1000);

let storedEnvelopeHeaders = null;
const checksumBucket = createR2Bucket(
  { sign: (operation, key, opts) => prepareStorageRequest(grant, operation, key, opts) },
  {
    fetch: (target, init) => {
      if (init.method === "PUT") {
        storedEnvelopeHeaders = init.headers;
        return new Response(null, { status: 200 });
      }
      return new Response(null, {
        status: 200,
        headers: {
          "x-amz-meta-krun-v1": storedEnvelopeHeaders["x-amz-meta-krun-v1"],
          "content-length": "5",
          "last-modified": "Wed, 04 Nov 2026 01:00:00 GMT",
          etag: '"checksum-etag"',
        },
      });
    },
  },
);
const helloMD5 = "5d41402abc4b2a76b9719d911017c592";
const helloSHA256 = "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824";
const putResult = await checksumBucket.put("hello.txt", "hello", {
  md5: helloMD5,
  sha256: helloSHA256,
});
assert.equal(putResult.checksums.toJSON().md5, helloMD5);
assert.equal(putResult.checksums.toJSON().sha256, helloSHA256);
assert.ok(putResult.checksums.md5 instanceof ArrayBuffer);
assert.equal(putResult.checksums.md5.byteLength, 16);
assert.ok(putResult.checksums.sha256 instanceof ArrayBuffer);
assert.equal(putResult.checksums.sha256.byteLength, 32);
await assert.rejects(
  checksumBucket.put("hello.txt", "hello", { md5: "0".repeat(32) }),
  /MD5 checksum .*10037/s,
);
await assert.rejects(
  checksumBucket.put("hello.txt", "hello", { sha256: "0".repeat(64) }),
  /SHA-256 checksum .*10037/s,
);
await assert.rejects(
  checksumBucket.put(
    "stream.txt",
    new ReadableStream({
      start(c) {
        c.close();
      },
    }),
    { md5: helloMD5 },
  ),
  TypeError,
);
console.log(
  "R2 scope, metadata, cursor authentication, conditions, startAfter, checksums and authorization errors passed",
);
