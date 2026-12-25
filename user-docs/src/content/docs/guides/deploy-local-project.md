---
title: 上传部署
description: 使用 Wrangler、浏览器或 krun CLI 发布本地静态站点和 Worker 项目，无需 Git 仓库。
---

静态站点和 Worker 项目都可以从本地目录发布到 krun Workers。

| 入口 | 适用场景 |
| --- | --- |
| [官方 Wrangler CLI](/docs/guides/cloudflare-workers.html) | 使用已有的 Wrangler 项目或 CI，在本机打包并上传到 krun |
| Workers 控制台 | 从浏览器拖入目录或 ZIP，查看识别和构建结果后发布 |
| [krun CLI](/docs/guides/agent/cli-quickstart.html) | 指定组织、工作空间、Worker 和环境，上传目录或 [ZIP 子目录](/docs/guides/agent/cli-recipes.html) |

## 准备上传内容

- **静态产物**可以是已经构建好的 `dist/`、`out/` 或 `public/`。目录根部应有 `index.html`，并包含页面引用的 CSS、JavaScript 和图片。Vite 等项目先在本地执行构建，再上传产物目录。
- **Worker 项目**的根目录需要有 `wrangler.jsonc`、`wrangler.json` 或 `wrangler.toml`。配置可以声明 JS/TS 入口 `main`、静态资产 `assets`，或两者。项目有依赖时一并上传 `package.json`，并建议附上唯一的 npm、pnpm、Yarn 或 Bun 锁文件以保证锁定安装（未提供锁文件时会回退到非锁定安装）。环境变量、Secret 和资源绑定需在目标 krun 环境单独设置——本地 `wrangler --dry-run` 或构建输出包含 `FILES`、`DB` 不代表线上已绑定，发布后请核对目标环境或已发布版本的 `r2_buckets`、`hyperdrive` 配置。[Wrangler 配置兼容范围](/docs/guides/wrangler-configuration.html)

krun 优先检查 Wrangler 配置，其次识别静态产物。ZIP 可以直接包含项目文件，也可以包一层目录。若提示存在多个项目，填写相对于上传目录或 ZIP 根部的项目目录，例如 `repo/apps/site`。

如果单页应用需要在浏览器导航到子路由时返回首页，可在 Wrangler 配置中设置 `assets.not_found_handling = "single-page-application"`，并让 `assets.directory` 指向构建产物。用 curl 验证时加上 `-H 'Sec-Fetch-Mode: navigate'`。[静态资产配置](/docs/guides/wrangler-configuration.html#静态资产配置)

请勿上传 `.env`、`.dev.vars` 或 `.npmrc` 等本地凭据文件。项目内文件名使用可打印 ASCII 字符。默认限制与 Cloudflare 对齐：单个静态文件最多 25 MiB、单版本最多 20,000 个文件、静态资产总计默认最多 256 MiB（本地上传总计默认 256 MiB，服务端可通过 `workers.limits` 调整）。

## 在 Workers 控制台上传

1. 选择目标工作空间，打开 **Workers**，创建或打开要更新的 Worker。
2. 选择目标环境，进入 **构建 → 部署项目 → 上传部署**。将目录或 ZIP 拖进虚线框，也可以点击 **选择文件夹** 或 **选择 ZIP**。

   [![① 打开构建页，② 将项目拖到上传部署区域，③ 或选择 ZIP](/docs/screenshots/local-upload/upload-entry.png)](/docs/screenshots/local-upload/upload-entry.png)

3. 查看识别出的项目类型和构建状态。图中的 `docs-site.zip` 被识别为「静态网站」。看到「构建成功」后，点击 **发布构建版本**。

   [![① 查看构建成功状态，② 发布构建版本](/docs/screenshots/local-upload/upload-build.png)](/docs/screenshots/local-upload/upload-build.png)

4. 在弹窗核对目标环境，点击 **确认发布**。

   [![① 选择目标环境，② 确认发布](/docs/screenshots/local-upload/upload-publish.png)](/docs/screenshots/local-upload/upload-publish.png)

5. 在 **版本与流量** 确认新版本生效，再打开该环境的访问地址。更新站点时重新上传。需要恢复历史版本时，在 **版本与流量** 重新部署该版本。

上传和构建需要目标环境的构建权限，确认发布需要发布权限。

## 使用官方 Wrangler CLI

按[发布指南](/docs/guides/cloudflare-workers.html)核对兼容 API 地址、工作空间 ID 和凭据。如果拿到的是 ZIP，先解压并进入包含 Wrangler 配置的项目目录。已有纯静态目录时，也可以用 `--assets` 指定产物目录。

```sh
npx wrangler@4.173.1 deploy --assets ./dist --name my-static-site --compatibility-date 2026-09-28
```

`--name` 是全局唯一的 Worker 名称。命令会将产物上传到 krun，发布结果可以在控制台查看。[配置 Wrangler 并部署](/docs/guides/cloudflare-workers.html)

## 上传问题

| 提示 | 原因 | 处理 |
| --- | --- | --- |
| HTTP 422 `LOCAL_PROJECT_ROOT_REQUIRED`，消息以 `Multiple projects found.` 开头 | 上传内容包含多个候选项目目录 | 在页面上填写相对于上传根部的项目目录 |
| HTTP 422 `LOCAL_PROJECT_INVALID`，消息为 `The project directory must contain a Wrangler configuration or a built static index.html` | 所选目录没有 Wrangler 配置，也没有构建好的首页 | 上传包含 `index.html` 的静态产物目录，或上传含 Wrangler 配置的项目根目录 |

## 验证发布

在目标环境确认新版本生效，并访问业务路由。[项目部署概览中的验证命令](/docs/guides/deploy-project.html#验证发布)
