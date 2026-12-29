import { objectMetadata, httpFields, checksumHexLengths } from "./metadata.js";
import { smallXML, xmlBlocks, xmlTag } from "./xml.js";

const checksumAlgorithms = {
  sha1: "SHA-1",
  sha256: "SHA-256",
  sha384: "SHA-384",
  sha512: "SHA-512",
};

const md5Shifts = [
  7, 12, 17, 22, 7, 12, 17, 22, 7, 12, 17, 22, 7, 12, 17, 22, 5, 9, 14, 20, 5, 9, 14, 20, 5, 9, 14,
  20, 5, 9, 14, 20, 4, 11, 16, 23, 4, 11, 16, 23, 4, 11, 16, 23, 4, 11, 16, 23, 6, 10, 15, 21, 6,
  10, 15, 21, 6, 10, 15, 21, 6, 10, 15, 21,
];
const md5Table = Array.from({ length: 64 }, (_, i) =>
  Math.floor(Math.abs(Math.sin(i + 1)) * 2 ** 32),
);

function md5Hex(input) {
  const bitLen = input.length * 8;
  const padLen = (56 - ((input.length + 1) % 64) + 64) % 64;
  const buf = new Uint8Array(input.length + 1 + padLen + 8);
  buf.set(input);
  buf[input.length] = 0x80;
  const view = new DataView(buf.buffer);
  view.setUint32(buf.length - 8, bitLen >>> 0, true);
  view.setUint32(buf.length - 4, Math.floor(bitLen / 2 ** 32) >>> 0, true);
  let a0 = 0x67452301;
  let b0 = 0xefcdab89;
  let c0 = 0x98badcfe;
  let d0 = 0x10325476;
  for (let offset = 0; offset < buf.length; offset += 64) {
    let a = a0;
    let b = b0;
    let c = c0;
    let d = d0;
    for (let i = 0; i < 64; i++) {
      let f;
      let g;
      if (i < 16) {
        f = (b & c) | (~b & d);
        g = i;
      } else if (i < 32) {
        f = (d & b) | (~d & c);
        g = (5 * i + 1) % 16;
      } else if (i < 48) {
        f = b ^ c ^ d;
        g = (3 * i + 5) % 16;
      } else {
        f = c ^ (b | ~d);
        g = (7 * i) % 16;
      }
      const word = view.getUint32(offset + g * 4, true);
      const sum = (a + f + md5Table[i] + word) >>> 0;
      a = d;
      d = c;
      c = b;
      const s = md5Shifts[i];
      b = (b + (((sum << s) | (sum >>> (32 - s))) >>> 0)) >>> 0;
    }
    a0 = (a0 + a) >>> 0;
    b0 = (b0 + b) >>> 0;
    c0 = (c0 + c) >>> 0;
    d0 = (d0 + d) >>> 0;
  }
  const out = new Uint8Array(16);
  const outView = new DataView(out.buffer);
  outView.setUint32(0, a0, true);
  outView.setUint32(4, b0, true);
  outView.setUint32(8, c0, true);
  outView.setUint32(12, d0, true);
  return bytesToHex(out);
}

function bytesToHex(bytes) {
  return Array.from(bytes, (b) => b.toString(16).padStart(2, "0")).join("");
}

function normalizeChecksumInput(name, value) {
  const expectedLen = checksumHexLengths[name];
  if (typeof value === "string") {
    const lower = value.toLowerCase();
    if (lower.length !== expectedLen || !/^[0-9a-f]+$/.test(lower)) {
      throw new TypeError("Invalid " + name + " checksum");
    }
    return lower;
  }
  if (value instanceof ArrayBuffer) {
    const hex = bytesToHex(new Uint8Array(value));
    if (hex.length !== expectedLen) {
      throw new TypeError("Invalid " + name + " checksum length");
    }
    return hex;
  }
  if (ArrayBuffer.isView(value)) {
    const hex = bytesToHex(new Uint8Array(value.buffer, value.byteOffset, value.byteLength));
    if (hex.length !== expectedLen) {
      throw new TypeError("Invalid " + name + " checksum length");
    }
    return hex;
  }
  throw new TypeError("Invalid " + name + " checksum");
}

