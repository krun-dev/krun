---
title: Wrangler 配置兼容范围
description: krun 支持的 Wrangler 配置文件、构建字段、静态资产及部署配置边界。
---

krun 支持项目中的 `wrangler.jsonc`、`wrangler.json` 和 `wrangler.toml`，但只对本页列出的能力提供支持。配置能被 Wrangler 读取、项目能构建成功，都不代表其中的 Cloudflare 产品配置会在 krun 生效。当前构建器和部署验证使用 Wrangler **4.173.1**。

Wrangler 是 Cloudflare 的 Workers 开发和部署工具；krun CLI 是管理 krun 的独立工具。两者及其发布路径的区别见[基础概念](/docs/guides/concepts.html#wrangler-和-krun-cli)。

## 配置文件与项目目录

本地上传和仓库构建都在选定的项目根目录查找配置，顺序为 `wrangler.jsonc` → `wrangler.json` → `wrangler.toml`，使用第一个找到的文件。JSONC 支持注释和尾逗号，TOML 支持相应表与数组写法。[部署本地项目](/docs/guides/deploy-local-project.html)

`main` 和静态资产路径必须留在项目目录内；符号链接和越界路径会被拒绝。monorepo 应把项目目录指向包含 Wrangler 配置和构建输入的子目录，不能依赖该目录外的源码或 workspace 包。

支持已经配置好的 Cloudflare Vite plugin 或框架 adapter。构建时生成的 `.wrangler/deploy/config.json` 可以指向项目目录内的最终配置，但不支持其中的额外 `auxiliaryWorkers`。仓库中已有的 `.wrangler`、`node_modules` 会被排除并重新生成。

## 构建配置

以下字段用于生成 Worker 模块和静态资产，适用于本地项目上传、仓库构建和 Wrangler 直接部署。

| 字段 | 支持范围 |
| --- | --- |
| `main` | 模块格式的 JavaScript、JSX、TypeScript、TSX 入口；入口文件可由构建生成。最终主模块必须是 ESM，提供 `fetch` handler |
| `compatibility_date` | 当前接受 `2021-11-02` 至 `2026-12-25`（含首尾）。省略时平台默认使用 `2026-09-28` |
| `compatibility_flags` | 传入固定的 workerd 运行时，支持 `nodejs_compat`；最多 32 个、不重复。具体 flag 必须由运行时支持，不能据此假设完整 Node.js 或任意 npm 包可用 |
| `build.command` | 支持自定义构建；仓库构建有此命令时由 Wrangler 执行，否则有 `package.json` 的 `scripts.build` 时先执行该脚本 |
| `rules` | 支持 `type`、`globs`、`fallthrough`；类型为 `ESModule`、`CommonJS`、`Text`、`Data`、`CompiledWasm`。CommonJS 可作为依赖模块，不能作为主入口 |
| `find_additional_modules`、`base_dir`、`preserve_file_names` | 交给 Wrangler 收集额外模块和处理模块路径，产物仍须通过平台模块类型、路径和大小校验 |
| `no_bundle` | 支持已准备好的模块树，依赖必须能随产物加载 |
| `upload_source_maps` | 为 `true` 时收集输出中的 source map；不代表接入 Cloudflare 的调试或观测服务 |
| `assets` | 支持下表中的静态资产配置，也支持只有资产、没有 `main` 的项目 |

仓库与本地上传构建支持 npm、pnpm、Yarn 或 Bun 依赖安装：项目根目录存在单个锁文件时执行锁定安装（`npm ci` / `--frozen-lockfile` / `--immutable`）；若存在依赖或 `scripts.build` 但未提交锁文件，构建器会记录警告并按 `package.json` 的 `packageManager`（缺省为 npm）回退到非锁定安装，与 Cloudflare Workers Builds 保持一致。为保证可复现构建，仍建议提交唯一包管理器的锁文件；同时存在多个锁文件或 `packageManager` 与锁文件不匹配会被前置拒绝。构建器使用平台固定的工具版本。构建脚本应只生成产物，不执行登录、部署或资源创建命令；构建环境不提供 Cloudflare 凭据。

仓库构建的兼容日期和 flags 优先使用显式构建参数，否则读取初始 Wrangler 配置，再使用平台默认值。Vite 或 adapter 生成的最终配置不能覆盖已经固定的构建参数。

## 静态资产配置

| 字段或文件 | 支持范围 |
| --- | --- |
| `assets.directory` | 项目目录内的相对路径；支持构建时生成。Vite 项目初始配置可只声明 binding，但最终必须生成资产目录 |
| `assets.binding` | 注入指定名称的资产 binding，例如 `env.ASSETS.fetch(request)`；不能使用平台保留名称或 `KRUN_` 前缀 |
| `assets.run_worker_first` | 支持 `true`、`false` 或路径模式数组。数组最多 16 项，每项最多 128 字符；支持末尾 `*` 和 `!` 排除模式，不支持任意 glob |
| `assets.not_found_handling` | `none`、`single-page-application`（导航回退）、`404-page`（自定义 404） |
| `assets.html_handling` | `none`、`auto-trailing-slash`、`force-trailing-slash`、`drop-trailing-slash` |
| `assets.base_path` | 支持静态资产访问前缀 |
| `.assetsignore` | 放在资产目录内，构建打包时排除匹配文件 |
| `_headers`、`_redirects` | 放在资产目录内，随版本冻结，仅作用于静态响应。支持响应头规则、301/302/303/307/308 重定向和站内 200 重写，不代理外部站点 |

### 导航回退

配置 `single-page-application` 或 `404-page` 且未命中文件时，自 `2025-04-01` 起，`Sec-Fetch-Mode: navigate` 导航请求默认优先走静态回退。较早日期可加 `assets_navigation_prefers_asset_serving` 开启，较新日期可加 `assets_navigation_has_no_effect` 关闭，两个 flag 互斥。命中 `run_worker_first` 的请求仍交给 Worker。纯静态项目、显式资产绑定以及路径列表未交给 Worker 的路径保留原有回退规则。

## krun 构建与 Wrangler 部署的区别

上传项目和连接仓库都由 krun 构建器生成代码、模块、兼容参数和静态资产，运行配置在目标 krun 环境设置。Wrangler 直接部署时可以从项目配置中提交下表支持的绑定。

| 配置 | krun 构建（本地上传或仓库） | Wrangler 直接部署到 krun |
| --- | --- | --- |
| `name` | 不据此创建或切换 krun Worker；目标是控制台选择的 Worker | 作为工作空间内的 Script 名称，首次发布创建对应 Worker，同名后续发布更新它 |
| `account_id` | 不据此选择 krun 组织；使用当前控制台组织 | 使用 krun 工作空间 ID，也可通过 `CLOUDFLARE_ACCOUNT_ID` 设置 |
| `vars` | 不自动注入运行环境；在 krun 目标环境中配置变量 | 支持字符串和 JSON 值，随 Version 冻结 |
| `r2_buckets` | 不自动创建桶或绑定；在 krun 创建逻辑桶并配置目标环境的 R2 binding | 支持 `binding`、`bucket_name`，引用同工作空间已启用的逻辑桶；不支持非 `default` 的 jurisdiction |
| `hyperdrive` | 在目标环境添加数据库绑定 | 支持 `binding` 和 `id`，引用同工作空间的 [PostgreSQL 或 MySQL 配置](/docs/guides/workers-hyperdrive.html) |
| `services` | 在环境草稿配置目标服务，可固定版本 | 支持 `binding`、`service`、`environment` 和可选的 `entrypoint`，通过 HTTP 跟随同工作空间目标 Worker 的部署 |
| `version_metadata.binding` | 在 krun 目标环境中配置版本元数据 binding | 支持注入 `id`、`tag`、`timestamp` |
| `env.<name>` | 构建读取 Wrangler 顶层配置，运行配置来自选定的 krun 环境 | `--env` 由 Wrangler 解析，生成的不同 Script 名称对应不同 krun Worker |
| `keep_vars` / `--keep-vars` | 不作为仓库产物配置导入 | 支持保留未提交的普通变量，同名新值仍覆盖；普通上传默认替换变量 |
| `route`、`routes`、`custom_domain`、`zone_name`、`zone_id` | 在 Worker 详情绑定自定义域名，或在组织的应用域名页配置路径 | 使用平台开放的 Zone，见 [应用域名与 Worker 自定义域名](/docs/guides/workers-hostnames.html) |
| `workers_dev`、`preview_urls` | 不由 krun 构建处理 | 分别控制默认生产地址和平台后缀上的 Preview、Version URL。自定义域名 Preview 单独由 `previews_enabled` 控制 |

### 发布前核对绑定

在 Worker 详情的「构建」里点击成功构建的「发布」，选择目标环境，查看「Wrangler 配置预检」。下图缺少 `ORDERS`。进入「配置」→「管理环境草稿」补齐绑定，保存后重新打开发布窗口。

[![预检框选了缺少的服务绑定](/docs/screenshots/workers-cf/preflight.png)](/docs/screenshots/workers-cf/preflight.png)

用已登录的 krun CLI 执行下列命令。将 `ORG_ID`、`WORKSPACE_ID`、`WORKER_ID`、`BUILD_ID` 替换为组织、工作空间、Worker 和成功构建的 ID，`SCRIPT_NAME` 为 Worker 定位符。

~~~sh
krun workers preflight --org ORG_ID --workspace WORKSPACE_ID --worker WORKER_ID --build BUILD_ID --env production
~~~

构建器从最终配置提取名称、类型和服务入口名，不复制变量值或资源 ID。预检比对 `vars`（可用同名 Secret）、R2、Hyperdrive、服务和版本元数据。服务入口不一致（`mismatch`）、`missing` 或已识别的 `unsupported`（如 KV、D1、Queues、Durable Objects 和定时触发器）会阻止发布，CLI 返回非零。发布控制器还会核对冻结版本。`env` 分段提示 `manual`，请自行核对映射。旧构建可能没有清单，请重新构建。通过检查只说明声明的名称、类型和入口匹配，仍需验证目标资源、权限与实际请求。

### 脚本设置

进入 Worker「配置」→「脚本标签与日志采样」，每行填写一个标签，勾选采集并指定 0 到 1 的采样率，点击「保存脚本设置」。例如 `0.25` 表示对约四分之一的调用采集日志。此设置随运行配置传播，作用于所有环境，版本回滚不恢复它。

[![框选日志采样率输入框](/docs/screenshots/workers-cf/settings.png)](/docs/screenshots/workers-cf/settings.png)

~~~sh
printf '%s\n' '{"tags":["team:orders"],"observability":{"enabled":true,"head_sampling_rate":0.25}}' > settings.json
krun workers script-settings patch SCRIPT_NAME --org ORG_ID --workspace WORKSPACE_ID --file settings.json
krun workers script-settings get SCRIPT_NAME --org ORG_ID --workspace WORKSPACE_ID
~~~

省略字段保留原值，`tags: []` 清空标签。`observability.logs.enabled` 与 `observability.logs.head_sampling_rate` 优先于外层同名字段。Wrangler 的部分部署流程会提交 `enabled: false`，如需日志，请在项目中明确设置 `observability.enabled` 并在发布后读回。仓库构建不会自动修改脚本设置。

### 具名 HTTP 服务入口

先在目标 Worker 发布一个带 `fetch` 的具名导出，例如 `export class Billing extends WorkerEntrypoint`。在来源 Worker 的「配置」→「管理环境草稿」→「添加服务绑定」中填入 `ORDERS`、目标定位符 `orders`、环境 `production` 和入口 `Billing`，保存后发布来源 Worker。入口留空调用默认导出。源代码仍调用 `env.ORDERS.fetch(request)`。目标必须实际导出对应名称，调用时才会验证该导出。跨 Worker 暂只支持 HTTP。

[![框选服务绑定的 HTTP 入口](/docs/screenshots/workers-cf/service.png)](/docs/screenshots/workers-cf/service.png)

下面的命令会**替换该环境的所有服务绑定**，执行前请将要保留的绑定一并写入文件。固定版本可在对应项添加 `version_id`。

~~~sh
printf '%s\n' '{"ORDERS":{"service":"orders","environment":"production","entrypoint":"Billing"}}' > services.json
krun workers environments update --org ORG_ID --workspace WORKSPACE_ID --worker WORKER_ID --env production --service-bindings-file services.json
~~~

Wrangler 直接部署时在 `wrangler.jsonc` 中加入 `"services": [{"binding":"ORDERS","service":"orders","environment":"production","entrypoint":"Billing"}]`，再执行 `wrangler deploy`。

带 `services` 发布时若返回 HTTP 403（兼容 API 错误码 `10000`），请检查发布身份是否对目标 Worker 有 `worker.invoke`。
工作空间 API Key 目前不支持此动作，直接加入策略会返回 `POLICY_INVALID`。
可由具备目标调用权限和源 Worker 更新权限的成员使用登录会话，通过 krun 原生 API 配置绑定。
发布后请求源 Worker，确认能收到目标 Worker 的响应。

### 混用原生服务绑定与 Wrangler

`wrangler deploy` 和 `wrangler versions upload` 未提交任何 `service` 绑定时，会保留该环境已有的服务绑定、固定版本和原授权人。调用时仍检查原授权人是否拥有 `worker.invoke`。同名普通变量不能覆盖服务绑定。提交一个或多个 `services` 时，Wrangler 默认用这份列表替换原有服务绑定，发布者须有各目标的调用权限。`--keep-vars` 只保留普通变量。

要移除最后一个绑定，不能只删除配置文件中的 `services`。请有权限的成员通过环境 API 显式更新并重新发布。下面的例子只移除生产环境的 `SVC`，其余绑定保留。准备 jq、krun CLI、成员登录会话，设置组织 ID `ORG_ID`、工作空间 ID `WORKSPACE_ID` 和源 Worker ID `WORKER_ID`。先核对目标，确保代码已不再使用 `SVC`。

```sh
set -eu
: "${ORG_ID:?组织 ID}" "${WORKSPACE_ID:?工作空间 ID}" "${WORKER_ID:?源 Worker ID}"
envs="/api/v1/orgs/$ORG_ID/workspaces/$WORKSPACE_ID/workers/$WORKER_ID/environments"
tmp=$(mktemp -d)
patch="$tmp/bindings.yaml"
trap 'rm -f "$patch" && rmdir "$tmp"' EXIT
krun api --method GET --path "$envs" |
  jq -e '.items[] | select(.name == "production" and .service_bindings.SVC != null) |
    {expected_revision: .configuration_revision,
     service_bindings: (.service_bindings | del(.SVC) | map_values(del(.granted_by)))}' > "$patch"
krun api --method PATCH --path "$envs/production" --file "$patch" |
  jq -e '.service_bindings.SVC == null'
```

只剩一个绑定时，上述请求会提交 `"service_bindings": {}`。HTTP 409 `REVISION_CONFLICT` 表示配置已变化，重新读取后再修改。确认项目配置也已移除 `SVC`，按[发布步骤](/docs/guides/cloudflare-workers.html)发布新版本。已发布的旧版本仍使用自己的绑定快照。

Secret 通过 krun 控制台或 `wrangler secret put` 设置，不写入配置或源码。仓库构建会拒绝 `.dev.vars`、`.env` 等本地凭据文件，它们不能作为生产 Secret 的来源。

## 不支持的配置能力

| 配置或能力 | 当前边界与替代方式 |
| --- | --- |
| `kv_namespaces`、`d1_databases`、`durable_objects`、`queues` | 不支持相应 binding；构建能保留类导出不代表提供 Durable Objects 服务 |
| `triggers.crons` | 不支持定时触发器，Worker 当前以 HTTP 请求入口运行 |
| `tail_consumers`、Logpush、Traces | 不支持启用这些服务。脚本日志开关和采样率见下文 |
| Python、Rust 构建、legacy Service Worker、Containers | 不在当前模块 Worker 构建与运行范围内 |

未列出的字段不构成支持承诺：部分字段会被 Wrangler 读取，但不会进入 krun 产物或运行配置；不支持的 binding 在兼容上传接口会返回错误。不要仅凭配置未报错判断能力已经生效。

## 仓库构建示例

下面的配置可用于 TypeScript Worker 加静态资产项目；需提供 `src/index.ts` 和非空的 `public/` 目录。需要 npm 依赖时建议同时提交锁文件以获得可复现构建。

```jsonc
{
  "name": "hello-worker",
  "main": "src/index.ts",
  "compatibility_date": "2026-09-28",
  "assets": {
    "directory": "./public",
    "binding": "ASSETS",
    "run_worker_first": ["/api/*"],
    "not_found_handling": "single-page-application"
  }
}
```

这里的 `/api/*` 是业务 Worker 内的请求匹配规则。仓库构建的目标 Worker、发布环境、变量、Secret 和 R2 binding 仍在 krun 中选择或配置。

### 验证单页应用的子路由

设置 `single-page-application` 后，未命中静态文件的请求按以下规则决定是否回退到资产根目录的 `index.html`：命中 `run_worker_first` 的路径优先交给 Worker；纯静态项目、配置了 `run_worker_first` 路径数组时的其余路径、以及显式调用 `env.ASSETS.fetch(request)` 都会直接回退到 `index.html`，不要求导航头；有 Worker 入口且未配置 `run_worker_first` 路径数组时，在启用导航回退时，只有带 `Sec-Fetch-Mode: navigate` 的浏览器导航请求会触发回退，普通 curl 或程序 fetch 会交给 Worker 处理。

对使用上例配置、未启用访问控制的站点，将 `WORKER_URL` 设为实际访问地址。在项目根目录验证一个不存在的子路由，预期 HTTP 200 且正文与首页一致。

```sh
set -eu
: "${WORKER_URL:?站点地址}"
body=$(mktemp)
trap 'rm -f "$body"' EXIT
test "$(curl -sS -H 'Sec-Fetch-Mode: navigate' -o "$body" -w '%{http_code}' "${WORKER_URL%/}/some/spa/route")" = 200
cmp public/index.html "$body"
```

若仍返回 404，检查发布产物是否包含首页、路径是否命中 Worker 优先规则，以及代理是否转发了导航头。

只发布静态资源时可以省略 `main`，仅配置 `assets.directory`。完整的 HTML / CSS / SVG 项目见 [静态页面示例](/docs/guides/examples-static-site.html)，无需编写 Worker 入口或配置 binding。

部署步骤见 [使用 Cloudflare 兼容 API 发布 Workers](/docs/guides/cloudflare-workers.html)，运行 API 及网络限制见 [Workers 代码兼容范围](/docs/guides/workers-runtime-compatibility.html)和[对象存储](/docs/guides/component-object-storage.html)。
