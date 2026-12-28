---
title: krun CLI 使用指南
description: 安装 krun CLI，管理身份、工作空间、Worker 配置与对象存储。
---

如果只需发布 Worker 和查版本，可以直接使用 [Wrangler 和 Cloudflare CLI](/docs/guides/cloudflare-workers.html)。

krun CLI 用于登录控制台、管理组织与工作空间、构建与发布 Worker 和操作对象存储。先读[原生 CLI 首次发布](/docs/guides/agent/cli-quickstart.html)、[资源 ID 对照](/docs/guides/agent/resource-model.html)、[常用操作](/docs/guides/agent/cli-recipes.html)和[排障](/docs/guides/agent/troubleshooting.html)。使用 Wrangler 时参考[使用 Cloudflare 兼容 API 发布 Workers](/docs/guides/cloudflare-workers.html)。

## 安装

Windows AMD64 用户可直接[下载 krun-windows-amd64.exe](/downloads/krun-windows-amd64.exe)，重命名为 `krun.exe` 并放入 PATH 中的目录。

macOS ARM64（Apple 芯片）和 Linux AMD64（x86-64）用户可在装有 curl 和 Python 3 的 Bash 或 zsh 终端运行以下命令。

```sh
(
  set -eu
  installer=$(mktemp)
  trap 'rm -f "$installer"' EXIT
  http_status=$(curl -q -fsS -o "$installer" -w '%{http_code}' "{{KRUN_ORIGIN}}/install.sh")
  [ "$http_status" = 200 ]
  sh "$installer" "{{KRUN_ORIGIN}}"
)
```

脚本自动识别系统和架构，对照同源发布清单验证 SHA-256 后安装到 `~/.local/bin/krun`，无需 root。再次运行会更新该文件。脚本不会修改 shell 配置。如果安装目录不在 PATH 中，运行下面的命令即可在当前终端使用。

```sh
export PATH="$HOME/.local/bin:$PATH"
```

要让后续终端也能使用，将同一行加入 `~/.zshrc`（zsh）或 `~/.bashrc`（bash），然后重新打开终端。运行 `krun --help` 检查安装。

## 配置 endpoint

保存控制台地址，后续命令无需重复传入 `--endpoint`：

```sh
krun config set endpoint {{KRUN_ORIGIN}}
krun config get endpoint
krun config show
krun login
```

endpoint 必须是控制台的 origin（如 `https://console.example.com`），不要加 `/api` 或页面路径。HTTPS 为必需，本地开发允许 `http://localhost:8080` 或 `http://127.0.0.1:8080`。`config show` 显示配置文件位置、已保存的 endpoint、默认组织和凭据保存状态，不输出 Token。

默认登录配置保存在系统用户配置目录的 `krun/config.yaml`。需要切换控制台或账号时，用 `--profile NAME` 选择独立配置。下文的 `ORG_ID` 和 `WORKSPACE_ID` 取自目标工作空间的 `organization_id` 与 `workspace_id`。

```sh
krun --profile team config set endpoint {{KRUN_ORIGIN}}
krun --profile team login
krun --profile team workspace list
krun --profile team config set org ORG_ID
krun --profile team workers list --workspace WORKSPACE_ID
```

命名配置保存在 `krun/profiles/NAME.yaml`，也可用 `--profile ./team.yaml` 指向已有的本地配置文件。项目中的 Wrangler 文件用于构建，登录配置请留在本机。

单次命令用 `--endpoint URL` 覆盖地址，也可用 `KRUN_ENDPOINT` 设置自动化环境的默认地址。优先级为：命令行参数 > `KRUN_ENDPOINT` > 保存的配置 > 本地默认地址 `http://127.0.0.1:8080`。`config get/show` 始终显示保存的配置。切换保存的 endpoint 会清除旧地址的登录凭据和默认组织。临时连接其他 endpoint 时，本次命令也不会沿用原地址的凭据和组织。

## 设置默认组织

