---
title: Quick Start
description: 从编写 Worker 到构建、发布和验证，开始使用 krun。
sidebar:
  order: 0
---

krun 是一个自托管应用平台。它使用 Cloudflare 开源的 [workerd](https://github.com/cloudflare/workerd) 运行 Workers，并提供构建、发布、环境和资源管理。你可以用控制台部署，也可以使用官方 Wrangler 将代码直接发布到 krun。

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

选择一种发布路径：

- **krun CLI**：用登录会话选择工作空间，执行 `krun deploy --path` 上传目录或 ZIP，验证版本和响应。[原生 CLI 首次发布](/docs/guides/agent/cli-quickstart.html)
- **控制台上传**：在 Workers 中创建 Worker，选择目标环境，打开 **构建 → 部署项目 → 上传部署**，上传项目目录或 ZIP，构建成功后确认发布。[上传部署步骤](/docs/guides/deploy-local-project.html)
- **Git 仓库**：将项目提交到仓库，在控制台连接仓库并选择项目目录和 ref，构建后发布。项目有依赖时提交锁文件。[仓库构建步骤](/docs/guides/git-repositories.html)
- **Wrangler / CI**：准备控制台地址、工作空间 ID（`CLOUDFLARE_ACCOUNT_ID`）和有发布权限的 API Key，配置兼容 API 后运行 `npx wrangler@4.173.1 deploy`。[连接及部署步骤](/docs/guides/cloudflare-workers.html)

控制台仓库构建的变量、Secret 和资源绑定在目标环境配置；不要假设仓库配置会创建资源或自动导入这些设置。凭据不写入代码仓库。

## 3. 验证结果

在控制台目标环境的 **版本与流量** 确认新版本已生效，复制该环境的访问地址，替换下面的占位地址：

```sh
curl --fail --show-error https://replace-with-worker-host/health
```

预期返回 `ok`；还应访问应用的业务路径并验证实际需求。若失败，先检查构建日志、发布状态、域名和网络访问范围，再检查目标环境的变量及 binding。[验证发布](/docs/guides/deploy-project.html#验证发布) · [观测与日志](/docs/guides/workers-observability.html)

## 给编码 Agent

可以把本页的「复制 Markdown」结果交给 Agent，并附上任务、项目路径、目标组织、工作空间和环境。原文地址为 `{{KRUN_ORIGIN}}/docs/index.md.txt`；链接中的 `{{KRUN_ORIGIN}}` 需替换为控制台 origin。

Agent 应先检查现有代码、项目配置和测试，按任务读取下列资料；遵循已有项目约定，完成实现和适当测试，并报告验证结果。发布需要明确目标和适当权限；无法取得凭据或访问环境时，说明阻塞和已完成的本地验证，不要索取密码或把密钥写入仓库。

| 任务 | 应读取的 Markdown 原文 |
| --- | --- |
| 用 krun CLI 操作 | [从登录到验收](/docs/guides/agent/cli-quickstart.md.txt) · [资源 ID 对照](/docs/guides/agent/resource-model.md.txt) · [常用操作](/docs/guides/agent/cli-recipes.md.txt) · [排障](/docs/guides/agent/troubleshooting.md.txt) |
| 编码前的能力边界和 Agent 指引 | [Workers 代码兼容范围](/docs/guides/workers-runtime-compatibility.md.txt) · [Workers 组件](/docs/guides/component-workers.md.txt) |
| 项目配置与发布 | [Wrangler 配置兼容范围](/docs/guides/wrangler-configuration.md.txt) · [部署概览](/docs/guides/deploy-project.md.txt) · [Wrangler 部署](/docs/guides/cloudflare-workers.md.txt) |
| 文件与数据库 | [对象存储](/docs/guides/component-object-storage.md.txt) · [PostgreSQL / Hyperdrive](/docs/guides/workers-hyperdrive.md.txt) |
| 示例与排查 | [示例总览](/docs/guides/worker-examples.md.txt) · [Workers 观测](/docs/guides/workers-observability.md.txt) |

更多项目参考：[Hono](/docs/guides/examples-hono.html)、[Astro](/docs/guides/examples-astro.html)、[静态页面](/docs/guides/examples-static-site.html)、[Workers + R2](/docs/guides/examples-r2-workers.html)和 [Workers + PostgreSQL](/docs/guides/examples-postgres-todo.html)。[基础概念](/docs/guides/concepts.html)介绍组织、环境和版本；[文档索引](/docs/llms.txt)列出更多内容。krun CLI 是可选的管理工具，安装和用法见 [krun CLI 指南](/docs/guides/krun-cli.html)。
