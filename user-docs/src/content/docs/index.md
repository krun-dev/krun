---
title: Quick Start
description: 从编写 Worker 到构建、发布和验证，开始使用 krun。
sidebar:
  order: 0
---

krun 是一个自托管应用平台。它使用 Cloudflare 开源的 [workerd](https://github.com/cloudflare/workerd) 运行 Workers，并提供构建、发布、环境和资源管理。推荐用 Cloudflare 的 Wrangler 打包并发布，用 Cloudflare CLI（`cf`）查看版本和构建日志。

**我要建站**　[快速建站](/docs/guides/web-development.html) · [复制 AI 建站提示词](/docs/guides/agent/prompts.html) · [查看 Agent 开发流程](/docs/guides/agent/start.html)

## 适用场景

推荐将 krun Workers 用于轻量 HTTP API、请求处理和静态资产等工作。**不推荐将服务端渲染（SSR）作为主要应用模式，也不推荐运行 CPU 密集型业务**，例如大规模计算、视频转码或模型推理。页面优先采用静态构建，再通过 Worker API 获取需要的动态数据；计算密集型任务请选择适合该负载的独立计算服务，并按实际网络与权限配置接入。

## 从需求到运行

1. 明确应用要做什么、目标组织、工作空间和环境，选择已有项目或下面的最小示例。
2. 编写模块格式的 JavaScript / TypeScript Worker，按需要配置静态资源和 binding。先检查 [Workers 代码兼容范围](/docs/guides/workers-runtime-compatibility.html)；krun 只支持其中列出的能力。
3. 本地验证代码和构建，再选择 [Git 仓库或上传部署](/docs/guides/deploy-project.html)，或者用 [Wrangler](/docs/guides/cloudflare-workers.html)直接发布。
4. 在目标环境确认版本生效，访问应用并验证业务行为；检查构建日志、发布状态和 [Workers 观测](/docs/guides/workers-observability.html)。构建成功并不等于运行验证通过。

开始前需要团队提供控制台地址、组织及目标环境，并授予构建和发布权限。打开 [krun 控制台](/)登录并选择组织；看不到组织或资源时联系管理员。[组织与权限](/docs/guides/organizations.html)

## 1. 编写第一个 Worker

创建项目目录和 `src/index.js`：

```js
export default {
  async fetch(request) {
    const url = new URL(request.url);
    if (url.pathname === "/health") {
      return new Response("ok");
    }
    return new Response("Hello from krun!");
  },
};
```

在项目根目录创建 `wrangler.jsonc`。将 `name` 换成符合平台命名要求且未被占用的名称：

```jsonc
{
  "name": "hello-worker",
  "main": "src/index.js",
  "compatibility_date": "2026-09-28"
}
```

入口接收标准 `Request` 并返回 `Response`。需要资源时，通过 `fetch(request, env)` 的 `env` 读取实际配置的 binding。不要假设完整 Cloudflare 平台、任意 Node.js API 或默认公网出站可用；先查[运行时能力与限制](/docs/guides/component-workers.html)和 [Wrangler 配置兼容范围](/docs/guides/wrangler-configuration.html)。

## 2. 构建并发布

安装 Node.js 和 npm，在项目目录用已验证的 Wrangler 版本检查构建；此命令不会发布：

```sh
npx wrangler@4.173.1 deploy --dry-run --outdir ./dist
```

**推荐用 Wrangler 直接发布。** 按[连接 krun 兼容 API](/docs/guides/cloudflare-workers.html#1-准备账号)设置控制台 API 地址、工作空间 ID 和 API Key。已有工作空间 Key 时无需安装 krun CLI。先核对 Worker 名称和目标工作空间，确认有权发布到生产环境后再执行下面的命令。

```sh
: "${CLOUDFLARE_API_BASE_URL:?请先配置 krun 的 Cloudflare 兼容 API 地址}"
: "${CLOUDFLARE_ACCOUNT_ID:?缺少工作空间 ID}"
: "${CLOUDFLARE_API_TOKEN:?缺少工作空间 API Key}"
npx wrangler@4.173.1 deploy
```

Wrangler 会随代码提交项目配置中的绑定。使用 PostgreSQL 时，先[配置 Hyperdrive](/docs/guides/workers-hyperdrive.html)，确认预演输出包含 `DB`。如需平台构建，可选[控制台上传](/docs/guides/deploy-local-project.html)或 [Git 仓库](/docs/guides/git-repositories.html)，并在目标环境配置变量、Secret 和资源绑定。

## 3. 验证结果

用 [`cf workers versions list`](/docs/guides/cloudflare-workers.html#4-管理版本和预览)核对上传版本，运行 `npx wrangler@4.173.1 deployments status` 确认流量已切到目标版本。将下面的地址替换为发布结果中的 Worker 地址。

```sh
curl --fail --show-error https://replace-with-worker-host/health
```

预期返回 `ok`；还应访问应用的业务路径并验证实际需求。若失败，先检查构建日志、发布状态、域名和网络访问范围，再检查目标环境的变量及 binding。[验证发布](/docs/guides/deploy-project.html#验证发布) · [观测与日志](/docs/guides/workers-observability.html)

## 给编码 Agent

将[Agent 开发流程](/docs/guides/agent/start.md.txt)交给 Agent，附上你的需求和项目目录。流程会按任务指向开发、迁移、数据、测试和发布指南。只使用命令行管理资源时，参阅 [krun CLI 指南](/docs/guides/krun-cli.html)。