运行 `krun org list` 和 `krun workspace list`。从目标工作空间同一条记录读取 `organization_id` 和 `workspace_id`，分别替换 `ORG_ID` 与 `WORKSPACE_ID`。默认组织只省略 `--org`。查询工作空间资源仍要指定 `--workspace`，即使只有一个工作空间。省略它时空列表不能证明工作空间内没有资源。

```sh
krun config set org ORG_ID
krun config get org
krun workers list --workspace WORKSPACE_ID
krun r2 bucket list --workspace WORKSPACE_ID
```

Worker、构建、部署、仓库、对象存储和组织管理命令会使用该默认组织。单次指定 `--org OTHER_ORG_ID` 可以覆盖默认值，`krun config unset org` 清除默认值。系统级操作显式使用 `--system`，例如 `krun audit --system`。每个 `--profile NAME` 可以保存各自的默认组织。

## 升级

```sh
krun --version
krun --version --verbose
krun upgrade --check
krun upgrade
```

正式版使用年、月和当月发布序号。例如，`2026.11.3` 是 2026 年 11 月的第 3 次发布。用 `--version --verbose` 可以查看构建提交和发布时间。

在终端成功执行连接控制台的命令后，正式版 CLI 每 24 小时最多向该控制台检查一次更新。有更高版本时，终端会提示用 `krun upgrade` 安装。提示写到 stderr。CI、非交互调用和开发版跳过检查。也可以用全局参数 `--no-update-check` 关闭本次自动检查。

升级会从配置的控制台下载当前系统和架构的已发布 CLI，仅支持 macOS ARM64、Linux AMD64 和 Windows AMD64。无需登录，也不会发送 API Token。`--check` 只检查，不替换文件。

未保存 endpoint 时，可直接运行：

```sh
krun upgrade --endpoint {{KRUN_ORIGIN}}
```

命令更新当前运行的可执行文件，保留配置与登录信息。下载完成并通过 SHA-256 校验后才替换文件；下载失败或校验失败会保留原文件。如果文件通过符号链接调用，更新的是链接目标。安装目录需要可写；Windows 可能保留一个 `.old` 备份，下次升级会清理，若提示被占用请先退出旧的 CLI 进程。

升级目标是**该控制台当前发布的版本**；切到较旧的控制台版本也会安装对应版本。旧 CLI 如果还没有 `upgrade` 命令，macOS/Linux 可重新运行上面的安装脚本，Windows 可重新下载后替换文件。

## 登录和退出

```sh
krun login --endpoint {{KRUN_ORIGIN}}
krun whoami
krun logout
```

登录时在浏览器中完成授权；CLI 会保存登录信息并自动刷新授权。退出会撤销当前授权。

远程终端或编码 Agent 没有浏览器时，可以使用设备授权：

```sh
krun login --endpoint {{KRUN_ORIGIN}} --device --browser=false
```

命令会输出一次性授权链接和确认码，并保持运行等待授权。Agent 应将链接和确认码交给用户，用户在自己的浏览器打开链接、登录并核对确认码后批准；不要结束等待中的命令。授权成功后运行 `krun whoami` 验证，再运行 `krun org list` 和 `krun config set org ORG_ID` 选择组织，再用 `krun workspace list` 确认所属组织和工作空间。链接有效期最多 5 分钟，过期或命令被中断后重新运行登录命令，使用新链接。授权链接只交给发起操作的用户；不要索取用户的密码或让用户发送令牌。

CLI 接受 HTTPS 控制台地址，本地开发允许 loopback HTTP。登录多个账号时，可用 `--profile NAME` 分开保存。

升级 CLI 大版本后如果所有命令（包括 `login`）都报 `invalid CLI config`，先检查所选 profile 是否是空文件、无效 YAML 或旧凭据格式。保留原文件，换新的命名 profile 执行上面的 endpoint 配置和登录流程。不要预先创建空 YAML。

### 自动化与非交互登录