async function bytesForPutValue(value) {
  if (value === null) {
    return new Uint8Array(0);
  }
  if (typeof value === "string") {
    return new TextEncoder().encode(value);
  }
  if (value instanceof ArrayBuffer) {
    return new Uint8Array(value);
  }
  if (ArrayBuffer.isView(value)) {
    return new Uint8Array(value.buffer, value.byteOffset, value.byteLength);
  }
  if (value instanceof Blob) {
    return new Uint8Array(await value.arrayBuffer());
  }
  return null;
}

function checksumError(name, provided, actual) {
  return new Error(
    [
      "put: The " + name + " checksum you specified did not match what we received.",
      "You provided a " + name + " checksum with value: " + provided,
      "Actual " + name + " was: " + actual + " (10037)",
    ].join("\n"),
  );
}

function checkKeyLength(method, key) {
  if (
    typeof key === "string" &&
    (key.length > 1024 || new TextEncoder().encode(key).length > 1024)
  ) {
    throw new TypeError(method + ": The specified object name is not valid. (10020)");
  }
}

// LIST may carry fractional seconds that an HTTP Last-Modified cannot.
// Use that precision only when the subsequent HEAD still agrees with the row.
function listedUploadTime(block, object) {
  const modified = xmlTag(block, "LastModified");
  const listed = Date.parse(modified);
  if (
    /^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d+Z$/.test(modified) &&
    Math.floor(listed / 1000) * 1000 === object.uploaded.getTime() &&
    xmlTag(block, "ETag") === object.httpEtag &&
    xmlTag(block, "Size") === String(object.size)
  ) {
    return new Date(listed);
  }
  return object.uploaded;
}

function missingUpload() {
  return new Error("uploadPart: The specified multipart upload does not exist. (10024)");
}

function rangeError() {
  return new Error("get: The requested range is not satisfiable (10039)");
}

async function computePutChecksums(value, options) {
  const requested = {};
  const cleaned = { ...options };
  for (const name of Object.keys(checksumHexLengths)) {
    if (cleaned[name] !== undefined) {
      requested[name] = normalizeChecksumInput(name, cleaned[name]);
    }
    delete cleaned[name];
  }
  const hasRequested = Object.keys(requested).length > 0;
  if (value instanceof ReadableStream) {
    if (hasRequested) {
      throw new TypeError("Checksum options on ReadableStream writes are not supported");
    }
    return cleaned;
  }
  const bytes = await bytesForPutValue(value);
  if (!bytes) {
    return cleaned;
  }
  const computed = { md5: md5Hex(bytes) };
  if (requested.md5 !== undefined && requested.md5 !== computed.md5) {
    throw checksumError("MD5", requested.md5, computed.md5);
  }
  for (const [name, expected] of Object.entries(requested)) {
    if (name === "md5") {
      continue;
    }
    const digest = await crypto.subtle.digest(checksumAlgorithms[name], bytes);
    const actual = bytesToHex(new Uint8Array(digest));
    if (actual !== expected) {
      throw checksumError(checksumAlgorithms[name], expected, actual);
    }
    computed[name] = actual;
  }
  cleaned.checksums = computed;
  return cleaned;
}

// Fetcher bindings work before the RPC compatibility date as well. Only
// bounded signing metadata crosses this local control call, never object bytes.
export function createStorageSigner(capability) {
  async function call(action, args) {
    const response = await capability.fetch("http://storage-signer/" + action, {
      method: "POST",
      headers: { "content-type": "application/json" },
      body: JSON.stringify(args),
      signal: AbortSignal.timeout(30000),
    });
    const result = await response.json();
    if (!response.ok) {
      if (result.type === "TypeError") {
        const error = new TypeError(result.error);
        if (result.code === "INVALID_UPLOAD") {
          error.code = result.code;
        }
        throw error;
      }
      throw new Error(result.error || "Storage signer unavailable");
    }
    return result;
  }
  return {
    sign: (operation, key, options) => call("sign", { operation, key, options }),
    cursor: (token, options) => call("cursor", { token, options }),
    multipartToken: (key, uploadId, version) => call("multipart-token", { key, uploadId, version }),
  };
}

