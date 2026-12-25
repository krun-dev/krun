---
title: 示例总览与部署
description: 按 Workers + R2、PostgreSQL、Hono、Astro 和静态页面选择示例，构建并发布到 krun Workers。
---

[krun-examples](https://github.com/krun-dev/krun-examples) 提供可独立构建的参考项目。每个项目有自己的 Wrangler 配置和锁文件，可以在控制台选择项目目录构建并发布。这些示例均部署到 **krun Workers**；静态页面使用 assets-only 配置，由 Workers runtime 服务资产，无需用户编写 Worker 入口。

| 分类 | 示例与用途 | 项目目录 | 额外资源 |
| --- | --- | --- | --- |
| [Workers + R2](/docs/guides/examples-r2-workers.html) | 拾光照片墙、拾物文件工作台：Worker API 读写对象存储 | `examples/photo-wall`、`examples/object-storage` | 分别绑定 `PHOTOS`、`FILES` 对象桶 |
| [Workers + PG](/docs/guides/examples-postgres-todo.html) | 留白 · TODO：静态前端、Worker API 和 PostgreSQL 持久化 | `examples/postgres-todo` | PostgreSQL 和 Hyperdrive 绑定 `DB` |
| [Hono](/docs/guides/examples-hono.html) | 轻量页面和 JSON API | `examples/hono` | 无 |
| [Astro](/docs/guides/examples-astro.html) | SSR 兼容性示例（不推荐作为主要应用模式） | `examples/astro` | 无 |
| [静态页面](/docs/guides/examples-static-site.html) | 一隅：HTML / CSS / SVG 小站，含移动端布局和 404 页面 | `examples/static-site` | 无 |

## 准备工作

选择有权限的组织，并确认自己可以创建 Worker、构建代码和发布目标环境。对象存储示例还需要创建和绑定桶的权限。仓库来源需要启用 GitHub；如无法选择 GitHub，请联系平台管理员。

## 在控制台构建并发布

1. 打开控制台，选择组织，进入 **Workers**，创建一个 Worker。选择适合业务的网络访问范围。
2. 在 Worker 的环境配置中绑定仓库：来源选择 GitHub，仓库地址填写 `https://github.com/krun-dev/krun-examples`，项目目录填写上表中所选示例的目录。分支通常填写 `main`，Workers + PG使用[示例专页](/docs/guides/examples-postgres-todo.html#3-绑定并发布)列出的分支。
3. 如果选择 Workers + R2，先按[分类文档](/docs/guides/examples-r2-workers.html#配置对象存储)创建桶并配置 R2 绑定；Workers + PG 按[专页](/docs/guides/examples-postgres-todo.html)创建临时库、建表并绑定 `DB`。Hono、Astro 和静态页面不需要额外资源绑定。
4. 在 **构建** 中点击 **构建新版本**，选择目标环境并开始构建。构建失败时查看构建日志。
5. 构建成功后，选择该构建和目标环境发布，等待发布实际生效。打开目标环境显示的访问地址验证；需要从当前网络能够访问该地址。

平台按项目目录中的 `wrangler.jsonc` 和锁文件安装依赖并构建；Astro 和 Object Studio 还会执行各自配置的构建命令。要修改示例，请先将仓库复制到自己的代码仓库，在绑定时填写自己的仓库地址和分支，再构建发布。

## 验证示例

每个分类页都列出源码、项目配置、资源要求与验证步骤。发布后使用目标环境显示的 Worker 地址，按照对应分类页验证页面、API 或文件读写。

如果控制台内调用不可用，可以在有权访问 Worker 的网络中直接打开环境地址；若地址也不可访问，请检查发布状态、域名绑定和网络访问范围。

## 无浏览器自动化部署（Agent / CI）

在控制台或由管理员准备具有目标工作空间部署权限的 API Key，按 [Wrangler 部署指南](/docs/guides/cloudflare-workers.html)配置兼容 API 地址、工作空间 ID 和凭据。不要将 Key 写入仓库或聊天记录。示例依赖以各项目锁文件为准，`npm run check` 可能使用 Wrangler 4.155.0。复现本指南的打包验证时另用 `npx --yes wrangler@4.173.1 deploy --dry-run --outdir .worker-build`。克隆示例仓库，进入所选项目目录，安装依赖并使用 Wrangler 构建和部署。部署前检查目标环境及权限。

R2 和 PostgreSQL 示例需要先创建相应资源、配置 binding，并将项目中的桶名或 Hyperdrive 配置 ID 替换为实际值；具体步骤见各示例页。部署后访问目标环境的地址验证业务行为。

每篇指南都提供 Markdown 原文，将页面 URL 末尾的 `.html` 替换为 `.md.txt` 即可读取。给编码 Agent 的入口见 [Agent 开发流程](/docs/guides/agent/start.md.txt)。krun CLI 可用于资源管理，详见 [CLI 指南](/docs/guides/krun-cli.html)。
