---
title: Git 仓库
description: 连接 Git 平台并从仓库构建 Worker。
---

先按仓库所在平台连接账号。你也可以从 Worker 的 **代码源** 页发起连接，授权后会返回当前 Worker。

- [内部 GitLab](/docs/guides/gitlab-integration.html)
- [GitHub](/docs/guides/github-integration.html)

[![① 选择组织，② 进入 Git 仓库授权，③ 连接仓库账号](/docs/screenshots/git-repositories/personal-settings.png)](/docs/screenshots/git-repositories/personal-settings.png)

## 授权后选择工作空间

从 **个人设置 → Git 仓库授权** 连接 GitHub 或 GitLab 后，页面会显示 **已授权**。如果当前组织还没有可用的工作空间，点 **创建工作空间**，填写名称并创建。没有创建权限时，请联系组织管理员创建工作空间并授予访问权限。

[![① 确认 GitHub 已授权，② 创建工作空间](/docs/screenshots/git-repositories/create-workspace.png)](/docs/screenshots/git-repositories/create-workspace.png)

从 Worker 的 **代码源** 发起授权时，会返回原工作空间的 Worker 并打开选库窗口。从 CLI 发起授权或浏览器未保留返回位置时，授权成功后会打开 [Workers 列表](/?page=workspaces&workspace_resource=workers)。

使用已登录的 krun CLI 时，运行 `krun org list` 获取组织 ID，替换下面的 `ORG_ID`。如果已有可用的工作空间，跳过最后一行。创建工作空间需要 `workspace.create` 权限。

```sh
ORG_ID=replace-with-organization-id
krun workspace list
krun workspace create --org "$ORG_ID" --name my-project
```

## 绑定仓库并构建

1. 在左侧打开 **Workers**，按工作空间筛选后，选择要绑定仓库的 Worker，再点 **代码源**。
2. 选择仓库平台，点 **选择已授权仓库**，选中目标仓库。
3. 填写 **项目目录**，点 **保存仓库配置**。Wrangler 配置在仓库根目录时保留 `.`，在子目录时填相对路径，例如 `apps/edge-api`。

[![① 打开代码源，② 选择已授权仓库，③ 保存仓库配置](/docs/screenshots/git-repositories/worker-source.png)](/docs/screenshots/git-repositories/worker-source.png)

绑定后，进入 **构建 → 部署项目 → Git 仓库**，点击 **从仓库构建**，填写分支、Tag 或 Commit，再点击 **开始构建**。留空时使用绑定中的 Git ref。填写 `HEAD` 时使用仓库默认分支。构建成功后，在构建记录中点击 **发布** 并确认目标环境。

使用原生 CLI 时，按[绑定仓库与创建候选版本](/docs/guides/agent/cli-recipes.html)操作。

## 在 CI 中发布

在 CI 中检出要发布的提交，进入含 Wrangler 配置的项目目录。为目标工作空间配置 API 地址、工作空间 ID 和 Key，再用 Wrangler 打包发布。具体步骤见[使用 Cloudflare 兼容 API 发布 Workers](/docs/guides/cloudflare-workers.html)。Wrangler 直接读取检出的源码，无需在控制台绑定仓库。

## 未配置仓库来源

如果 **代码源** 显示「管理员尚未配置 Git 仓库来源。你仍可在「构建」上传本地项目。」，请让管理员为当前组织配置 Git 平台，或使用[上传部署](/docs/guides/deploy-local-project.html)。

## 授权失效

在 **个人设置 → Git 仓库授权** 点 **验证授权**。如果提示失效，点 **重新授权**。仍有仓库权限时，重新授权后可继续使用原绑定。

选库列表显示当前账号有权访问的仓库。绑定完成后，有该 Worker 构建权限的同事可以构建已绑定的仓库。授权人断开连接或失去仓库权限后，新的构建需要重新授权，或由有仓库权限的同事重新绑定。已有构建仍可发布或回滚。

## 构建无法创建克隆目录

如果构建日志出现 `Unable to prepare clone directory; set workers.clone_directory to a writable volume`，
控制面尚未开始拉取仓库。请平台管理员检查控制面运行用户对临时目录的写入权限和可用空间。
默认使用系统临时目录。若已指定 `workers.clone_directory`，应确认该绝对路径已存在且可写。
修复后用原仓库和提交重新构建，确认构建状态变为 `succeeded`。

## 验证发布

在目标环境确认新版本生效，并访问业务路由。[项目部署概览中的验证命令](/docs/guides/deploy-project.html#验证发布)
