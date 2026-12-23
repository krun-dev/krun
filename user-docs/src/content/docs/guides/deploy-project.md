---
title: 项目部署概览
description: 选择 Git 仓库或上传部署，构建项目并发布到 krun Workers。
---

命令行发布推荐使用 [Wrangler](/docs/guides/cloudflare-workers.html)，可随代码提交项目配置中的绑定。使用平台构建服务时，打开一个 Worker，进入 **构建 → 部署项目**。选择代码所在的位置，再把构建结果发布到目标环境。

| 部署方式 | 什么时候用 | 需要准备什么 |
| --- | --- | --- |
| [Git 仓库](/docs/guides/git-repositories.html) | 项目持续在 GitHub 或 GitLab 维护，需要按分支、Tag 或提交构建 | 已授权的仓库，项目目录中的 Wrangler 配置，以及依赖锁文件（如有） |
| [上传部署](/docs/guides/deploy-local-project.html) | 手头已经有静态站点产物或本地 Worker 项目，希望直接发布 | 含 `index.html` 的静态产物目录，或含 Wrangler 配置的 Worker 项目目录。两种目录都可打成 ZIP |

同一个 Worker 可以交替使用两种方式。两种方式共用环境、发布历史和回滚。上传部署无需授权或绑定 Git 仓库。[Markdown 原文](/docs/guides/deploy-project.md.txt)

## 验证发布

1. 在控制台目标环境的 **版本与流量** 确认新版本已生效；如有异常，查看构建和发布状态。
2. 将 `WORKER_URL` 替换为控制台环境页面显示的地址，调用业务预期返回 HTTP 200 的路由。静态首页可核对正文标题。

```sh
WORKER_URL=https://replace-with-worker-host
curl --fail --show-error "$WORKER_URL/"
```

用 [Cloudflare CLI 查询版本和 Wrangler 核对流量](/docs/guides/cloudflare-workers.html#4-管理版本和预览)。如果使用 krun 的构建服务，也可以按[原生 CLI 指南](/docs/guides/agent/cli-quickstart.html)上传目录，或从 [ZIP 或 Git](/docs/guides/agent/cli-recipes.html) 构建。
