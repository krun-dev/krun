---
title: 计算 · Workers
description: 了解 Workers 兼容的运行时入口、binding 和 Cache API。
---

krun 使用 workerd 运行模块格式的 JavaScript 和 TypeScript Workers。入口通过 `fetch(request, env)` 接收请求并返回 `Response`：

**仅兼容本页及[对象存储文档](/docs/guides/component-object-storage.html)列出的 API 和用法，很多 Cloudflare Workers API 和产品不支持。** 不要假设未列出的能力可用。

```js
export default {
  async fetch(request, env) {
    return new Response(`Hello, ${env.NAME}!`);
  },
};
```

运行时使用项目配置的 compatibility date 和 flags。业务 Worker 没有默认的公网出站权限，不要依赖全局 `fetch()` 调用外部服务；需要读取静态资源或对象存储时，使用已配置的 binding。

在 `2026-12-25` 引擎中，请求的 `redirect` 支持 `follow` 和 `manual`。`error` 自兼容日期 `2026-12-22` 起默认可用，旧日期需显式开启 `fetch_redirect_error`。见[请求重定向和本地验证](/docs/guides/workers-runtime-compatibility.html#请求重定向与兼容日期)。

要在业务代码运行前要求访客登录、限制指定成员或允许机器调用，见 [Krun Access](/docs/guides/workers-access.html)。

## 可用的 binding

通过 `fetch(request, env)` 的 `env` 参数读取配置的 binding。只有实际配置并发布的 binding 才存在。

| binding | 代码中的用法 | 可用范围 |
| --- | --- | --- |
| 普通变量 | `env.NAME` | 字符串或 JSON 值；JSON 保持对象、数组、数字、布尔和 null 类型 |
| Secret | `env.API_TOKEN` | 字符串；通过控制台或 Wrangler 设置，不要写入源码 |
| 版本元数据 | `env.VERSION` | 配置后可读取 `id`、`tag`、`timestamp` |
| 静态资产 | `env.ASSETS.fetch(request)` | 读取当前版本打包的静态文件；需配置 `assets.binding` |
| R2 桶 | `env.BUCKET` | 需配置 `r2_buckets` 并绑定已启用的逻辑桶；方法见 [对象存储](/docs/guides/component-object-storage.html) |
| 服务绑定 | `env.SERVICE.fetch(request)` | 调用同一组织内目标 Worker 的默认或具名 HTTP 入口。Wrangler 使用 `services` 配置并跟随目标部署。 [Wrangler 配置兼容范围](/docs/guides/wrangler-configuration.html) |

这些名称只是示例，实际名称由项目或环境配置决定。

## Cache API

缓存的测试范围和未覆盖行为见 [Cloudflare 兼容性差异](/docs/guides/cloudflare-compatibility-gaps.html)。

可以使用 `caches.default`、`caches.open(name)` 和 cache 的 `put(request, response)`、`match(request)`、`delete(request)`。仅把缓存用于可丢失的加速数据：它是单个 runtime 进程内的有界缓存，重启或请求落到其他实例都可能 miss，`put` 成功也不保证实际存入。

缓存按组织、Worker、环境和名称隔离。传入 `new Request(url, { cf: { cacheKey: "catalog-v1" } })` 可为读、写和删除指定相同的缓存键。此键替代整个 URL，涉及用户数据时需自行区分用户。命中响应带 `CF-Cache-Status: HIT`。

支持常见 TTL、Vary、条件读取和带准确 Content-Length 的 Range。多段请求最多 16 段，带 Content-Encoding、超出段数或拼接后超过 4 MiB 时返回完整响应。`match` 支持 `ignoreSearch` 和 `ignoreVary`。不要依赖跨实例共享、全局清理、SWR 或 Cloudflare CDN 缓存。`put` 不接受非 GET、206 响应或 `Vary: *`。

## 构建和发布

支持 Wrangler 配置、JavaScript/TypeScript 模块、静态资产和已配置的自定义构建。在 **构建 → 部署项目** 选择 **Git 仓库** 或 **上传部署**。指南包含适用场景、控制台与 CLI 步骤，以及验证发布的方法。[部署项目](/docs/guides/deploy-project.html)

如需限定编码 Agent 的使用范围，参照 [Workers 代码兼容范围](/docs/guides/workers-runtime-compatibility.html)。

### 从构建记录查看生效版本

1. 打开 **工作空间 → Workers → 目标 Worker**，在 **环境管理** ① 选择目标环境。核对当前生效版本、流量占比和最近生效时间。
2. 进入 **构建** ②，查看表格左侧的 **部署版本** ③。构建记录由各环境共用，版本和流量随所选环境切换。
3. 同一制品对应的构建排在一起，组内每行都可以单独查看日志或发起发布。两个构建产物相同，表示生成了相同的部署包，上传的源码可能不同。若同一份代码使用不同的配置发布，请按版本 ID 区分，展开历史版本可以查看同组较早的记录。

[![① 选择环境，② 打开构建，③ 查看两次构建共用的当前版本与流量](/docs/screenshots/worker-builds/groups.png)](/docs/screenshots/worker-builds/groups.png)

使用支持 `build groups` 的 krun CLI。先用 `krun login` 登录，自动化任务可通过 `KRUN_TOKEN` 提供具备读取权限的凭证。将 `ORG_ID`、`WORKSPACE_ID`、`WORKER_ID` 分别替换为组织、工作空间和 Worker 的 ID。可使用 `krun org list`、`krun workspace list --mine` 和 `krun workers list --org ORG_ID --workspace WORKSPACE_ID` 查询。

```sh
krun build groups --org ORG_ID --workspace WORKSPACE_ID --worker WORKER_ID --env production
```

在 `items` 里查找包含目标构建 ID 的 `build_ids`，再将同组的 `version_ids` 与 `confirmed_version_id` 和 `traffic` 对照。结果只包含当前可见的构建和可关联的部署版本。发布已提交但还未确认时，控制台显示“生效中”，CLI 的 `activating` 为 `true`，暂不返回 `traffic`。灰度时按各版本的 `percentage` 核对流量分配，0% 的灰度版本仍可用于定向验证。

### 分页查看构建、发布和配置

在 **工作空间 → Workers → 目标 Worker** 选择环境。三个列表各自向服务端请求当前页，超过 10 条时显示图中橙框内的控件。默认每页 10 条，也可选 20、50 或 100 条。

1. 在 **构建 → 构建记录** 点击「下一页」。每次构建占一行。同一制品跨页时，每页都会显示关联的部署版本和流量，产物相同的次数按整组统计。

   ![构建记录右上角的每页条数和翻页按钮](/docs/screenshots/worker-builds/builds.png)

2. 在同一页下方的 **发布历史** 独立翻页，按生效时间查找要回滚的版本。切换环境会重置两个列表，构建记录仍由各环境共用。

   ![发布历史右上角的独立分页控件和行末的回滚按钮](/docs/screenshots/worker-builds/releases.png)

3. 在 **配置版本** 翻页会选中新一页的第一份配置。点击某份配置可查看与当前版本的差异。复制地址栏链接再次打开时，会直接显示所选配置所在页。

   ![配置历史上方的分页控件和选中的配置详情](/docs/screenshots/worker-builds/configs.png)

使用上文的 krun CLI 登录方式和 ID，凭证需要目标环境的 `worker.version.read` 权限。以下命令分别读取第 2 页，每页 10 条。

```sh
krun build list --org ORG_ID --workspace WORKSPACE_ID --worker WORKER_ID --env production --page 2 --per-page 10
krun workers environments history --org ORG_ID --workspace WORKSPACE_ID --worker WORKER_ID --env production --page 2 --per-page 10
krun workers configurations list --org ORG_ID --workspace WORKSPACE_ID --worker WORKER_ID --env production --page 2 --per-page 10
```

原生 API 的页码参数为 `page`（从 1 开始）和 `per_page`（1–200）。响应的 `items` 是本页记录，`total_count` 是符合条件的可见记录总数。翻页期间如果新增了记录，页内位置可能变化。

- 构建列表指定 `--env` 后按制品分组，显示该环境关联的版本。省略 `--env` 则按构建时间排序。用 `--artifact` 或 `--state succeeded` 可筛选制品或成功的构建。
- 配置列表使用 `--selected CONFIGURATION_ID` 直接定位配置所在页，响应中的 `page` 为实际页码。
- 如需按关键词搜索，改用游标分页。三条命令都支持 `--q`，可分别搜索构建 ID 或提交、发布版本 ID、配置名称。将上次响应的 `next_after` 作为下一次的 `--after`，保持环境和搜索条件一致。

```sh
krun build list --org ORG_ID --workspace WORKSPACE_ID --worker WORKER_ID --limit 10 --after CURSOR
```

页码分页与游标分页参数不能混用。省略所有分页和筛选参数时保留原有的全量返回行为。游标分页的原生 API 对应参数为 `limit`（1–200）、`after` 和 `q`。

### 灰度发布

同一个 Worker 环境可以让两个版本按百分比分担同一域名的流量。先保存候选版本，再从 0% 定向验证开始，确认后逐步加量。控制台、krun CLI 和 Wrangler 共用发布记录。[灰度发布操作指南](/docs/guides/workers-gradual-deployments.html)

发布后可以从 Worker 详情的「指标」页查看请求数、HTTP 5xx 比例和响应延迟，并比较不同环境及版本。操作步骤见 [Workers 观测](/docs/guides/workers-observability.html)。

## 查看配置传播

发布进度显示“部署已可用”后，展开同一发布操作下的“配置传播状态”。可用表示至少一个 Ready serving Pod
已经确认目标配置并在实际 serving Loader 中准备版本；它与所有成员的同步进度分别显示。

- **已应用**：已确认当前目标代次；**尚未缓存**：成员清单已确认，但该 Pod 尚未使用此目标，首次访问时冷读取。
- **待同步**：已缓存的配置较旧；**未知成员**：连接或新鲜证明缺失；**拒绝应用**：当前会话拒绝配置。
- 目标配置代次用于与服务端观测对照。只在成员清单已确认且无待同步、未知或拒绝成员时显示“当前成员已确认”。

![发布可用与传播状态分别显示，未知成员仍计入总数](/docs/images/workers-propagation-light.png)

深色与手机界面使用相同字段：

![深色主题中的配置传播状态](/docs/images/workers-propagation-dark.png)

![手机界面中的配置传播状态](/docs/images/workers-propagation-mobile.png)

控制面断连时，已加载路由、版本及依赖可继续服务，配置新鲜度会变为否。
新站点、缺失依赖与到期凭据的续签仍可能失败；进程重启不保证离线恢复。
固定版本地址不跟随默认发布，但仍受环境启停、placement 和地址有效期约束。
指定版本不存在或无权限时不会回退到默认版本。

```bash
krun deployments propagation --org TEAM --workspace WORKSPACE_ID --worker WORKER --env production
krun deployments propagation --org TEAM --workspace WORKSPACE_ID --worker WORKER --env production --wait --timeout 2m
```

## 命名配置版本

在 Worker 中选择环境并进入「配置版本」，可以从环境草稿或当前生效配置保存一份带名称、
说明的配置，例如“XXX 测试”。通过「复制并修改」创建新版本，普通变量、存储绑定和
Secret 引用一起保存；保存不会改变当前运行。

选择配置后点击「发布并生效」，复用当前代码制品并确认发布。恢复旧配置也使用当前代码；
要连同代码回滚，请使用「版本与流量」。首次部署需先完成一次构建，再选择该构建发布。
当前生效标记会在运行时确认后更新。非活动配置历史保留 30 天，当前和发布中的配置继续保留。

「环境管理 → 创建预览环境 → 新建预览默认配置」只决定之后新建 Preview 的初始值，已有环境各自独立。
这些控制台操作保持 Cloudflare Version、Deployment 和 Previews Base API 兼容。


## 删除 Worker

删除需要 `worker.delete` 权限。删除后环境和路由停止服务，其他 Worker 的服务绑定可能调用失败；资源清理由后台异步执行；应用域名上指向已删除 Worker 的路径保留并返回 410。已绑定的对象存储数据和其他共享资源保留。此操作不可撤销。路由传播需要时间，已有请求可能继续执行。

在控制台进入 **Workers → 目标 Worker**，点击 **删除 Worker** ①。弹窗显示该 Worker 的 ID，在输入框 ② 输入完整 ID，再点击 **确认删除**。删除失败时弹窗会显示原因，可检查权限后重试。

[![① Worker 详情中的删除入口](/docs/screenshots/worker-delete/01-entry.png)](/docs/screenshots/worker-delete/01-entry.png)

[![② 输入 Worker ID 确认删除](/docs/screenshots/worker-delete/02-confirm.png)](/docs/screenshots/worker-delete/02-confirm.png)

也可以使用 krun CLI。先登录并选择组织，或在命令中指定组织；将 `ORG_ID`、`WORKSPACE_ID`、`WORKER_ID` 替换为实际 ID（可通过 `krun org list`、`krun workspace list` 和 `krun workers list --org ORG_ID --workspace WORKSPACE_ID` 查询）：

```sh
krun workers delete --org ORG_ID --workspace WORKSPACE_ID --id WORKER_ID
```

CLI 命令直接执行删除，不会要求输入二次确认。删除后运行 `krun workers get --org ORG_ID --workspace WORKSPACE_ID --id WORKER_ID`，预期资源不存在。后台异步清理该 Worker 的构建 Job、Pod 和输入 Secret；共享的运行池、Service 和 HTTPRoute 不随单个 Worker 删除。
