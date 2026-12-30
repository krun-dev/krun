---
title: Workers 代码兼容范围
description: 面向开发者和编码 Agent 的 krun Workers API 使用范围。
sidebar:
  order: 3
---

krun 基于 workerd 运行模块格式的 JavaScript / TypeScript Worker。代码写法参考 Cloudflare Workers 文档，可用能力及限制以 krun 组件文档为准。使用相同运行时不代表兼容整个 Cloudflare 平台。

本页提供开发者阅读列表和可直接交给编码 Agent 的 Markdown 列表，无需读取 Cloudflare 完整的 `llms.txt`。

迁移前先读 [Cloudflare 兼容性差异](/docs/guides/cloudflare-compatibility-gaps.html)，核对 Assets、Cache 和 R2 已知差异、未执行用例及迁移建议。

## 请求重定向与兼容日期

`compatibility_date` 支持 `2021-11-02` 至 `2026-12-25`。省略日期时平台沿用 `2026-09-28`。可用上限还受目标池引擎限制。默认 x64 镜像保留逐版本 CPU 和内存指标，支持至 `2026-11-16`，不支持下表中的 `error` 模式或其开关。以下重定向行为适用于 `2026-12-25` 引擎。

| `redirect` | 行为 |
| --- | --- |
| `follow` | 自动跟随重定向 |
| `manual` | 将重定向响应交给应用处理。调用方需要自行检查状态码 |
| `error` | 收到重定向时拒绝请求。自 `2026-12-22` 起默认支持，更早的日期需在 `compatibility_flags` 中加入 `fetch_redirect_error` |

旧日期仅开启 `nodejs_compat` 时，构造 `redirect: "error"` 的请求就会抛出 `TypeError`。以下代码可在 Worker 中验证当前配置，无需访问网络。

```js
new Request("https://example.invalid/", { redirect: "error" });
```

如果希望拒绝跳转并兼容旧日期，可以使用 `manual` 并检查 `response.ok`。构建成功后，仍要在目标运行池验证请求行为。

```js
const response = await fetch(url, { redirect: "manual" });
if (!response.ok) {
  throw new Error(`Unexpected HTTP status ${response.status}`);
}
```

## 开发者阅读列表

先了解 krun 提供的能力，再按任务查询官方 API 写法：