先从已确认的目标配置获取 `ORG_ID`、`WORKSPACE_ID` 并替换下文占位符。已有 API Key 的无人值守环境（CI、编码 Agent）不需要浏览器，两种方式任选。没有 Key 时可按上面的设备授权流程让用户批准；设备授权得到的 CLI 会话不能直接作为 Wrangler 的 API Key。

```sh
# 方式一：环境变量注入已有 API Key
export KRUN_ENDPOINT={{KRUN_ORIGIN}}
: "${KRUN_TOKEN:?由密钥管理系统注入工作空间 Key}"
krun whoami
krun workers list --org ORG_ID --workspace WORKSPACE_ID

# 方式二：从标准输入读入 API Key 并保存为 CLI 会话
printf '%s\n' "$KRUN_TOKEN" | krun login --endpoint {{KRUN_ORIGIN}} --token-stdin
```

保存后运行 `krun whoami` 验证身份。工作空间 Key 代表机器身份，返回 `credential_kind: api_key`、`scope_kind: workspace`、`workspace_id` 和 `key_id`，不返回签发人的用户信息。

个人 Key 的权限受策略和用户当前权限双重约束。工作空间 Key 的权限取决于工作空间策略和准入设置。需要用该 Key 驱动 Wrangler 部署时，策略写法见 [Wrangler 部署指南](/docs/guides/cloudflare-workers.html#创建可部署的-api-key)。

## 管理组织和邀请

```sh
krun org get --org platform
krun org permissions --org platform
krun org update --org platform --name "平台工程"
krun org update --org platform --allowed-source SOURCE_ID
krun groups update --org platform --id GROUP_ID --name "值班团队" --revision 1
```

`--org` 接受组织短名或 ID，可以省略以使用当前配置的默认组织。`org permissions` 返回当前登录身份在组织全局范围内的有效权限。检查指定 Worker 和环境下的动作时，可用 `krun check --kind worker --id ORGANIZATION_ID/workspaces/WORKSPACE_ID/workers/WORKER_ID --action worker.publish --env production`。

`org update` 保留本次未指定的字段。重复传入 `--allowed-source` 可以指定多个允许的登录来源，这些值会替换整个列表。登录来源使用来源 ID，可以从 `krun whoami` 的 `user.source_id` 查看当前账号的来源。使用 `--clear-allowed-sources` 恢复允许所有已启用的来源。变更导致最后一位有效组织管理员失去访问时，更新会被拒绝。更新默认使用读到的组织修订号，也可以用 `--revision` 指定预期修订号。用户组改名需要传入 `krun groups list` 返回的 `id` 和当前 `revision`。遇到修订冲突时，先重新读取并核对当前配置。

组织管理员用 `krun login` 登录后，可以管理邀请链接：

```sh
krun org invitations create --org platform --role viewer --target-email teammate@example.com
krun org invitations list --org platform --limit 20
krun org invitations list --org platform --limit 20 --cursor NEXT_CURSOR
krun org invitations revoke --org platform --id INVITATION_ID
```

默认邀请只加入组织，成员可自建工作空间。选填 `--role viewer` 可额外授予组织直属资源只读权限。已有空间需单独授权。链接有效期为 7 天，允许 1 位新成员加入。可以用 `--max-uses` 指定 1 到 100 位新成员，也可用 `--target-user` 指定本地用户 ID。指定用户与已验证邮箱只能二选一。创建响应中用 `.invitation.id` 取撤销用的 ID。完整的 `invite_url` 仅在创建时返回，请只发给受邀者。受邀者在浏览器中打开链接，登录后确认加入。列表返回元数据和 `next_cursor`，可用其中的邀请 ID 撤销链接。

## 查看组织和资源

```sh
krun org list
krun members list --org ORGANIZATION_ID
krun groups list --org ORGANIZATION_ID
krun roles list --org ORGANIZATION_ID
krun keys list --org ORGANIZATION_ID
krun workspace list
```

将 `ORGANIZATION_ID` 替换为 `krun org list` 输出中的组织短名或 ID。创建组织可用 `krun org create --name NAME --short-name platform` 指定短名。

### 搜索用户

使用 `krun login` 登录后，按管理范围选择一条命令。依次示范组织内查人、查找工作空间授权对象、按完整账号查找外部协作者，以及系统管理员查询。

```sh
krun users search --org ORGANIZATION_ID --query lin
krun users search --org ORGANIZATION_ID --workspace WORKSPACE_ID --query 林晓
krun users search --org ORGANIZATION_ID --workspace WORKSPACE_ID --query linxiao --invite
krun users search --system --query linxiao
```

输入至少两个字符。结果最多 10 条。核对 `name`、`external_id` 和 `source_id`，再将选中结果的 `user_id` 用于 `--user`、`--subject` 或 `--target-user`。为组织添加成员时也可以用 `--org ORGANIZATION_ID --invite`。查组织外同事需完整 LDAP 账号、已验证邮箱或本地 ID。没有本地账号时可先发送组织邀请链接。

### 组织成员与角色

查看角色目录，再将用户加入组织。后两条命令分别授予组织管理权和全部空间管理权，按需选择。组织管理员可以分配权限，全部空间管理员能管理这个组织现有及未来的空间。

```sh
krun roles catalog
krun members add --org ORGANIZATION_ID --user USER_ID
krun roles grant --org ORGANIZATION_ID --subject USER_ID --role organization_super_admin
krun roles grant --org ORGANIZATION_ID --subject USER_ID --role all_workspaces_admin
```

`member` 只表示成员身份。旧脚本中的 `roles grant --role member` 若用于添加成员，改用 `members add`。若用于编辑组织直属资源，改用 `--role resource_editor`。

### 工作空间权限与授权

只允许查看指定 Zone 的 Workers 路由时，管理员先在 `route_zones` 中找到目标区域的 `id`，再执行授权。要编辑路由可改用 `zone_routes_edit`，关联脚本还需要目标 Worker 的编辑权限。Zone 角色必须提供 `--zone-id`，不支持环境条件。

```sh
krun workspace permissions --org ORGANIZATION_ID --workspace WORKSPACE_ID
krun workspace grant --org ORGANIZATION_ID --workspace WORKSPACE_ID --subject USER_ID --role zone_routes_read --zone-id ZONE_ID
```

使用 `krun login --endpoint {{KRUN_ORIGIN}}` 登录。以下示例使用组织 ID、工作空间 ID 和本地用户 ID。先运行前两行，在 `items` 中查找空间，或按需创建一个。部门目录中仅有名称的记录不能用于部署。

```sh
krun org list --mine
krun workspace list --mine --directory-org ORGANIZATION_ID
krun workspace create --org ORGANIZATION_ID --name Orders
krun workspace permissions --org ORGANIZATION_ID --workspace WORKSPACE_ID
```

`permissions` 显示当前凭据在这个空间的产品操作，例如 `hyperdrive.read`。工作空间管理员可以通过以下命令给组织内用户授予 Hyperdrive 只读权限、列出授权，再按返回的 `assignment_id` 撤销。为组授权时使用 `--subject-kind group --subject GROUP_ID`。授权管理要求登录会话。

```sh
krun workspace grant --org ORGANIZATION_ID --workspace WORKSPACE_ID --subject-kind user --subject USER_ID --role hyperdrive_read
krun workspace roles --org ORGANIZATION_ID --workspace WORKSPACE_ID
krun workspace revoke --org ORGANIZATION_ID --workspace WORKSPACE_ID --id ASSIGNMENT_ID
```

指定工作空间管理员需要组织管理员执行以下命令。将 `workspace_admin` 换成 `developer` 可单独授予 Workers 开发与构建。需要发布和回滚时再增加 `workers_deploy`。撤销时只删除目标授权，其他来源的权限继续有效。

```sh
krun roles grant --org ORGANIZATION_ID --scope-kind workspace --scope-id WORKSPACE_ID --subject-kind user --subject USER_ID --role workspace_admin
krun roles revoke --org ORGANIZATION_ID --id ASSIGNMENT_ID
```

### 在工作空间中创建 Worker

从 `krun workspace list` 选择目标组织下的工作空间，将 `workspace_id` 填入下文的 `WORKSPACE_ID`。列表为空时，具备自建权限的组织成员可以运行 `krun workspace create --org ORGANIZATION_ID --name Orders`。其他用户可请管理员邀请自己加入工作空间并授予开发权限。

在控制台进入 **Workers → 创建 Worker**，确认工作空间 ① 后填写名称。名称全局唯一，使用小写字母、数字和连字符，首尾为字母或数字，最多 63 个字符，创建后不可改名。生产默认域名使用该名称。

![① 创建资源时选中的工作空间](/docs/images/workspace-resource-create.png)

用 CLI 创建时必须传入 `--workspace`，即使只有一个工作空间也要明确选择。把返回的 `id` 作为 `WORKER_ID`，后续命令沿用同一个工作空间。

```sh
krun workers create --org ORGANIZATION_ID --workspace WORKSPACE_ID --name NAME
krun workers list --org ORGANIZATION_ID --workspace WORKSPACE_ID
krun workers get --org ORGANIZATION_ID --workspace WORKSPACE_ID --id WORKER_ID
krun build logs --org ORGANIZATION_ID --workspace WORKSPACE_ID --worker WORKER_ID --build BUILD_ID --follow
```

也可直接用返回的 `resource_path`，例如 `krun workers get --id ORGANIZATION_ID/workspaces/WORKSPACE_ID/workers/WORKER_ID`。旧的组织级 Worker 无法继续使用。不带工作空间的创建请求会被拒绝，原生 API 返回 HTTP 403 和 `WORKSPACE_REQUIRED`。

查看审计记录：

```sh
krun audit --org ORGANIZATION_ID --limit 50
```

## 查看发布结果

使用 [Cloudflare 兼容 API](/docs/guides/cloudflare-workers.html#验证生产部署)核对版本和流量比例。双版本分流、定向验证和回滚见 [Workers 灰度发布](/docs/guides/workers-gradual-deployments.html)。

### 查看配置传播

发布返回的 `.id` 是操作 ID，供 `deployments wait --operation` 使用。`deployments view` 需要部署 ID，按 [操作与部署的关联](/docs/guides/agent/resource-model.html) 从列表匹配。

`deployments wait` 等待部署可用；`deployments propagation` 单独查询当前 Ready 成员的配置传播。
输出包含 `target_generation`、`membership_confirmed`、`applied`、`unsubscribed`、`lagging`、`unknown`、`rejected`。
`--wait` 仅在 `state: current` 时成功；未知或无法确认成员清单时继续等待，超时返回错误。
尚未缓存目标的成员按需加载，不要求全池预热。

```bash
krun deployments propagation --org TEAM --workspace WORKSPACE_ID --worker WORKER --env production
krun deployments propagation --org TEAM --workspace WORKSPACE_ID --worker WORKER --env production --wait --timeout 2m
```

控制台对应字段与截图见[查看配置传播](/docs/guides/component-workers.html#查看配置传播)。

## 授权并绑定私有仓库

先查看当前组织已启用的仓库平台。下方命令使用示例 provider ID `github` 和 `gitlab`，请按 `providers` 的返回值替换。

```sh frame="terminal" title="查看仓库平台"
krun workers repository providers
```

授权时，浏览器需登录与 CLI 相同的 krun 账号。命令会生成一条一次性链接，浏览器打开后自动跳转到 Git 平台的授权页。在远程终端可加 `--browser=false`，再用已登录的浏览器打开终端给出的链接。

### GitHub 私库

**第一步，授权 GitHub 账号。** 运行下面的命令，浏览器会自动打开 GitHub 授权页。核对实际 App 名称后，点 **Authorize**。下图来自 [GitHub 官方示例](https://docs.github.com/en/apps/using-github-apps/installing-a-github-app-from-a-third-party)。GitHub 随后会带你回到 krun。

```sh frame="terminal" title="打开 GitHub 授权"
krun workers repository authorize --provider github
```

[![① GitHub 官方授权示例中的 Authorize 按钮](/docs/screenshots/git-repositories/github-consent.png)](/docs/screenshots/git-repositories/github-consent.png)

**第二步，检查 GitHub App 的仓库范围。** 执行 `repository list`。能看到目标私库就可以绑定。如果没有，确认当前 GitHub 账号能读取该仓库，并通过 `providers` 返回的 `install_url` 安装 App 或调整其仓库范围。组织可能要求管理员批准。[GitHub App 安装与仓库范围](/docs/guides/github-integration.html#安装或管理-github-app)

```sh frame="terminal" title="查找并绑定 GitHub 私库"
krun workers repository list --provider github
krun workers repository set --workspace WORKSPACE_ID --worker WORKER_ID \
  --provider github --repository owner/private-worker --ref main --directory . --private
```

### GitLab 私库

运行下面的命令，浏览器会打开所配置的 GitLab 实例。如果出现登录页，先登录，再在授权页确认应用名称以及读取仓库和 API 的权限，点 **Authorize**，然后回到终端。图为 [Debian Salsa GitLab 的登录示例](https://salsa.debian.org/users/sign_in)。

```sh frame="terminal" title="打开 GitLab 授权"
krun workers repository authorize --provider gitlab
```

[![① 点击 Sign in 登录 GitLab](/docs/screenshots/git-repositories/gitlab-sign-in.png)](/docs/screenshots/git-repositories/gitlab-sign-in.png)

```sh frame="terminal" title="查找并绑定 GitLab 私库"
krun workers repository list --provider gitlab
krun workers repository set --workspace WORKSPACE_ID --worker WORKER_ID \
  --provider gitlab --repository group/subgroup/private-worker --ref main --directory . --private
```

将示例仓库路径换成你的仓库。GitLab 子组仓库使用完整路径。绑定完成后，确认 CLI 返回的 `authorization_status` 为 `connected`。

## 配置 Worker

使用 [Krun Access](/docs/guides/workers-access.html) 管理访客规则和服务令牌，用 `krun access dev` 模拟身份或用 `krun access token` 获取业务域的个人凭据。

| 命令 | 用途 |
| --- | --- |
| `workers environments list/get/create/update/delete` | 管理环境。用 `--env NAME` 选择目标，`create` 创建预览环境 |
| `workers previews-base get/update` | 配置新建预览环境继承的默认设置 |
| `workers configurations list/create/deploy` | 保存配置快照，或用指定快照与指定构建或版本发布 |
| `secret list/put/delete/bulk` | 管理环境或预览默认配置中的 Secret |
| `workers domains list/get/set` | 查看域名目录、读取或替换 Worker 域名选择 |
| `workers network list/set` | 查看和选择网络 profile |

更新环境的 `--vars-file` 接收 JSON 或 YAML 对象，`--r2-bindings-file` 接收 binding 名到桶名的映射。提供文件会替换对应的整组配置，空对象清空该组，省略则保留。版本元数据 binding 使用 `--version-metadata NAME`。环境更新用于准备后续版本。

已有 Hyperdrive 配置时，`workers environments update`、`workers previews-base update` 和 `workers configurations create` 都接受 `--hyperdrive-bindings-file`。文件是绑定名到配置 ID 的 JSON 或 YAML 映射，省略保留原绑定，`{}` 清空整组。若用 [Wrangler 直接部署](/docs/guides/workers-hyperdrive.html#使用-wrangler)，在项目配置里声明绑定即可。

### 管理与绑定 Hyperdrive 配置

也可以直接用 `krun hyperdrive` 管理 PostgreSQL Hyperdrive 配置，无需配置 Wrangler 兼容环境变量：

```sh
krun hyperdrive list --org "$ORG_ID" --workspace "$WORKSPACE_ID"
krun hyperdrive create postgres-todo-demo --org "$ORG_ID" --workspace "$WORKSPACE_ID" \
  --connection-string "$ORIGIN_DSN"
krun hyperdrive get "$HYPERDRIVE_ID" --org "$ORG_ID" --workspace "$WORKSPACE_ID"
krun hyperdrive delete "$HYPERDRIVE_ID" --org "$ORG_ID" --workspace "$WORKSPACE_ID"
```

创建配置后将返回的 32 位 `.id` 设为 `HYPERDRIVE_ID`。以下示例只写入一个 `DB` 绑定。需要保留其他 Hyperdrive 绑定时，先把它们一起写入文件。设置目标组织、工作空间、Worker、环境和已有配置的 32 位 ID，在 Bash 或 zsh 中执行。

```sh
: "${ORG_ID:?}" "${WORKSPACE_ID:?}" "${WORKER_ID:?}" "${ENV_NAME:?}" "${HYPERDRIVE_ID:?}"
bindings=$(mktemp -d)/hyperdrive.json
printf '{"DB":"%s"}\n' "$HYPERDRIVE_ID" >"$bindings"
```

选择下面一种方式。要更新环境草稿，执行以下命令。

```sh
krun workers environments update --org "$ORG_ID" --workspace "$WORKSPACE_ID" \
  --worker "$WORKER_ID" --env "$ENV_NAME" --hyperdrive-bindings-file "$bindings"
```

要单独保存快照，改用以下命令。

```sh
krun workers configurations create --org "$ORG_ID" --workspace "$WORKSPACE_ID" \
  --worker "$WORKER_ID" --env "$ENV_NAME" --name db --hyperdrive-bindings-file "$bindings"
```

核对返回的 `hyperdrive_bindings.DB`。更新环境后用新配置发布版本。创建快照后用返回的 `id` 作为 `CONFIG_ID`，按[配置快照发布步骤](/docs/guides/agent/cli-recipes.html#r2-与配置快照)选择代码版本并发布。验证接收流量的 Worker 能通过 `env.DB` 读写数据库。

### 管理 Secret

```sh
krun secret put API_TOKEN --org ORG_ID --workspace WORKSPACE_ID --worker WORKER_ID --env production < ./secret.txt
krun secret list --org ORG_ID --workspace WORKSPACE_ID --worker WORKER_ID --env production
```

`secret put` 读取标准输入或 `--file` 的内容。已有发布版本时，Secret 修改默认创建并提交新版本，可用 `--stage` 创建版本后暂缓部署。使用 `--previews-base` 修改新建预览环境的默认 Secret。

## 管理 API Key

以下命令管理组织级 Key。组织级 Key 不能访问工作空间资源。要给工作空间中的 Worker 授权，使用有权限的个人 Key 或参考[工作空间 Key 策略](/docs/guides/cloudflare-workers.html#创建可部署的-api-key)签发工作空间 Key。

```sh
krun keys list --org ORG_ID
krun keys create --org ORG_ID --name NAME --expires 24h --policy policy.yaml
krun keys show --id KEY_ID
krun keys revoke --id KEY_ID
```

`keys create` 的 `--policy` 文件是**策略对象本身**（不含 `name`、`expires_in`，这两个由 `--name`、`--expires` 传入），结构与控制台「API Keys」页一致：

```yaml
schema_version: 1
statements:
  - effect: allow
    actions: ['*']            # 只展开到 resource.kind 匹配的动作
    resource:
      kind: '*'              # 组织内全量；仅用于组织级资源
      organization_id: ORG_ID
      all_in_organization: true
    conditions: {}            # 可选 environments: [production] 限制目标环境
```

组织 Key 中的 `actions: ['*']` 只会展开到选择器 `kind` 匹配的动作，并与创建者当前权限取交集。即使使用 `all_in_organization: true`，也不能用于工作空间内的 Worker 部署。

`expires` 接受如 `24h` 的时长，或 `0` / `never` 表示永不过期。Key 明文只在创建输出中出现一次。

### 管理工作空间 Key

工作空间 Key 可通过 `--name` + `--expires` + `--policy` 创建，也可使用包含顶层 `name`、`expires_in`（秒数或如 `24h` 的时长）和 `policy` 的 `--file` 文件创建：

```sh
krun workspace-keys create --org "$ORG_ID" --workspace "$WORKSPACE_ID" \
  --name deploy-bot --expires 24h --policy policy.yaml
krun workspace-keys create --org "$ORG_ID" --workspace "$WORKSPACE_ID" --file key.yaml
krun workspace-keys list --org "$ORG_ID" --workspace "$WORKSPACE_ID"
krun workspace-keys revoke --org "$ORG_ID" --workspace "$WORKSPACE_ID" --id "$KEY_ID"
```

`--file` 与 `--name` / `--expires` 同时使用时，命令行参数可补充或覆盖文件中对应字段。`revoke` 返回 `{"id":"...","revoked":true}`。

## 对象存储

下面的示例会创建桶并上传文件。先用 `krun config show` 和 `krun whoami` 确认目标。使用命名配置时，为每条命令指定同一 `--profile`。准备 jq、cmp 和 `./logo.svg`，在终端设置上文的 `ORG_ID`、`WORKSPACE_ID` 和新桶名 `BUCKET_NAME`，确保下载路径不存在。`cmp` 退出码为 0 表示字节一致。绑定与清理见[常用操作](/docs/guides/agent/cli-recipes.html)。Worker 示例见 [R2 Workers 示例](/docs/guides/examples-r2-workers.html)。

```sh
set -eu
: "${ORG_ID:?目标组织 ID}" "${WORKSPACE_ID:?目标工作空间 ID}" "${BUCKET_NAME:?本次新桶名}"
krun r2 bucket create "$BUCKET_NAME" --org "$ORG_ID" --workspace "$WORKSPACE_ID"
krun r2 bucket list --org "$ORG_ID" --workspace "$WORKSPACE_ID"
bucket=$(krun r2 bucket info "$BUCKET_NAME" --org "$ORG_ID" --workspace "$WORKSPACE_ID")
BUCKET_ID=$(printf '%s' "$bucket" | jq -er 'select(.enabled) | .id')
krun r2 object put "$BUCKET_ID/images/logo.svg" --org "$ORG_ID" --workspace "$WORKSPACE_ID" --file ./logo.svg
krun r2 object list --org "$ORG_ID" --workspace "$WORKSPACE_ID" --bucket "$BUCKET_ID" --prefix images/
krun r2 object head "$BUCKET_ID/images/logo.svg" --org "$ORG_ID" --workspace "$WORKSPACE_ID"
krun r2 object get "$BUCKET_ID/images/logo.svg" --org "$ORG_ID" --workspace "$WORKSPACE_ID" --file ./downloaded.svg
cmp ./logo.svg ./downloaded.svg
```

对象路径的第一段可以是桶名或桶的 `id`，其余部分为完整对象键。`r2 bucket create` 返回体包含 `id`，可直接用 `jq -er .id` 提取。`r2 object list` 同时支持位置参数 `BUCKET` 和 `--bucket`。上传可用 `--file` 读取文件，或用 `--pipe` 从标准输入读取。下载可用 `--pipe` 输出原始字节，或用 `--file` 写入文件。覆盖本地文件需显式加 `--force`。使用 `r2 object delete` 删除对象，`r2 object url` 取得短期签名下载地址。使用 `krun r2 bucket delete "$BUCKET_ID" --org "$ORG_ID" --workspace "$WORKSPACE_ID"`（等价于 `r2 bucket update ... --enabled=false`）停用逻辑桶。

## 调用 API

对于尚无专用命令的操作，可调用有权限的 `/api/v1/` 接口：

```sh
krun api --method GET --path /api/v1/orgs
```

需要请求体时，用 `--file FILE` 提供 YAML 文件。自动化可设置 `KRUN_ENDPOINT` 和 `KRUN_TOKEN`；Token 使用 krun API Key，权限仍受 Key 策略和创建者权限限制。不要把凭据提交到仓库。

运行 `krun --help` 查看命令组，在具体命令后加 `--help` 查看参数。
