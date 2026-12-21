---
title: 使用 Wrangler 部署 Workers
description: 使用 Cloudflare Wrangler 创建、构建和发布 Worker 到 krun。
sidebar:
  order: 2
---

krun 支持使用 Cloudflare Wrangler 部署模块格式的 JavaScript 和 TypeScript Worker。下面的示例使用已验证的 Wrangler 4.173.1，将 Worker 发布到 krun。

查看 Worker 实时日志、构建输出和日志专用 API Key 的创建步骤，见 [Workers 观测](/docs/guides/workers-observability.html#配置日志-cli)。

Wrangler 是 Cloudflare 提供的 Workers 开发和部署命令行工具；它读取项目的 Wrangler 配置并处理构建。本指南将 Wrangler 的 API 地址指向 krun，因此发布目标是 krun。krun CLI 是另一个工具，用于管理 krun 的组织、环境、对象存储和仓库构建发布；两者如何选择见[基础概念](/docs/guides/concepts.html#wrangler-和-krun-cli)。

**仅兼容本文列出的 Wrangler 用法和[组件文档](/docs/guides/component-workers.html)列出的 API；很多 Cloudflare API 和产品不支持。**

迁移已有项目时，先检查 [Wrangler 配置兼容范围](/docs/guides/wrangler-configuration.html)，确认配置文件、构建字段、binding 和环境配置是否适用于所选发布方式。

## 1. 准备账号

准备 Node.js、npm、krun CLI 和控制台地址。已有凭据时，确认目标工作空间 ID 和 Key 的权限。首次使用可运行 `krun login`，再用 `krun workspace list` 查找 `workspace_id`。如果列表为空，请组织管理员创建工作空间并邀请你加入。

控制台创建 Worker 时也要确认目标工作空间 ①。

![① 创建资源时选中的工作空间](../../../../../docs/images/workspace-resource-create.png)

把下面的工作空间 ID 和 Key 换成真实值。CI 通过密钥管理系统注入 Token。项目配置里如果有 `account_id`，它也应指向同一个工作空间。

```sh
export CLOUDFLARE_API_BASE_URL={{KRUN_ORIGIN}}/api/v1/cloudflare/client/v4
export CLOUDFLARE_ACCOUNT_ID=replace-with-workspace-id
export CLOUDFLARE_API_TOKEN=replace-with-krun-api-key
```

### 创建可部署的 API Key

工作空间管理员可以签发下面的机器 Key，用于首次创建和发布 Worker。运行前将 `ORG_ID` 和 `WORKSPACE_ID` 替换为目标组织和工作空间的 ID。仅更新已有 Worker 时，移除 `worker.create`，并把 `all_in_workspace: true` 换成 `ids: [WORKER_ID]`，限定到指定的 Worker。

```sh
cat > deploy-policy.yaml <<'EOF'
name: wrangler-deploy
expires_in: 86400
policy:
  schema_version: 1
  statements:
    - effect: allow
      resource: {kind: workspace, ids: [WORKSPACE_ID]}
      actions: [workspace.read, worker.list, worker.create, worker.hostname.read, worker.hostname.manage]
    - effect: allow
      resource: {kind: worker, all_in_workspace: true}
      actions: [worker.read, worker.update, worker.version.read, worker.version.create, worker.publish]
EOF
krun workspace-keys create --org ORG_ID --workspace WORKSPACE_ID --file deploy-policy.yaml
```

把只显示一次的 `key` 设为 `CLOUDFLARE_API_TOKEN`，请勿提交到代码仓库。工作空间 Key 要显式列出动作。组织级 Key 的通配符无法授权工作空间资源。

## 2. 创建 Workers 项目

创建目录和入口文件：

```sh
mkdir hello-worker
cd hello-worker
mkdir -p src
```

创建 `src/index.js`：

```js
export default {
  fetch() {
    return new Response("Hello from krun!");
  },
};
```

在项目根目录创建 `wrangler.jsonc`：

```jsonc
{
  "name": "hello-worker",
  "main": "src/index.js",
  "compatibility_date": "2026-09-28"
}
```

`name` 是全局唯一的 Worker 名称，使用小写字母、数字和连字符，并作为默认域名的前缀；首次发布会在 krun 中创建对应的 Worker。名称创建后不能修改，后续使用相同名称发布会更新该 Worker。

## 3. 构建并发布

先在项目目录中检查构建结果；此命令不会发布：

```sh
npx wrangler@4.173.1 deploy --dry-run --outdir ./dist
```

构建成功后发布：

```sh
npx wrangler@4.173.1 deploy
```

`deploy` 会再次构建、上传并部署 Worker。发布完成后，使用命令输出或 krun 控制台中的访问地址验证；地址使用 krun 配置的域名。

修改代码后再次运行 `deploy` 即可发布新版本。已有 Wrangler 项目也可以在项目目录中使用相同命令；配置文件中的入口和构建配置会交给 Wrangler 处理。

## 4. 管理版本和预览

如果希望先上传版本、稍后再发布：

```sh
npx wrangler@4.173.1 versions upload
# 将 VERSION_ID 替换为上传命令输出的版本 ID
npx wrangler@4.173.1 versions deploy VERSION_ID@100% --yes
```

上传版本不会改变当前生产流量；部署命令将流量全部切换到指定版本。

使用前面配置的环境变量，可以用 Wrangler 或 Cloudflare CLI 查询生产环境的已上传版本。将 `hello-worker` 换成自己的 Worker 名称，将 `VERSION_ID` 换成查询结果中的版本 ID。

```sh
npx wrangler@4.173.1 versions list
npx --yes --package=cf@1.1.0 cf workers versions list --worker-id hello-worker --page 1 --per-page 10
npx --yes --package=cf@1.1.0 cf workers versions get VERSION_ID --worker-id hello-worker
```

将下面的 `STABLE_VERSION` 和 `CANDIDATE_VERSION` 换成同一 Worker 的两个版本 ID：

```sh
npx wrangler@4.173.1 versions deploy "STABLE_VERSION@100%" "CANDIDATE_VERSION@0%" --yes
npx wrangler@4.173.1 versions deploy "STABLE_VERSION@95%" "CANDIDATE_VERSION@5%" --yes
npx wrangler@4.173.1 deployments status
```

控制台与两种 CLI 共用发布记录。0% 定向验证、会话分桶和回滚步骤见 [Workers 灰度发布](/docs/guides/workers-gradual-deployments.html)。

也可以创建独立预览，检查修改：

```sh
npx wrangler@4.173.1 preview --name my-preview
npx wrangler@4.173.1 preview delete --name my-preview
```

预览使用独立地址，不会替换生产部署。

## 5. 设置 Secret

在项目目录运行以下命令，按提示输入 Secret 值：

```sh
npx wrangler@4.173.1 secret put API_TOKEN
npx wrangler@4.173.1 secret list
```

Worker 可以通过 `env.API_TOKEN` 读取该值。Secret 更新会基于当前部署生成并发布新版本；如果已有尚未部署的新版本，请先处理该版本。

在平台已开放的 Zone 下，可以继续使用 Wrangler 的 `route`、`routes` 和 `custom_domain`。
见[应用域名与 Worker 自定义域名](/docs/guides/workers-hostnames.html#cloudflare-api-与-wrangler)。

## 6. 常见错误对照

Wrangler 的报错来自 krun 的 Cloudflare 兼容接口，错误码与平台语义的对应：

| Wrangler 报错 | 平台原因 | 处理 |
| --- | --- | --- |
| `code 10000 没有访问权限` | 使用了组织账号，或 Key 缺少所需权限 | 核对工作空间 ID 和 Key。已有 Worker 可用 `krun check --kind worker --id WORKER_ID --action worker.publish --env production` 验证策略 |
| `code 10007 资源不存在` | 目标 Worker 尚不存在，或当前身份无权访问该工作空间 | 运行 `krun workspace list`，核对 `CLOUDFLARE_ACCOUNT_ID` 和 Worker 名称 |
| `code 10021`（创建 R2 桶等资源） | 兼容接口不会按 `wrangler.jsonc` 自动创建桶等资源 | 先在 krun 创建资源并绑定，再把配置中的 `bucket_name` 指向实际桶名 |
| `HYPERDRIVE_NOT_CONFIGURED` | 控制面未配置 Workers 密钥环 | 请平台管理员配置 Workers 密钥环 |

## 7. 无浏览器自动化部署（Agent / CI）

Wrangler 路径天然适合无人值守：API Key 鉴权不经过浏览器。示例仓库已含全部 `wrangler.jsonc`，克隆后逐目录执行：

```sh
git clone --depth 1 https://github.com/krun-dev/krun-examples.git
cd krun-examples/examples/hono
npm ci
npx wrangler@4.173.1 deploy
```

需要 R2、Hyperdrive 绑定的示例，按各示例页先创建资源、更新环境绑定并把配置中的桶名/配置 ID 改为实际值。CI 中把 `CLOUDFLARE_API_BASE_URL`、`CLOUDFLARE_ACCOUNT_ID`、`CLOUDFLARE_API_TOKEN` 设为环境变量即可；`krun` CLI 侧可用 `KRUN_ENDPOINT` + `KRUN_TOKEN` 免交互执行资源管理命令。

每篇文档都可以直接抓取 Markdown 原文（页面顶部「复制 Markdown」即来自该端点）：在页面 URL 后加 `.md.txt`，例如 `{{KRUN_ORIGIN}}/docs/guides/cloudflare-workers.md.txt`。`{{KRUN_ORIGIN}}` 占位符替换为控制台 origin。给编码 Agent 的入口清单见 [Workers 代码兼容范围](/docs/guides/workers-runtime-compatibility.html#给编码-agent-的列表)。

## 使用仓库构建

也可以在 krun 控制台的 Workers 页面创建 Worker、连接 Git 仓库，然后构建并发布。仓库需要包含 Wrangler 配置及一个 npm、pnpm、Yarn 或 Bun 锁文件。平台按仓库配置执行构建；构建成功后，在控制台选择产物和目标环境发布。

可以从 [Worker 示例部署指南](/docs/guides/worker-examples.html) 开始，按照纯静态小站、Hono、Astro 和对象存储示例了解完整流程。纯静态示例仅声明 `assets`，无需编写 Worker 入口。

Wrangler 配置的用法可参考 [Cloudflare 官方文档](https://developers.cloudflare.com/workers/wrangler/configuration/)；自定义构建命令可配置在 `build.command` 中，详见 [Custom builds](https://developers.cloudflare.com/workers/wrangler/custom-builds/)。

编写 Workers 代码时，参照 [Workers 代码兼容范围](/docs/guides/workers-runtime-compatibility.html) 选择可用 binding 和方法。