| 阅读时机 | 文档 | 关注内容 |
| --- | --- | --- |
| 开始编写前 | [计算 · Workers](/docs/guides/component-workers.html) | 请求入口、变量、Secret、静态资产、Cache API 和网络限制 |
| 使用对象存储时 | [对象存储](/docs/guides/component-object-storage.html) | R2 binding 的可用方法、参数、分页和分片上传限制 |
| 构建和发布时 | [使用 Cloudflare 兼容 API 发布 Workers](/docs/guides/cloudflare-workers.html) | 项目配置、构建、发布和目标环境验证 |
| 迁移或修改项目配置时 | [Wrangler 配置兼容范围](/docs/guides/wrangler-configuration.html) | 配置文件、字段、binding 和仓库构建与直接部署的差异 |
| 首次编写入口时 | [Cloudflare Fetch Handler](https://developers.cloudflare.com/workers/runtime-apis/handlers/fetch/) | 模块入口、接收 Request、通过 env 读取 binding、返回 Response |
| 处理请求时 | [Cloudflare Request](https://developers.cloudflare.com/workers/runtime-apis/request/) | 标准请求属性、请求头和 body 读取 |
| 生成响应时 | [Cloudflare Response](https://developers.cloudflare.com/workers/runtime-apis/response/) | 状态码、响应头、响应 body 和重定向 |
| 理解 binding 时 | [Cloudflare Bindings](https://developers.cloudflare.com/workers/runtime-apis/bindings/#what-is-a-binding) | binding 名称、实际资源与 `env` 的关系；只参考 krun 已支持的绑定类型 |
| 学习桶绑定和读写时 | [Cloudflare Use R2 from Workers](https://developers.cloudflare.com/r2/api/workers/workers-api-usage/) | `binding`、`bucket_name` 与代码访问方式；建桶、环境绑定和发布按 krun 流程操作 |
| 查询 R2 方法时 | [Cloudflare R2 Workers API reference](https://developers.cloudflare.com/r2/api/workers/workers-api-reference/) | 仅查询 krun 对象存储文档明确支持的方法和参数 |

**krun 只兼容组件文档明确列出的 API、参数及用法。官方参考中的同名 API 不代表所有选项和行为都受支持。** `request.cf` 仅提供最小基础字段（`colo`、`httpProtocol`、`tlsVersion`、`clientTcpRtt`），不包含 GeoIP/ASN 等 Cloudflare 边缘网络扩展。

- **R2**：支持 `head`、`get`、`put`、`delete`、`list`（含 `startAfter`）、`createMultipartUpload`、`resumeMultipartUpload`，以及上传对象的 `uploadPart`、`complete`、`abort`。`list` 每页最多 64 项，批量 `delete` 最多 1000 项；支持读组合条件及非流式 `put` 校验和（`md5`/`sha1`/`sha256`/`sha384`/`sha512`），条件写只支持单个 `etagMatches` 或 `etagDoesNotMatch: "*"`，不支持 SSE-C、流式 PUT 校验和或写组合/日期条件。其他参数及返回值限制见 [对象存储](/docs/guides/component-object-storage.html)。
- **Hyperdrive** 支持 PostgreSQL 和 MySQL 直连。配置和驱动示例见 [Hyperdrive 接入](/docs/guides/workers-hyperdrive.html)。
- **Cache**：支持 `caches.default`、`caches.open` 和 cache 的 `put`、`match`、`delete`。缓存只在单个 runtime 进程内生效；支持 `cf.cacheKey`、条件读取、多段 Range 及 `match` 的 `ignoreSearch` 和 `ignoreVary`，不支持 SWR 或 Cloudflare CDN 缓存语义，详见 [Workers](/docs/guides/component-workers.html)。
- **绑定与发布**：绑定名称需与代码中的 `env` 属性一致，桶名是实际资源名称。控制台仓库构建需要在目标环境手动配置桶绑定，保存后发布；仓库配置不会自动创建桶或修改环境绑定。

## 同一 Worker 内的 RPC 与 WebSocket

在兼容日期 `2026-09-28` 下可使用 `ctx.exports` 调用同一模块的具名入口并传入 `props`。下例同时演示普通 WebSocket 回显。把代码保存为项目入口，从控制台上传并发布，或在配置好 krun 的项目目录运行 `wrangler deploy`。

~~~js
import { WorkerEntrypoint } from "cloudflare:workers";
export class Greeting extends WorkerEntrypoint {
  hello(name) { return this.ctx.props.prefix + name; }
}
export default {
  async fetch(request, env, ctx) {
    if (new URL(request.url).pathname === "/socket") {
      if (request.headers.get("Upgrade")?.toLowerCase() !== "websocket")
        return new Response("Upgrade required", { status: 426 });
      const [client, server] = Object.values(new WebSocketPair());
      server.accept();
      server.addEventListener("message", event => server.send(event.data));
      server.addEventListener("close", () => server.close(1000));
      return new Response(null, { status: 101, webSocket: client });
    }
    const greeting = ctx.exports.Greeting({ props: { prefix: "Hello " } });
    return new Response(await greeting.hello("krun"));
  }
};
~~~

访问根路径应返回 `Hello krun`。在已打开的 HTTPS 站点浏览器控制台执行以下代码，预期收到 `echo` 后正常关闭。网关需允许 WebSocket Upgrade，空闲超时和重连由部署环境及应用决定。这里不提供 Durable Objects 休眠或跨 Worker RPC。

~~~js
const socket = new WebSocket("wss://" + location.host + "/socket");
socket.onopen = () => socket.send("echo");
socket.onmessage = event => { console.log(event.data); socket.close(1000); };
~~~

## 请求重定向

在当前 krun 运行时中，`new Request(url, init)` 和 `fetch(url, init)` 的 `redirect` 有以下限制。构建成功和 Node.js 测试通过都不能证明 Worker 能发出请求。

| `redirect` | 上游返回带 `Location` 的 302 时 |
| --- | --- |
| `"follow"` | 自动跟随跳转。直接传入 URL 时默认为此模式。 |
| `"manual"` | 返回原始 302，`response.ok` 为 `false`，由调用方决定如何处理。 |
| `"error"` | 启用后收到跳转即拒绝请求。旧日期未启用时，构造 Request 就会抛出 TypeError。 |

如果只接受 2xx，显式指定 `manual` 并检查 `ok`。下面的 `SERVICE` 是已配置的[服务绑定](/docs/guides/component-workers.html)，不需要公网出站权限。

```js
export default {
  async fetch(request, env) {
    const response = await env.SERVICE.fetch("https://example.invalid/data", {
      redirect: "manual",
    });
    if (!response.ok) {
      await response.body?.cancel();
      return new Response("Upstream request failed", { status: 502 });
    }
    return response;
  },
};
```

[Cloudflare 的重定向说明](https://developers.cloudflare.com/workers/runtime-apis/request/#redirect-handling)适用于支持该模式的引擎。请核对运行池实际镜像，旧版镜像可能不识别新开关。

### 在本地检查请求参数

准备 Node.js 24 和 npm，在空目录执行以下命令。安装依赖后，测试只构造请求，不访问示例域名。将 `redirect` 改成 `"error"` 可复现旧日期的异常。保持 `"error"` 并将日期改为 `2026-12-22`，或在 flags 中追加 `"fetch_redirect_error"`，测试应再次通过。

```sh
npm install --no-save workerd@1.20261225.1
cat > redirect.capnp <<'CAPNP'
using W = import "/workerd/workerd.capnp";
const config :W.Config = (
  services = [(name = "probe", worker = (
    compatibilityDate = "2026-09-28",
    compatibilityFlags = ["nodejs_compat"],
    modules = [(name = "probe.js", esModule = embed "probe.js")]
  ))]
);
CAPNP
cat > probe.js <<'JS'
export default {
  async test() {
    const redirect = "manual";
    const request = new Request("https://example.invalid/", { redirect });
    if (request.redirect !== redirect) throw new Error("Unexpected redirect mode");
  },
};
JS
./node_modules/.bin/workerd test redirect.capnp
```

预期输出包含 `[ PASS ] probe`。在项目中使用时，将日期和开关与发布配置对齐，再在预览环境触发实际请求。验证上游返回 200 时能读取结果，返回 302 时不会访问跳转目标，示例会返回 502。

## 给编码 Agent 的列表

将下面的代码块复制给 Agent，或使用页面顶部的「复制 Markdown」发送整页内容。

下列 Cloudflare 官方链接直接指向各篇文档的 `index.md` 原文，适合 LLM 按任务读取；无需抓取网页导航或完整 `llms.txt`。官方 Markdown 同样包含 krun 未支持的能力，读取时必须遵守下面的编码约束。

```markdown prompt title="给 Agent 的 Worker 编码指南"
# krun Worker 编码指南

为 krun 编写模块格式的 JavaScript / TypeScript Worker。
开发网页时先读 [Agent 开发流程]({{KRUN_ORIGIN}}/docs/guides/agent/start.md.txt)，再按任务选择下面的兼容性资料。
使用 export default { async fetch(request, env) { … } } 接收 HTTP 请求并返回 Response，优先使用标准 Web API。

## 必读

迁移 Cloudflare 应用前，逐项检查 [Cloudflare 兼容性差异]({{KRUN_ORIGIN}}/docs/guides/cloudflare-compatibility-gaps.md.txt)，列出项目受影响的行为与替代方案。

- [krun Workers 能力与限制]({{KRUN_ORIGIN}}/docs/guides/component-workers.md.txt)
- [Cloudflare Fetch Handler：模块入口写法](https://developers.cloudflare.com/workers/runtime-apis/handlers/fetch/index.md)

## 按需读取

- 处理请求：[Request](https://developers.cloudflare.com/workers/runtime-apis/request/index.md)，只参考标准请求属性和 body 读取。
- 生成响应：[Response](https://developers.cloudflare.com/workers/runtime-apis/response/index.md)，只参考标准响应属性和方法。
- 使用对象存储：[krun R2 binding 方法与限制]({{KRUN_ORIGIN}}/docs/guides/component-object-storage.md.txt)。
- 理解绑定：[Cloudflare Bindings](https://developers.cloudflare.com/workers/runtime-apis/bindings/index.md)，只参考 binding、资源和 env 的关系，不扩展 krun 支持的绑定类型。
- 学习桶绑定和读写：[Cloudflare Use R2 from Workers](https://developers.cloudflare.com/r2/api/workers/workers-api-usage/index.md)，参考 binding / bucket_name 和代码写法；资源创建和发布遵循 krun 流程。
- 查询 R2 方法：[Cloudflare R2 Workers API reference](https://developers.cloudflare.com/r2/api/workers/workers-api-reference/index.md)，先读 krun 对象存储文档，再查询其中明确支持的方法和参数。
- 构建和发布：[krun Wrangler 部署流程]({{KRUN_ORIGIN}}/docs/guides/cloudflare-workers.md.txt)。
- 配置项目：[krun Wrangler 配置兼容范围]({{KRUN_ORIGIN}}/docs/guides/wrangler-configuration.md.txt)，按实际发布方式选择配置；仓库构建不会自动导入 vars、R2 binding 或 env 配置段。

## 编码约束

- 以 krun 组件文档明确列出的 binding、方法和参数范围为准；官方文档用于查询写法，不代表 krun 支持其中全部能力。
- 先检查项目实际配置的 binding 名称、compatibility date 和 flags；不要自行升级兼容日期或添加未经验证的 flags。
- 跳转可用 follow 和 manual。redirect 为 error 时需要日期至少 2026-12-22 或 fetch_redirect_error。旧版兼容方案是用 `redirect: "manual"` 并检查状态。
- 业务 Worker 没有默认的公网出站权限，不要依赖全局 fetch(url) 访问外部服务；它与接收请求的 fetch handler 不同。
- 服务绑定使用 `env.SERVICE.fetch(request)`，调用同一组织内目标 Worker 的默认或具名 HTTP 入口。只使用项目已配置的绑定。
- 不要假设支持 GeoIP/ASN 等完整 request.cf 字段、KV、D1、Durable Objects、Queues 或定时触发器。
- R2 列表处理分页，对象读取处理 null 和无 body；Cache miss 必须有回退，不能依赖跨实例共享或持久化缓存。
- R2 list 每页最多 64 项，批量 delete 最多 1000 项；支持 `startAfter`、读组合条件及非流式 PUT checksum，条件写只支持单个 `etagMatches` 或 `etagDoesNotMatch: "*"`，不支持 SSE-C、流式 PUT checksum 或写组合/日期条件，不因官方文档列出某个参数就假设 krun 支持。
- binding 名称与 env 属性一致，区分大小写；bucket_name 是实际桶名。控制台仓库构建需要在目标环境手动配置绑定并发布，不能只修改仓库中的 wrangler.jsonc。
- 不要假设完整 Node.js 环境或任意 npm 包可用；兼容性取决于平台固定的运行时、项目 date/flags 及实际使用的 API。
- 需要文档未列出的能力时先说明需求，不要假设平台支持。完成后在 krun 目标环境验证，构建成功不代表运行能力全部可用。
```