export function createR2Bucket(signer, transport, profile = {}) {
  function normalize(options) {
    const out = { ...options };
    if (out.httpMetadata instanceof Headers) {
      out.httpMetadata = Object.fromEntries(
        Object.entries(httpFields)
          .filter(([, header]) => out.httpMetadata.has(header))
          .map(([name, header]) => [name, out.httpMetadata.get(header)]),
      );
    }
    if (out.onlyIf instanceof Headers) {
      const mapping = {
        "if-match": "etagMatches",
        "if-none-match": "etagDoesNotMatch",
        "if-modified-since": "uploadedAfter",
        "if-unmodified-since": "uploadedBefore",
      };
      out.onlyIf = Object.fromEntries(
        Object.entries(mapping)
          .filter(([header]) => out.onlyIf.has(header))
          .map(([header, name]) => [name, out.onlyIf.get(header)]),
      );
      out.onlyIf.secondsGranularity = true;
    }
    if (out.range instanceof Headers) {
      const value = out.range.get("range");
      // A multi-range HTTP request reads the full R2 object.
      if (value === null || /^bytes=(?:\d+-\d*|-\d+)(?:\s*,\s*(?:\d+-\d*|-\d+))+$/.test(value)) {
        delete out.range;
      } else {
        const match = value.match(/^bytes=(\d*)-(\d*)$/);
        if (!match || (!match[1] && !match[2])) {
          throw new TypeError("Invalid range header");
        }
        out.range = !match[1]
          ? { suffix: Number(match[2]) }
          : match[2]
            ? { offset: Number(match[1]), length: Number(match[2]) - Number(match[1]) + 1 }
            : { offset: Number(match[1]) };
      }
    }
    return out;
  }
  function matches(object, condition = {}) {
    const normalizeEtag = (value) => value.replace(/^W\//, "").replace(/^"|"$/g, "");
    const etag = (value) => value === "*" || normalizeEtag(value) === normalizeEtag(object.etag);
    if (condition.etagMatches !== undefined && !etag(condition.etagMatches)) {
      return false;
    }
    if (condition.etagDoesNotMatch !== undefined && etag(condition.etagDoesNotMatch)) {
      return false;
    }
    if (
      condition.uploadedBefore !== undefined &&
      object.uploaded > new Date(condition.uploadedBefore)
    ) {
      return false;
    }
    if (
      condition.uploadedAfter !== undefined &&
      object.uploaded <= new Date(condition.uploadedAfter)
    ) {
      return false;
    }
    return true;
  }
  const send = async (operation, key, options = {}, body) => {
    const signed = await signer.sign(operation, key, normalize(options)).catch((error) => {
      // The isolated signer deliberately hides which upload ID check failed.
      if (error?.code === "INVALID_UPLOAD" && operation === "multipart-part") {
        throw missingUpload();
      }
      if (error?.code === "INVALID_UPLOAD" && operation === "multipart-abort") {
        throw new Error(
          "abortMultipartUpload: We encountered an internal error. Please try again. (10001)",
        );
      }
      throw error;
    });
    const controller = new AbortController();
    return {
      signed,
      controller,
      response: await transport.fetch(signed.url, {
        method: signed.method,
        headers: signed.headers,
        body,
        redirect: "manual",
        signal: AbortSignal.any([
          controller.signal,
          AbortSignal.timeout(signed.timeoutMs ?? 600000),
        ]),
      }),
    };
  };
  const head = async (key, options = {}) => {
    checkKeyLength("head", key);
    const { response } = await send("head", key, options);
    if (response.status === 404) {
      await response.body?.cancel();
      return null;
    }
    if (!response.ok) {
      await response.body?.cancel();
      throw new Error("R2 HEAD failed (" + response.status + ")");
    }
    return objectMetadata(key, response);
  };
  const etag = (value) => value.replace(/^"|"$/g, "");
  const escapeXML = (value) =>
    value.replace(
      /[<>&"']/g,
      (character) =>
        ({
          "<": "&lt;",
          ">": "&gt;",
          "&": "&amp;",
          '"': "&quot;",
          "'": "&apos;",
        })[character],
    );

  async function multipartXML(operation, key, options, body) {
    const result = await send(operation, key, options, body);
    const xml = await smallXML(result.response);
    const code = xmlTag(xml, "Code");
    if (!result.response.ok || code) {
      const safe = /^[A-Za-z0-9]{1,64}$/.test(code) ? code : String(result.response.status);
      throw new Error("R2 " + operation + " failed (" + safe + ")");
    }
    return { ...result, xml };
  }

  function multipart(key, uploadId) {
    if (
      typeof key !== "string" ||
      !key ||
      typeof uploadId !== "string" ||
      !uploadId ||
      uploadId.length > 8192
    ) {
      throw new TypeError("Invalid multipart identity");
    }
    return Object.freeze({
      key,
      uploadId,
      async uploadPart(partNumber, value, options = {}) {
        if (!options || typeof options !== "object" || Object.keys(options).length) {
          throw new TypeError("Unsupported multipart part options");
        }
        if (
          typeof value !== "string" &&
          !(value instanceof ArrayBuffer) &&
          !ArrayBuffer.isView(value) &&
          !(value instanceof Blob) &&
          !(value instanceof ReadableStream)
        ) {
          throw new TypeError("Invalid multipart part value");
        }
        checkKeyLength("uploadPart", key);
        const { response } = await send("multipart-part", key, { uploadId, partNumber }, value);
        await response.body?.cancel();
        const tag = response.headers.get("etag");
        if (response.status === 404) {
          throw missingUpload();
        }
        if (!response.ok || !tag) {
          throw new Error("R2 multipart part upload failed (" + response.status + ")");
        }
        return { partNumber, etag: etag(tag) };
      },
      async abort() {
        checkKeyLength("abortMultipartUpload", key);
        const { response } = await send("multipart-abort", key, { uploadId });
        await response.body?.cancel();
        if (!response.ok && response.status !== 404) {
          throw new Error("R2 multipart abort failed (" + response.status + ")");
        }
      },
      async complete(parts) {
        checkKeyLength("completeMultipartUpload", key);
        if (!Array.isArray(parts) || !parts.length || parts.length > 10000) {
          throw new TypeError("Invalid multipart parts");
        }
        let previous = 0;
        const selected = parts.map((part) => {
          if (
            !part ||
            !Number.isInteger(part.partNumber) ||
            part.partNumber <= previous ||
            part.partNumber > 10000 ||
            typeof part.etag !== "string" ||
            !part.etag ||
            part.etag.length > 1024 ||
            /[\r\n]/.test(part.etag)
          ) {
            throw new TypeError("Invalid or unordered multipart parts");
          }
          previous = part.partNumber;
          return { partNumber: part.partNumber, etag: etag(part.etag) };
        });
        // Inspect backend sizes rather than retaining part state in an isolate.
        // This enforces R2's equal-sized non-final parts across resumed requests.
        const uploaded = new Map();
        let marker = 0;
        for (let page = 0; page < 11; page++) {
          const { xml } = await multipartXML("multipart-list", key, { uploadId, marker });
          if (!/<ListPartsResult(?:\s|>)/.test(xml)) {
            throw new Error("Invalid multipart listing response");
          }
          for (const block of xmlBlocks(xml, "Part")) {
            const number = Number(xmlTag(block, "PartNumber"));
            const size = Number(xmlTag(block, "Size"));
            if (
              !Number.isInteger(number) ||
              number <= marker ||
              number > 10000 ||
              uploaded.has(number) ||
              !Number.isSafeInteger(size) ||
              size < 0 ||
              size > 5 * 1024 ** 3 ||
              uploaded.size >= 10000
            ) {
              throw new Error("Invalid multipart part metadata");
            }
            uploaded.set(number, { size, etag: etag(xmlTag(block, "ETag")) });
          }
          if (xmlTag(xml, "IsTruncated") !== "true") {
            break;
          }
          const next = Number(xmlTag(xml, "NextPartNumberMarker"));
          if (!Number.isInteger(next) || next <= marker || next > 10000 || page === 10) {
            throw new Error("Invalid multipart listing continuation");
          }
          marker = next;
        }
        let standardSize;
        for (let index = 0; index < selected.length; index++) {
          const part = selected[index];
          const actual = uploaded.get(part.partNumber);
          if (!actual || actual.etag !== part.etag) {
            throw new Error("Multipart part is missing or its ETag changed");
          }
          if (index < selected.length - 1) {
            standardSize ??= actual.size;
            if (actual.size < 5 * 1024 ** 2 || actual.size !== standardSize) {
              throw new Error(
                "Multipart non-final parts must have the same size and be at least 5 MiB",
              );
            }
          } else if (standardSize !== undefined && actual.size > standardSize) {
            throw new Error("Multipart final part exceeds the other parts");
          }
        }
        const body =
          "<CompleteMultipartUpload>" +
          selected
            .map(
              (part) =>
                "<Part><PartNumber>" +
                part.partNumber +
                "</PartNumber><ETag>" +
                escapeXML('"' + part.etag + '"') +
                "</ETag></Part>",
            )
            .join("") +
          "</CompleteMultipartUpload>";
        const { signed, xml } = await multipartXML("multipart-complete", key, { uploadId }, body);
        if (!/<CompleteMultipartUploadResult(?:\s|>)/.test(xml)) {
          throw new Error("Invalid multipart completion response");
        }
        const object = await head(key);
        if (
          !object ||
          object.version !== signed.version ||
          object.etag !== etag(xmlTag(xml, "ETag"))
        ) {
          throw new Error("R2 multipart completion could not be confirmed");
        }
        return object;
      },
    });
  }
  return Object.freeze({
    async head(key, options) {
      const object = await head(key, options);
      if (object) {
        object.range = { offset: 0, length: object.size };
      }
      return object;
    },
    async get(key, options = {}) {
      checkKeyLength("get", key);
      options = normalize(options);
      if (options.range?.length === 0 || options.range?.suffix === 0) {
        throw rangeError();
      }
      for (let attempt = 0; attempt < 2; attempt++) {
        const { response, controller } = await send("get", key, options);
        if (response.status === 404) {
          await response.body?.cancel();
          return null;
        }
        if (response.status === 304 || response.status === 412) {
          await response.body?.cancel();
          const object = await head(key);
          if (object && !matches(object, options.onlyIf)) {
            return object;
          }
          continue;
        }
        if (!response.ok) {
          await response.body?.cancel();
          if (response.status === 416) {
            throw rangeError();
          }
          throw new Error("R2 GET failed (" + response.status + ")");
        }
        try {
          return objectMetadata(key, response, true, () => controller.abort());
        } catch (error) {
          await response.body?.cancel();
          throw error;
        }
      }
      throw new Error("Conditional result changed during metadata retrieval");
    },
    async put(key, value, options = {}) {
      if (
        value !== null &&
        typeof value !== "string" &&
        !(value instanceof ArrayBuffer) &&
        !ArrayBuffer.isView(value) &&
        !(value instanceof Blob) &&
        !(value instanceof ReadableStream)
      ) {
        throw new TypeError("Invalid R2 value");
      }
      checkKeyLength("put", key);
      const preparedOptions = await computePutChecksums(value, options);
      const signed = await signer.sign("put", key, normalize(preparedOptions));
      const response = await transport.fetch(signed.url, {
        method: signed.method,
        headers: signed.headers,
        body: value,
        redirect: "manual",
        signal: AbortSignal.timeout(signed.timeoutMs ?? 600000),
      });
      await response.body?.cancel();
      if (response.status === 412) {
        return null;
      }
      if (!response.ok) {
        throw new Error("R2 PUT failed (" + response.status + ")");
      }
      const object = await head(key);
      if (!object || object.version !== signed.version) {
        throw new Error("R2 write result could not be confirmed");
      }
      return object;
    },
    async delete(keys) {
      const list = Array.isArray(keys) ? keys : [keys];
      if (list.length > 1000) {
        throw new TypeError("At most 1000 keys may be deleted");
      }
      for (const key of list) {
        checkKeyLength("delete", key);
      }
      // Bounded batches preserve per-key errors instead of accepting an S3
      // HTTP 200 that can contain partial DeleteObjects failures.
      for (let offset = 0; offset < list.length; offset += 8) {
        await Promise.all(
          list.slice(offset, offset + 8).map(async (key) => {
            const { response } = await send("delete", key);
            await response.body?.cancel();
            if (!response.ok && response.status !== 404) {
              throw new Error("R2 DELETE failed (" + response.status + ")");
            }
          }),
        );
      }
    },
    async list(options = {}) {
      if (
        options.limit !== undefined &&
        (!Number.isInteger(options.limit) || options.limit < 1 || options.limit > 1000)
      ) {
        throw new TypeError("list: MaxKeys params must be positive integer <= 1000. (10022)");
      }
      if (profile.legacyListInclude) {
        options = { ...options, include: ["httpMetadata", "customMetadata"] };
      }
      const { signed, response } = await send("list", "", options);
      if (!response.ok) {
        await response.body?.cancel();
        throw new Error("R2 LIST failed (" + response.status + ")");
      }
      const xml = await smallXML(response);
      const rows = xmlBlocks(xml, "Contents");
      const objects = [];
      for (let offset = 0; offset < rows.length; offset += 8) {
        const batch = await Promise.all(
          rows.slice(offset, offset + 8).map(async (row) => {
            const full = xmlTag(row, "Key");
            if (!full.startsWith(signed.prefix)) {
              throw new Error("Storage returned an object outside the binding");
            }
            const object = await head(full.slice(signed.prefix.length));
            if (!object) {
              return null;
            }
            object.uploaded = listedUploadTime(row, object);
            if (!options.include?.includes("httpMetadata")) {
              object.httpMetadata = {};
              object.writeHttpMetadata = () => {};
            }
            if (!options.include?.includes("customMetadata")) {
              object.customMetadata = {};
            }
            return object;
          }),
        );
        objects.push(...batch.filter(Boolean));
      }
      const delimitedPrefixes = xmlBlocks(xml, "CommonPrefixes")
        .map((block) => xmlTag(block, "Prefix"))
        .map((prefix) => {
          if (!prefix.startsWith(signed.prefix)) {
            throw new Error("Storage returned an invalid prefix");
          }
          return prefix.slice(signed.prefix.length);
        });
      const truncated = xmlTag(xml, "IsTruncated") === "true";
      const cursor = truncated
        ? await signer.cursor(xmlTag(xml, "NextContinuationToken"), options)
        : undefined;
      if (truncated && !cursor) {
        throw new Error("Storage returned an invalid continuation token");
      }
      return { objects, truncated, cursor, delimitedPrefixes };
    },
    async createMultipartUpload(key, options = {}) {
      checkKeyLength("createMultipartUpload", key);
      const { signed, xml } = await multipartXML("multipart-create", key, normalize(options));
      const uploadId = xmlTag(xml, "UploadId");
      if (!/<InitiateMultipartUploadResult(?:\s|>)/.test(xml) || !uploadId) {
        throw new Error("Invalid multipart creation response");
      }
      const token = await signer.multipartToken(key, uploadId, signed.version);
      return multipart(key, token);
    },
    resumeMultipartUpload(key, uploadId) {
      return multipart(key, uploadId);
    },
  });
}
