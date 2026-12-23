---
title: 使用 Cloudflare 兼容 API 发布 Workers
description: 核对工作空间，用 curl 或 Wrangler 发布 Worker 到 krun，查询部署版本并验证响应。
sidebar:
  order: 2
---

krun 提供 Cloudflare Workers 兼容 API。下面用同一个 HTTP Worker 演示两种调用方式。单个 JavaScript 模块可以直接用 curl 上传。TypeScript、多模块、静态资源或带绑定的项目建议用 Wrangler 打包。

迁移已有应用时，先核对 [Wrangler 配置兼容范围](/docs/guides/wrangler-configuration.html)和 [Workers 支持的 API](/docs/guides/component-workers.html)。实时日志和日志专用 Key 见 [Workers 观测](/docs/guides/workers-observability.html#配置日志-cli)。

## 1. 准备账号

准备目标控制台地址、curl 和 jq。使用 Wrangler 时还需 Node.js 和 npm。若还要运行下文的 `cf@1.1.0`，使用满足其 engines 的 Node.js（例如 24.22.0 至 24.x）。可用 `node -v` 和 `npm view cf@1.1.0 engines` 核对。账号查询与签发 Key 的示例使用 [krun CLI](/docs/guides/krun-cli.html)。已有凭据时，确认目标工作空间 ID 和 Key 的权限。首次使用可运行 `krun login`，再用 `krun workspace list` 查找 `workspace_id`。如果列表为空，请组织管理员创建工作空间并邀请你加入。

控制台创建 Worker 时也要确认目标工作空间 ①。

![① 创建资源时选中的工作空间](/docs/images/workspace-resource-create.png)

把下面的工作空间 ID 换成真实值。通过密钥管理系统注入环境变量 `CLOUDFLARE_API_TOKEN`，没有 Key 时先完成下一节。项目配置里如果有 `account_id`，它也应指向同一个工作空间。

```sh
export CLOUDFLARE_API_BASE_URL={{KRUN_ORIGIN}}/api/v1/cloudflare/client/v4
export CLOUDFLARE_ACCOUNT_ID=replace-with-workspace-id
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

### 核对 API 目标

在同一个终端中执行后续步骤。确认 API 地址是目标控制台的兼容接口。`GET /accounts` 在没有可见工作空间时可能返回组织，不能直接使用第一项。下面检查工作空间 ID 并显示名称。检查失败时先核对地址、工作空间与授权。

```sh
set -eu
: "${CLOUDFLARE_API_BASE_URL:?missing API base URL}"
: "${CLOUDFLARE_API_TOKEN:?missing workspace API key}"
: "${CLOUDFLARE_ACCOUNT_ID:?missing workspace ID}"
printf '%s\n' "$CLOUDFLARE_ACCOUNT_ID" | grep -Eq '^ws-[0-9a-f]{24}$'
ACCOUNT_URL="$CLOUDFLARE_API_BASE_URL/accounts/$CLOUDFLARE_ACCOUNT_ID"
curl -fsS "$ACCOUNT_URL" -H "Authorization: Bearer $CLOUDFLARE_API_TOKEN" |
  jq -e --arg id "$CLOUDFLARE_ACCOUNT_ID" 'select(.success and .result.id == $id) | .result | {id, name}'
```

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

把 `hello-worker` 换成全局唯一的名称。名称由小写字母、数字和连字符组成，也是默认域名的前缀。首次发布会创建 Worker，后续同名发布会更新已有 Worker。创建后无法改名。

## 3. 构建并发布

以下两种方式**只执行一种**。它们都会发布到生产环境。将 `WORKER_NAME` 设为上面配置中的名称，先检查工作空间内是否有可见的同名 Worker。返回的 `tag` 是 Worker ID。若要更新已有 Worker 却查不到它，先检查权限和工作空间。

```sh
WORKER_NAME=hello-worker
SCRIPT_URL="$ACCOUNT_URL/workers/scripts/$WORKER_NAME"
curl -fsS "$ACCOUNT_URL/workers/scripts" -H "Authorization: Bearer $CLOUDFLARE_API_TOKEN" |
  jq -e --arg name "$WORKER_NAME" 'select(.success) | [.result[] | select(.id == $name) | {id, tag}]'
```

### 直接调用 Workers API

首次发布上面的单文件示例时，使用 `PUT /accounts/{account_id}/workers/scripts/{script}`。表单里的 `main_module` 与文件字段名一致。此示例没有配置绑定或静态资源，请勿直接套用于已有业务。

```sh
curl -fsS -X PUT "$SCRIPT_URL" \
  -H "Authorization: Bearer $CLOUDFLARE_API_TOKEN" \
  -F 'metadata={"main_module":"index.js","compatibility_date":"2026-09-28"};type=application/json' \
  -F 'index.js=@src/index.js;type=application/javascript+module' |
  jq -e 'select(.success and .result.version_id) | .result | {version_id, urls}'
```

### 使用 Wrangler

在项目根目录预演打包，检查 `dist` 下的产物。

```sh
npx wrangler@4.173.1 deploy --dry-run --outdir ./dist
```

确认工作空间、配置文件和入口无误后执行发布。Wrangler 会重新构建，并调用上面配置的兼容 API。

```sh
: "${CLOUDFLARE_API_BASE_URL:?missing API base URL}"
: "${CLOUDFLARE_ACCOUNT_ID:?missing workspace ID}"
: "${CLOUDFLARE_API_TOKEN:?missing workspace API key}"
npx wrangler@4.173.1 deploy --name "${WORKER_NAME:?missing Worker name}"
```

### 验证生产部署

查询最近一次已提交的部署。若发布请求超时，先核对记录，避免重复提交。

```sh
curl -fsS "$SCRIPT_URL/deployments" \
  -H "Authorization: Bearer $CLOUDFLARE_API_TOKEN" |
  jq -e 'select(.success) | .result.deployments[0] | select(.) | {id, created_on, versions}'
```

确认 `versions` 中的 `version_id` 与发布结果一致，单版本全量发布时 `percentage` 应为 `100`。用发布结果中的实际访问地址设置 `WORKER_URL`，验证示例返回 HTTP 200 和预期正文。

```sh
: "${WORKER_URL:?missing Worker URL}"
test "$(curl -sS -o /dev/null -w '%{http_code}' "$WORKER_URL")" = 200
test "$(curl -fsS "$WORKER_URL")" = 'Hello from krun!'
```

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

控制台与兼容 API 共用发布记录。0% 定向验证、会话分桶和回滚步骤见 [Workers 灰度发布](/docs/guides/workers-gradual-deployments.html)。

也可以创建独立预览。Wrangler 4.173.1 要求在 `wrangler.jsonc` 顶层声明 `previews`。如果报 ``Your Wrangler configuration is missing a `previews` block``，请补充这个字段。本文的最小项目没有预览绑定，可以使用空对象。

```jsonc
{
  "name": "hello-worker",
  "main": "src/index.js",
  "compatibility_date": "2026-09-28",
  "previews": {}
}
```

保留项目实际的 Worker 名称。如果已设置预览默认配置，请核对 Wrangler 提示的绑定和变量后填入 `previews`。创建预览后先访问返回的预览地址，确认响应为 `Hello from krun!`，再执行删除命令。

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
| `code 10000 没有访问权限` | 使用了组织账号，或 Key 缺少所需权限 | 核对工作空间 ID 和 Key。已有 Worker 可用 `krun check --kind worker --id ORG_ID/workspaces/WORKSPACE_ID/workers/WORKER_ID --action worker.publish --env production` 验证策略 |
| `code 10007 资源不存在` | 目标 Worker 尚不存在，或当前身份无权访问该工作空间 | 运行 `krun workspace list`，核对 `CLOUDFLARE_ACCOUNT_ID` 和 Worker 名称 |
| `code 10021`（创建 R2 桶等资源） | 兼容接口不会按 `wrangler.jsonc` 自动创建桶等资源 | 先在 krun 创建资源并绑定，再把配置中的 `bucket_name` 指向实际桶名 |
| `HYPERDRIVE_NOT_CONFIGURED` | 控制面未配置 Workers 密钥环 | 请平台管理员配置 Workers 密钥环 |

## 7. 无浏览器自动化部署（Agent / CI）

在 CI 的密钥配置中注入 `CLOUDFLARE_API_TOKEN`，按[准备账号](#1-准备账号)设置 API 地址和工作空间 ID，执行目标核对命令。检出要发布的提交，进入项目目录，按锁文件安装依赖并运行测试。核对 Wrangler 配置中的名称、资源 ID 和绑定后，按[构建并发布](#3-构建并发布)发布并验证业务响应。

每篇文档都可以直接抓取 Markdown 原文（页面顶部「复制 Markdown」即来自该端点）：将页面 URL 末尾的 `.html` 替换为 `.md.txt`，例如 `{{KRUN_ORIGIN}}/docs/guides/cloudflare-workers.md.txt`。`{{KRUN_ORIGIN}}` 占位符替换为控制台 origin。给编码 Agent 的入口清单见 [Workers 代码兼容范围](/docs/guides/workers-runtime-compatibility.html#给编码-agent-的列表)。

## 更多示例

可以从 [Worker 示例部署指南](/docs/guides/worker-examples.html) 开始，按照纯静态小站、Hono、Astro 和对象存储示例了解完整流程。纯静态示例仅声明 `assets`，无需编写 Worker 入口。

Wrangler 配置的用法可参考 [Cloudflare 官方文档](https://developers.cloudflare.com/workers/wrangler/configuration/)；自定义构建命令可配置在 `build.command` 中，详见 [Custom builds](https://developers.cloudflare.com/workers/wrangler/custom-builds/)。

编写 Workers 代码时，参照 [Workers 代码兼容范围](/docs/guides/workers-runtime-compatibility.html) 选择可用 binding 和方法。
