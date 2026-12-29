---
title: Cloudflare 兼容性差异
description: 迁移 Workers 时逐项检查 R2 上传时间、条件写入、元数据、分页、对象键和分片 ETag，了解静态资产和缓存的验证边界。
---

迁移前先检查**条件写入、分页和对象键**。这三处差异可能导致写入失败、遍历提前结束或对象无法迁移。按 [Workers 支持范围](/docs/guides/workers-runtime-compatibility.html) 和 [R2 绑定用法](/docs/guides/component-object-storage.html) 选择 API。

## 上游测试覆盖范围

krun 的 CI 使用 [Cloudflare workers-sdk 固定快照](https://github.com/cloudflare/workers-sdk/tree/caea5dc4a70d190546f15e0365df70dbe43340b2) 中的用例。下表的“已知差异”指同一个用例在 krun 上未满足上游断言。CI 通过表示结果与已评审的基线一致。**未执行的用例不计入通过数。**

| 组件 | 执行 | 通过 | 已知差异 | 未执行 |
| --- | ---: | ---: | ---: | ---: |
| Assets | 196 | 196 | 0 | 0 |
| Cache | 18 | 18 | 0 | 5 |
| R2 | 42 | 32 | 10 | 11 |
| 合计 | 256 | 246 | 10 | 16 |

- **Assets** 检查静态文件选择、HTML 路径和 URL 编码。没有验证线上网关、CDN 和文件传输。
- **Cache** 检查 [进程内缓存](/docs/guides/component-workers.html#cache-api)。同一组织、Worker、环境和命名缓存内，相同的 `cf.cacheKey` 可以跨 URL 复用结果。涉及用户数据时要把隔离维度纳入键。跨进程、重启或调度到其他实例后都可能未命中。多段 Range 最多 16 段，带 Content-Encoding、超出段数或组装后超过 4 MiB 时返回完整响应。
- **R2** 在 Node 中通过 krun 签名层访问独立 MinIO。下文另列开发环境 TOS 实测结果。不同存储实现的精度和限制可能不同。

这批用例没有访问 Cloudflare 生产账号。Miniflare 是本地运行环境，测试中的具体行为可能超出 [R2 Workers API 公开契约](https://developers.cloudflare.com/r2/api/workers/workers-api-reference/)。一个用例遇到首个失败断言即停止，后续行为可能尚未验证。

## 已知差异

编号中的数字是固定快照里 [R2 测试](https://github.com/cloudflare/workers-sdk/blob/caea5dc4a70d190546f15e0365df70dbe43340b2/packages/miniflare/test/plugins/r2/index.spec.ts) 的起始行。同一行为可能影响多个用例。

| 用例 | 上游用例要求 | krun 行为和迁移建议 |
| --- | --- | --- |
| `r2/116`、`r2/192`、`r2/372` | `head`、`get`、`put` 的上传时间不早于写入开始的毫秒时间 | [上传时间](#上传时间)取自后端，可能落在该秒起点。用 `version` 区分写入。 |
| `r2/502` | 可以用具体 ETag 排除写入，也可按日期写入 | [条件写入](#条件写入)只支持单个 `etagMatches` 或 `etagDoesNotMatch: "*"`。其他写条件会抛出异常。 |
| `r2/545`、`r2/1165` | 普通写入和创建分片上传可保存合计 8192 字节的自定义元数据 | [元数据容量](#元数据容量)由多个字段共享。把大段描述移出自定义元数据。 |
| `r2/743` | 无效游标返回空页 | [无效分页游标](#无效分页游标)会报错。保持查询范围一致，必要时重新列举。 |
| `r2/1029` | 空字符串可作为对象键读写、列举和删除 | [空键](#空键和超长对象键)会被拒绝。迁移前分配非空名称并更新引用。 |
| `r2/806` | 写入 1024 字节的逻辑键后，按该前缀列举 | [超长对象键](#空键和超长对象键)在写入阶段即失败。平台隔离前缀占用同一长度预算。 |
| `r2/1181` | 同编号重传相同内容时返回不同的分片 ETag | [分片 ETag](#分片-etag)可能重复。按上传 ID 和分片号记录结果。 |

运行时的签名服务会隐藏内部校验细节。以下各节列出具体的内部报错，Worker 端也可能只收到 `TypeError: Invalid storage signing options`。先按操作和输入排查，避免仅靠匹配错误字符串判断原因。

### 上传时间

Cloudflare 将 `uploaded` 定义为 `Date`，没有承诺毫秒精度。假设写入从 `12:00:00.625Z` 开始，后端返回 `12:00:00.000Z`，时间比较就会早 625 毫秒。不要用 `uploaded >= 请求开始时间` 判断写入是否成功，也不要仅用时间戳判断对象版本。

| 数据来源 | 开发环境 TOS | CI 同版本 MinIO |
| --- | --- | --- |
| HEAD、GET、PUT 后确认的 Last-Modified | 秒 | 秒 |
| ListObjectsV2 的 LastModified | 实测小数部分均为 `.000Z` | 实测有毫秒 |

`list()` 读取每个对象的 HEAD 元数据。如果列表和 HEAD 的 ETag、大小和所在秒都一致，则保留列表的小数秒，否则采用 HEAD 的时间。同秒内以相同内容覆盖时，这三项仍可能完全相同。请比较 `version`，并将其当作不透明字符串。

### 条件写入

[条件读取和写入示例](/docs/guides/component-object-storage.html#条件写入) 中的两种写条件分别用于检查当前 ETag 后覆盖和仅在不存在时创建。也可通过对应的 HTTP 条件头传入。条件不满足且存储返回 HTTP 412 时，`put` 返回 `null`。HTTP 409 等其他错误会抛出异常。

| 写入参数 | 绑定行为 | 直接向开发 TOS 和测试 MinIO 发送签名 PUT 的结果 |
| --- | --- | --- |
| `etagMatches` | 支持 | 匹配时 200，不匹配时 412，原内容保留 |
| `etagDoesNotMatch: "*"` | 支持 | 对象已存在时 412，原内容保留 |
| `etagDoesNotMatch` 指定具体值 | `Unsupported conditional write` | 匹配时 412，不匹配时 200。通用 [S3 PutObject](https://docs.aws.amazon.com/AmazonS3/latest/API/API_PutObject.html) 仅规定通配符用法 |
| `uploadedBefore` 或 `uploadedAfter` | `Date conditions on writes are not supported` | 两个后端都曾忽略日期条件，本应拒绝的覆盖返回 200，读回内容已改变 |
| 多个条件同时使用 | `Combined conditions are not supported on writes` | 未验证各条件组合 |

不支持的条件在存储写请求发出前抛出 `TypeError`。读操作仍可组合 ETag 和日期条件，日期比较按秒处理。不要把有条件的写入降级为先读取、再无条件写入。两次请求之间可能有其他写入。

### 元数据容量

[R2 公布的对象元数据上限](https://developers.cloudflare.com/r2/platform/limits/)为 8192 字节。上游用例把自定义字段名和值按 UTF-8 字节相加。krun 把 `version`、`httpMetadata`、`customMetadata` 和校验和一起序列化为 JSON，转成 Base64 后写入 `x-amz-meta-krun-v1`。这项限制与对象正文大小无关。

- 自定义字段最多 64 个。整个头值最多 1800 个 Base64 字符，相当于最多 1350 字节的 JSON，包含字段名、引号、转义和其他字段。
- 普通非流式 PUT 只有默认 MD5、32 个字符的版本号、空 HTTP 元数据以及一个名为 `key` 的自定义字段时，值可放 1203 个 ASCII 字母、401 个“中”或 300 个“🙂”。其他字段会改变可用空间。
- 1800 是 krun 的存储格式限制。开发 TOS 直接写入单个 4096 字节自定义头值并读回成功，8192 字节时返回 HTTP 400 `RequestHeaderSectionTooLarge`。这是抽样结果，不能推断所有后端的最大值。

普通写入或创建分片上传超过预算会在写入前失败，内部错误为 `Metadata exceeds the storage profile budget`。缩短字段名、减少字段，或把大段 JSON 放到单独对象中，仅在元数据里保存短引用。分开存储时需自行处理两次写入的一致性。

### 无效分页游标

上游测试向 `list` 传入 `cursor: "bad"` 并期望空页。Cloudflare 公开文档约定使用上页返回的不透明游标。krun 校验游标签名和一小时有效期，并绑定桶、`prefix`、`delimiter` 和 `include`。损坏时可能报 `Invalid list cursor`，过期或查询范围不匹配时可能报 `List cursor scope or expiry mismatch`。

续页可以改变 `limit`，也可保留第一页的 `startAfter`，有效游标优先。每页最多 64 项。只有成功响应中的 `truncated: false` 表示结束。遇到失效游标时从第一页重新列举，已处理对象按键和版本去重。不要把异常或不足一页当成末页，否则可能漏掉数据。

### 空键和超长对象键

对象键映射到 `<root_prefix>/org/<organization_id>/buckets/<bucket_id>/<key>`。空键会指向隔离前缀本身，因此 `put("", value)` 等对象操作会报 `Invalid or unsupported object key`。列举时仍可使用空 `prefix`。迁移时给空键分配不冲突的名称，保留原键到新键的映射。键中也应避免点路径段和反斜线。

R2 的键长上限是 1024 字节。krun 在同一物理键内保留隔离前缀。假设前缀占 80 字节，业务键最多还有 944 字节。按 UTF-8 字节计数，不能用 JavaScript 字符串的 `length` 代替。可以用 `new TextEncoder().encode(key).byteLength` 检查业务键本身的长度。

- 业务键本身超过 1024 字节时，绑定返回带操作名的 `The specified object name is not valid. (10020)`。
- 加前缀后才超限时，内部错误为 `Physical object key exceeds storage profile limit`。请改用短业务 ID，并单独保留原路径。不同桶的可用长度可能不同。

### 分片 ETag

在开发 TOS 和测试 MinIO 上，同一个上传任务中对第 1 片重复写入相同内容，再把相同内容写入第 2 片，三次都可以得到相同的 ETag。Cloudflare 的公开接口要求完成上传时提供分片号和 ETag，没有承诺每次返回唯一值。

按 `uploadId + partNumber` 保存最后一次成功结果，完成时按分片号升序提交原始 ETag。不要按 ETag 去重或自行生成替代值，否则可能漏片或在完成时收到 `Multipart part is missing or its ETag changed`。请重新核对上传任务和分片清单。要区分每次尝试，单独记录请求 ID。

## 未执行的用例

以下用例依赖特定 Miniflare 环境或内部实现。编号对应固定快照里的 [Cache 测试](https://github.com/cloudflare/workers-sdk/blob/caea5dc4a70d190546f15e0365df70dbe43340b2/packages/miniflare/test/plugins/cache/index.spec.ts) 和 R2 测试。不能从跳过推断支持或不支持。

| 用例 | 未验证的行为和原因 |
| --- | --- |
| `cache/418`、`cache/464` | Miniflare 实例的缓存持久化和禁用开关。krun 缓存仅在进程内有效。 |
| `cache/527`、`cache/563`、`cache/587` | Miniflare 管理接口清理默认缓存、命名缓存和空缓存。krun 不提供全局清理。 |
| `r2/159` | 跨 JavaScript 环境传递不同实现的 Headers，依赖 Miniflare 代理。 |
| `r2/578` | 通过另一个独立 Miniflare Worker 复制对象值。 |
| `r2/1053`、`r2/1113` | Miniflare 实例间的数据持久化和特殊桶名配置。 |
| `r2/1293`、`r2/1506`、`r2/1532`、`r2/1670` | 分片完成、HEAD、GET、LIST 用到 50 字节的非末片。krun 要求非末片等大且至少 5 MiB。 |
| `r2/1590`、`r2/1617`、`r2/1641` | 覆盖、删除及读取过程中的分片回收检查，依赖 Miniflare 内部 SQL 和 Blob 存储。 |

## 已执行用例中的验证边界

以下五条用例计入执行数，保留对外 API 的断言，移除了只适用于 Miniflare 内部存储的检查。

- `cache/244` 检查覆盖后可读到新响应，不核对底层 Blob ID 变化和旧 Blob 回收。
- `r2/417`、`r2/630` 检查对象覆盖和删除后的读取结果，不查询内部 SQL 记录或旧 Blob 的回收状态。
- `r2/1181`、`r2/1235` 检查分片上传和取消的接口行为，不读取分片表、底层 Blob 或验证异步回收。其中 `r2/1181` 仍在分片 ETag 断言处失败。

上线前请结合[迁移指南](/docs/guides/agent/migrate.html)在目标存储验证实际依赖的路径。
