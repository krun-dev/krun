---
title: Agent 开发流程
description: 给编码 Agent 的标准入口。先定位项目，再按需求选择静态站、全栈应用、迁移、数据或发布流程。
---

接到任务后，先明确交付范围。只要求评估时给出依据和改造清单。要求开发时完成实现、本地测试和预览。用户明确要求发布且目标和权限清楚时，再执行发布与线上验证。

需要一段可以直接发给 Agent 的话？打开[AI 建站提示词](/docs/guides/agent/prompts.html)。编码 Agent 从下面三个问题开始。

## 先用仓库回答三个问题

1. **从哪里构建？** 读仓库指令、README、包管理器锁文件和构建脚本。定位项目目录及其中的 `wrangler.jsonc`、`wrangler.json` 或 `wrangler.toml`，按此优先级取首个文件。检查 `main`、`assets.directory` 和实际产物是否对应。已有项目先跑现有测试，记录基线。
2. **请求如何进来？** 只有 HTML、JS、CSS 时优先发布静态目录。动态 HTTP 接口使用模块 Worker 的 `fetch(request, env)`。列出每条路由的输入、响应和副作用。定时任务、后台消费者或 CPU 密集型任务要单独处理。
3. **什么必须跨请求保留？** 列出文件、数据库、外部 HTTP 服务、凭据和缓存。把每个 `env.NAME` 对应到绑定类型、资源和目标环境。缺少线上配置时先用本地替身完成可验证的部分，明确哪些结论仍需联调。

## 只读取当前任务需要的文件

表中链接指向 Markdown 原文。以获取本文的站点为基准解析 `/docs/` 链接，离线时在开源仓库的 `user-docs/src/content/docs/` 下读取对应的 `.md` 文件。发布目标由用户或项目配置确定，不能从文档地址推断。

| 任务 | 按需阅读 | 需要验证 |
| --- | --- | --- |
| 只展示内容、搜索或筛选本地数据 | [静态网站](/docs/guides/examples-static-site.md.txt) | 首页、静态资源、窄屏和 404 页面 |
| 新建或维护普通网页 | [站点顶栏](/docs/guides/site-bar.md.txt) | 默认由平台展示。新站可预留位置，已有站点先检查自动展示，避免重复添加脚本。尊重站点和访客的关闭选择 |
| 提交表单、动态 API、前后端同站 | [全栈应用与本地测试](/docs/guides/agent/worker.md.txt) | 页面返回 HTML，接口返回预期 JSON，错误路径和方法有测试 |
| 限制访问、读取当前访客 | [登录与身份认证](/docs/guides/agent/identity.md.txt) | 匿名、允许、拒绝和切换账号。区分访客与部署者身份 |
| 上传文件、保存数据、并发计数 | [R2 与 PostgreSQL](/docs/guides/agent/data.md.txt) | 绑定与资源归属、重试、越权和并发行为 |
| 迁入已有服务 | [迁移评估与改造](/docs/guides/agent/migrate.md.txt) | 逐项兼容性结论、最小改造、行为对比 |
| 发布、验收或排障 | [发布与验收](/docs/guides/agent/release.md.txt) · [日志](/docs/guides/workers-observability.md.txt) | 目标、版本、流量、业务响应和回退依据 |

发布到 KRUN 时，用 Wrangler 读取项目配置、打包并通过 KRUN 兼容 API 发布，用 `cf` 查看版本和构建日志。已有工作空间 API Key 时，可直接用 Wrangler 发布代码。配置 Krun Access 和网络时使用控制台或目标环境的 krun CLI。首次发布要选择网络，步骤见[原生 CLI 指南](/docs/guides/agent/cli-quickstart.md.txt)。

## 写代码时遵守的边界

- 主模块使用 JavaScript 或 TypeScript，导出 `default` 对象，HTTP 入口返回 `Response`。优先使用标准 Web API。不能假设支持 `request.cf`、Node 常驻进程、任意公网请求或本地文件持久化。
- 平台目前不提供 D1、Workers KV、Durable Objects、Queues 或 Cron 触发器。需要其中某项时，先说明业务依赖的语义，再给出可验证的替代方案。不要悄悄删掉重试、事务或鉴权。
- 用目标环境的绑定读取凭据。禁止在代码、命令输出、测试快照或交付说明中写出密钥、连接串和令牌。不要将内部源码、数据或凭据交给外部演示服务。
- 以 [KRUN 运行时边界](/docs/guides/workers-runtime-compatibility.md.txt) 和 [配置兼容范围](/docs/guides/wrangler-configuration.md.txt) 为准。拿到 Cloudflare 示例后逐项核对使用的 API、参数和绑定。遇到未列明的能力，标为待验证并说明会影响哪条业务路径。

## 缺少细节时再查

- 确定文件结构或框架时，从 [示例总览](/docs/guides/worker-examples.md.txt) 选最接近的项目，复用经过验证的入口和构建方式。
- 核对 `env` 类型、Cache API 或服务绑定时，查 [Workers 组件](/docs/guides/component-workers.md.txt)。接入存储时同时核对具体方法和参数。
- 涉及域名、灰度或其他主题时，从 [文档索引](/docs/llms.txt) 找到对应文档集。执行发布前，独立确认目标控制台地址。

## 交付前

用实际请求检查关键路径和失败路径。前端项目提供可访问的预览地址及复现步骤。分别说明本地测试、打包、发布和线上验证的结果。

按下面的格式简短回复，用实际结果替换括号内容，省略无关项。

```text title="交付说明模板"
改动  [修改了哪些文件，用户能观察到什么行为]
资源  [绑定名 → 类型 → 目标资源与环境，注明缺项]
验证  [命令或请求 → 预期 → 实际结果，列出未执行项]
发布  [未发布，或目标、版本、验证 URL 和回退版本]
待确认  [只列阻塞下一步的具体信息]
```
