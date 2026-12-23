# krun 当前基线

krun 是一个自托管应用平台，目标是提供类似 Cloudflare Workers、D1 和 R2 的计算与存储能力，并在此基础上支持多种应用运行时。当前能力和兼容范围见[项目介绍](../README.md)。

本目录仅记录已实现行为、运行契约与复现方式。主配置以
[config/example.yaml](../config/example.yaml) 为准，数据库以
[internal/storage/migrations/](../internal/storage/migrations/) 保存建库基线和升级链，`schema.sql` 为最新结构快照。
空库直接从最新结构建立初始基线。此前的开发库需切换到新的空 schema。
从此基线初始化的数据库按迁移账本增量升级，删除操作由数据库操作人员单独执行。

面向用户的文档使用 Starlight，源码位于 [`user-docs/src/content/docs/`](../user-docs/src/content/docs/)。
`npm run build` 将文档静态构建并合并到控制台产物；`npm run docs:dev` 可单独预览
文档，完整的同源路由和 CLI 下载请使用构建产物预览。

Quick Start 位于 `index.md`，访问入口为 `/docs/`。新增文档放在 `guides/`，使用
Markdown 和 Starlight 的标题 frontmatter；在 `user-docs/astro.config.mjs` 配置导航，
章节目录、搜索和 `llms.txt` 自动生成。

内部专属文档不进本仓库，构建时通过挂载点接入。把 `KRUN_INTERNAL_DOCS_DIR` 指向一个
包含 `docs/`（Markdown 页面）和可选 `public/`（资源文件）、`sidebar.json`（该分组的
侧边栏条目）的目录，构建会把页面挂到 `/docs/internal/*` 并追加「内部文档」侧边栏分组；
未设置该变量时开源构建完全不含内部内容。挂载目录由插件写入并带标记文件，构建结束或
下次公开构建时自动清理，路径也已被 Git 忽略。

```bash
KRUN_INTERNAL_DOCS_DIR=../docs-internal npm run docs:build
KRUN_INTERNAL_DOCS_DIR=../docs-internal npm run docs:dev
```

`sidebar.json` 缺省时 Starlight 自动按目录生成条目，目录名会原样出现在侧边栏；内部仓库
可以改用 `slug`/`label` 结构自行命名，例如：

```json
[
  { "slug": "internal" },
  { "label": "运维手册", "items": [{ "slug": "internal/guides/release" }] }
]
```

使用 Go 的 `static_dir` 托管时，文档页面、`.md`、`.md.txt` 和 `llms*.txt` 中的
`{{KRUN_ORIGIN}}` 会替换为控制台的 `public_url`。通过备用域名访问时使用
`domain_redirect.target_url`。两种入口共用同一份静态产物。
直接用 OSS 托管时，浏览器会在显示和复制时补全地址，直接下载的原文仍保留占位符。

| 内容 | 入口 |
| --- | --- |
| 代码分层与模块边界 | [架构](architecture.md) |
| 开发拓扑与启动 | [local-first](local-dev.md) · [单集群一键开发（支持 kind）](../deploy/dev-cluster/README.md) |
| 静态控制台、同源 API 与部署 | [部署](deployment.md) |
| 公司 Kubernetes / kgateway 部署包 | [公司内网部署](../deploy/production/README.md) |
| Workers 指标查询、Grafana 嵌入与采集验证 | [Workers 观测](../user-docs/src/content/docs/guides/workers-observability.md) · [运行指标部署](../deploy/observability/README.md) |
| 认证、授权与 CLI | [认证 API](auth-api.md) |
| Workspace、外部协作、OIDC 目录、API Key 和跨组织迁移 | [Workspace API 与 CLI](workspaces.md) |
| 组织定向邀请与链接人数限制 | [组织邀请](org-invitation-links.md) |
| 身份提供商本地联调 | [SSO](sso-local-testing.md) |
| 存储、CAS、保留期与初始化 | [存储](storage.md) |
| S3 兼容对象存储与访问模式 | [对象存储](object-storage.md) |
| TOS STS / static 凭据 provider 与缓存 | [存储凭据](storage-credentials.md) |
| Workers R2 binding、逻辑桶与兼容范围 | [R2 binding](workers-r2.md) |
| 对象浏览、浏览器直传和自有 CDN 域名 | [文件与分发](bucket-objects.md) |
| Worker 构建、发布、回滚与内部 API | [后端](workers-backend.md) |
| 控制台操作 | [控制台](workers-console.md) |
| 资源池与 Network Profile | [资源池](workers-pools.md) |
| 池级出网与 PostgreSQL 托管接入 | [Workers 出网](workers-egress.md) |
| 域名、DNS/TLS 与共享路由 | [域名](workers-domains.md) |
| 仓库连接与构建 | [仓库](workers-repositories.md) |
| 访客 SSO、入口保护与上线检查 | [Krun Access](workers-access.md) |
| Cloudflare Workers API 与 Wrangler | [协议适配](cloudflare-api.md) |
| Wrangler 构建支持范围 | [构建兼容](workers-build-compatibility.md) |
| 静态资产与缓存 | [资产](workers-assets.md) |
| 自动化验证 | [验证](verification.md) |
| 规模边界与压测复现 | [规模](performance-scaling.md) |

现有库迁移历史不匹配或存在待执行迁移时会拒绝启动。已经使用当前基线的数据库可按
[数据库升级与恢复](../deploy/production/README.md#更新与恢复)执行后续迁移。
