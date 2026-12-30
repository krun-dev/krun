---
title: 对象存储
description: 了解对象存储兼容的 Cloudflare R2 binding 方法和使用限制。
---

krun 对象存储提供 Cloudflare R2 binding 的常用 API 子集，供 Workers 通过 `env` 调用。

**仅兼容本页列出的 API 及用法，很多 Cloudflare R2 API 和参数不支持。** 不要假设未列出的能力可用。

迁移已有数据前，请先查看 [R2 已知差异](/docs/guides/cloudflare-compatibility-gaps.html#已知差异)。上传时间精度、写入条件、元数据和对象键的容量、无效游标及分片 ETag 都可能影响迁移。

## R2 桶

使用 Wrangler 发布时，可以在 `wrangler.jsonc` 配置：

```jsonc
{
  "r2_buckets": [
    { "binding": "BUCKET", "bucket_name": "my-bucket" }
  ]
}
```

桶需先在目标 Worker 所属工作空间中创建并启用。控制台仓库构建不会自动从配置文件修改环境中的桶绑定；使用仓库构建时，还需在控制台环境配置中绑定桶，然后发布。

| 方法 | 可用行为 |
| --- | --- |
| `head(key)` | 返回对象元数据；对象不存在时返回 `null` |
| `get(key, options)` | 返回对象及 body；不存在时返回 `null`，条件不满足时可能只返回元数据 |
| `put(key, value, options)` | 写入字符串、`ArrayBuffer`、typed array、`Blob`、`null` 或 `ReadableStream`；条件写入不满足时可返回 `null` |
| `delete(key)` / `delete(keys)` | 删除一个或多个对象；数组最多 1000 项，批量删除不保证原子性 |
| `list(options)` | 支持 `prefix`、`delimiter`、`limit`、`include`、`cursor` 和 `startAfter`。续页可保留 `startAfter`，有效 `cursor` 优先。每页最多 64 项。常用分隔符为 `/`，空字符串表示不分组 |
| `createMultipartUpload(key, options)` | 创建分片上传，返回上传对象 |
| `resumeMultipartUpload(key, uploadId)` | 同步恢复分片上传，返回上传对象 |
| 上传对象的 `uploadPart()`、`complete()`、`abort()` | 上传分片、完成或取消上传；`complete()` 的分片清单须按编号升序 |

批量删除超过 1000 个 key 时，绑定会在发出任何删除请求前抛出 `TypeError: At most 1000 keys may be deleted`。接收外部参数的 Worker 应先校验数组长度，超限返回 HTTP 400，避免把参数错误当成内部错误。确实需要删除更多对象时，每批最多提交 1000 个 key，逐批检查结果。

`get()` 返回的 body 可通过 `body` 流、`arrayBuffer()`、`text()`、`json()` 或 `blob()` 读取；对象支持 `writeHttpMetadata(headers)`。读取前应判断对象是否存在，以及条件请求是否返回 body。

```js
export default {
  async fetch(request, env) {
    const object = await env.BUCKET.get("hello.txt");
    if (!object || !object.body) {
      return new Response("Not found", { status: 404 });
    }

    const headers = new Headers();
    object.writeHttpMetadata(headers);
    headers.set("etag", object.httpEtag);
    return new Response(object.body, { headers });
  },
};
```

分页时根据 `truncated` 和返回的 `cursor` 继续请求，不要假设一次列出所有对象。游标有效期一小时，绑定桶、`prefix`、`delimiter` 和 `include`。参数变化、游标损坏或过期时会报错，请从第一页重新列举。只有 `truncated: false` 代表正常末页。按 `include` 选择元数据时，未请求的字段组返回空对象。

`head` 和完整 `get` 返回覆盖整个对象的 `range`。读取部分内容可用 offset/length、suffix 或单段 HTTP bytes range。多段 HTTP Range 会返回整个对象。`head`、`get` 和 `put` 返回的 `uploaded` 来自存储端，精度为秒。`list` 在后端提供且与 HEAD 一致时保留毫秒。请用 `version` 区分写入。相同内容的分片可能返回相同 ETag，请按 `uploadId` 和 `partNumber` 保存最后一次成功上传的结果。

key 不能为空，不使用点路径段或反斜线。平台隔离前缀与 key 合计最多 1024 字节。元数据和版本等字段共用 1800 个 Base64 字符的存储预算。写入因超限失败时请缩短 key 或减少元数据。

读取时可以组合 ETag 与日期条件。`onlyIf.uploadedBefore` 和 `onlyIf.uploadedAfter` 可接收带毫秒的 `Date`。S3 条件头只保留到秒，例如 `12:00:00.999Z` 按 `12:00:00Z` 比较。同一秒内要判断对象是否变化，请使用 ETag。

### 条件写入

| `put` 的 `onlyIf` 参数 | 行为 |
| --- | --- |
| `{ etagMatches: previous.etag }` | 仅当现有对象的 ETag 匹配时覆盖 |
| `{ etagDoesNotMatch: "*" }` | 仅当对象不存在时创建 |
| 具体的 `etagDoesNotMatch`、`uploadedBefore`、`uploadedAfter` 或多个条件并用 | 在发出存储写请求前抛出 `TypeError`，请改用上面两种条件之一 |

通过 `Headers` 传入条件也遵循同一限制。支持的条件未满足时，存储返回 HTTP 412，Worker 收到 `null`。其他错误（如 HTTP 409）会抛出异常。请处理冲突，避免改用无条件写入覆盖其他请求的数据。

```js
const created = await env.BUCKET.put("claim", "owner", {
  onlyIf: { etagDoesNotMatch: "*" },
});
if (created === null) {
  return new Response("Already exists", { status: 409 });
}
```

非流式 `put()` 可校验 `md5`、`sha1`、`sha256`、`sha384` 或 `sha512`。不支持 SSE-C、流式写入校验和、日期条件写入或组合条件写入。

分片编号为 1–10000；除最后一片外，各片必须等大且至少 5 MiB，单片最多 5 GiB。`uploadId` 是 krun 的 opaque token，不能与原生 S3 multipart upload ID 混用。建议通过 krun R2 binding 写入。读取没有平台元数据的原生 S3 对象时，绑定从存储响应头推导属性，不能保证还原原始字段大小写和完整校验和。

## 区分存储授权和直传故障

若 Worker 读写和控制台列举同时失败，先核对绑定的桶是否已启用。若存储服务返回 `403 AccessDenied`，请管理员检查角色对桶和对象前缀的权限。
若列表可用，只有 CLI 上传或下载出现 `storage transfer failed`，请检查客户端能否访问签名链接中的域名。平台可通过 `workers.object_storage.stores[].presign_endpoint` 单独设置直传地址。

在已登录的 CLI 中，从 `krun workspace list` 同一条记录取 `organization_id` 和 `workspace_id` 替换 `ORG_ID` 和 `WORKSPACE_ID`。将 `BUCKET` 和 `KEY` 替换为当前工作空间的桶名及已有对象键。以下命令只读，成功时第二条命令将对象内容写到本地新文件。

```sh
krun r2 object head BUCKET/KEY --org ORG_ID --workspace WORKSPACE_ID
krun r2 object get BUCKET/KEY --org ORG_ID --workspace WORKSPACE_ID --file krun-download.bin
```

## 用 Wrangler 操作单个对象

控制台从工作空间的「对象存储」打开桶，可上传、下载或删除文件。使用 Wrangler 时，先按[发布说明](/docs/guides/cloudflare-workers.html)配置 krun API 地址和工作空间。通过密钥管理系统将具有所需对象权限的工作空间 API Key 注入 `CLOUDFLARE_API_TOKEN`。`wrangler login` 签发的 OAuth 令牌不含对象读写或删除权限，单独使用会返回 403。

下面假设已有 `images` 桶，请使用未占用的测试键。最后一条命令会删除该测试对象。

~~~sh
printf 'hello' > sample.txt
wrangler r2 object put images/demo/sample.txt --file sample.txt --content-type text/plain --remote
wrangler r2 object get images/demo/sample.txt --file downloaded.txt --remote
cmp sample.txt downloaded.txt
wrangler r2 object delete images/demo/sample.txt --remote
~~~

分别需要 `storage.object.write`、`storage.object.read`、`storage.object.delete`。上传要求已知长度，单次最多 300 MiB，支持 Standard 和默认 jurisdiction。下载需要客户端能访问存储签名域名。控制台和 krun 原生 CLI 仍可使用直传。

## 官方使用参考

**以下官方文档用于理解绑定关系和代码写法，krun 仅支持本页明确列出的 API、参数及用法。** 不要将 Cloudflare 的完整 R2 能力或部署流程直接套用到 krun。

| 内容 | 开发者阅读 | LLM 读取官方 Markdown |
| --- | --- | --- |
| binding、资源与 `env` 的关系 | [Bindings](https://developers.cloudflare.com/workers/runtime-apis/bindings/#what-is-a-binding) | [Bindings 原文](https://developers.cloudflare.com/workers/runtime-apis/bindings/index.md) |
| 桶绑定、`binding` / `bucket_name` 和对象读写 | [Use R2 from Workers](https://developers.cloudflare.com/r2/api/workers/workers-api-usage/) | [使用指南原文](https://developers.cloudflare.com/r2/api/workers/workers-api-usage/index.md) |
| R2 方法的参数和返回值 | [Workers API reference](https://developers.cloudflare.com/r2/api/workers/workers-api-reference/) | [API 参考原文](https://developers.cloudflare.com/r2/api/workers/workers-api-reference/index.md) |

Agent 先读取本页确认可用范围，再按任务读取上面的官方 Markdown；无需读取 Cloudflare 全量 `llms.txt`。完整的开发者阅读列表和可复制 Agent 指令见 [Workers 代码兼容范围](/docs/guides/workers-runtime-compatibility.html)。
