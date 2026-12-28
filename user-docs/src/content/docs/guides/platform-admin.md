---
title: 平台管理
description: 跨组织定位资源、排查发布与权限问题，查看 Grafana 指标和设置组织配额。
---

普通视图按组织、工作空间或身份目录授权列出可访问的组织和工作空间。同步部门还会单独列出本部门其他工作空间的名称。其他团队直接邀请你协作的工作空间仍会显示。系统管理员可以从右上角进入 **平台管理** 查看跨组织清单。普通视图的目录、功能入口和操作提示都按个人权限显示。资源操作仍由服务端逐项鉴权。

![① 全局搜索按名称、邮箱或 ID 检索，② 构建失败打开近 24 小时的失败任务，③ 切换资源池与探测看板](/docs/images/platform-overview.png)

## 在当前组织查找工作空间

普通视图只使用你作为组织成员或协作者获得的权限。未加入的部门空间只显示名称。
在普通视图点击 **创建工作空间** 后仍停留在普通视图。要管理本组织的其他空间，点击右上角 **平台管理**，再从左上角的组织切换器选择组织。

![① 部门目录中的未授权空间只显示名称，② 右上角切换到平台管理](/docs/images/platform-workspace-scope.png)

在 CLI 中比较个人和管理范围。将 `ORG_ID` 和 `WORKSPACE_ID` 替换为实际 ID。

```sh
krun workspace list --mine --directory-org ORG_ID
krun org permissions --org ORG_ID --mine
krun workspace permissions --org ORG_ID --workspace WORKSPACE_ID --mine
krun workspace list
```

加上 `--mine` 时不计入平台管理员权限。只有部门目录名称的空间不会出现在可操作列表中，也不能凭名称读取权限详情。省略 `--mine` 时使用当前凭据的完整权限。

## 查找其他组织

1. 在 **平台管理** 中点击左上角的组织切换器。
2. 输入组织名称、短名或 ID 的一部分。英文不区分大小写。
3. 点击结果或按回车进入首条结果。页面顶部显示正在管理的组织。点击 **返回我的组织** 回到普通视图。

![① 打开组织切换器，② 输入短名，③ 选择匹配的组织](/docs/images/platform-organization-search.png)

也可以在 **组织目录** 搜索后点击 **进入组织**。按工作空间查找时，打开 **全平台工作空间**，输入工作空间名称或 ID，点击 **搜索**。

## 查找最新创建的资源

进入 **平台管理 → 资源管理 → 全平台 Workers**，第一行是最新创建的 Worker。输入名称、ID 或组织后点击 **搜索**，匹配项仍按创建时间从新到旧排列。重新部署不会改变 Worker 的位置。

![① 进入全平台 Workers，② 查看第一行的创建时间](/docs/images/platform-workers-order.png)

全平台 Bucket、Hyperdrive 和 API 密钥也按创建时间倒序排列。普通视图下，多个工作空间的资源合并后再排序。全局搜索中没有创建时间的结果排在最后。

## 定位请求或发布异常

1. 打开 **全局搜索**，输入域名、Worker 名称、工作空间 ID 或用户邮箱。点击 **打开** 查看对应清单。**全平台域名** 展示路径规则、目标 Worker、生产版本及资源池。未绑定 Worker 的域名可能只有外部目标。
2. 从 **构建与发布** 按状态筛选，点击任务名称或 **详情** 查看排队和执行时间。通过 **打开** 进入有权访问的 Worker，查看日志与制品、版本及发布传播。**后台清理** 可查重试次数和下次调度时间。
3. 在 **平台概览** 切换 **请求与用量** 和 **资源池与探测**。可选择最近一小时、一天、七天或三十天。Grafana 负责时序数据、告警和通知。**系统信息** 显示当前控制面副本的数据库连接和依赖配置。**运行实例** 展示控制面记录的连接与部署确认数。连接新鲜不代表全池已收到某次发布。
4. **全平台 Bucket** 中的 **统计用量** 按需读取一页对象元数据。点击 **继续统计** 累加下一页，直到不再显示加号。对象在统计期间可能变化。**全平台 Hyperdrive** 只显示脱敏目标和绑定关系。

### CLI 查询

安装 krun CLI。交互登录执行 `krun login --endpoint {{KRUN_ORIGIN}}`。无浏览器的终端可运行 `krun login --endpoint {{KRUN_ORIGIN}} --device --browser=false` 并在另一设备确认。自动化使用已授权的 CLI 会话和 `KRUN_ENDPOINT`，系统管理接口不接受 API Key。下列命令使用 POSIX shell。先通过清单找到实际 ID，再替换示例值。

普通视图对应以下两个列表命令。省略 `--mine` 时列出当前凭据能访问的全部条目。系统管理员可用后两条命令搜索组织和工作空间，将 `analytics` 换成要查找的名称或 ID。

```sh
krun org list --mine
krun workspace list --mine
krun platform usage --q analytics
krun platform spaces --q analytics
```

平台概览和其他查询命令如下。

```sh
krun platform overview
krun platform info
krun platform search --q example
krun platform people
krun platform spaces
krun platform domains
krun platform hyperdrive
krun platform workers --limit 20
krun platform buckets --limit 20
krun platform activity --category build --status failed
krun platform instances
krun platform cleanup --status retry
krun platform usage --month 2026-12
krun platform risks
krun platform api-keys --status active
krun platform providers
krun directory-mappings list
krun groups list --system
krun roles list --system
```

`overview` 返回业务计数和已配置的 Grafana 链接。资源清单的顺序与控制台一致。分页清单使用 `--limit 20`，下一页将上次响应的 `next_after` 原样传给 `--after`，并保留相同的搜索条件。以下命令把 `ORG`、`WS`、`BUCKET`、`USER_ID` 分别替换成上面清单中的组织、工作空间、桶和用户 ID。

```sh
ORG=org-example
WS=ws-example
BUCKET=bkt-example
USER_ID=usr-example
krun platform bucket-usage --org "$ORG" --workspace "$WS" --id "$BUCKET"
krun audit --system --actor "$USER_ID" --decision deny
krun audit --system --sensitive true
```

对象统计每页最多 200 个对象，响应为当页的 `objects` 和 `bytes`。若 `truncated` 为真，下一次命令追加 `--after` 和返回的 `cursor`，各页分别累加。

## 核对账号、授权和审计

**系统用户** 中点击姓名查看直接成员关系、授权记录及有效密钥数。**系统用户组** 管理组成员。**管理员授权** 只授予平台级管理员角色，请先核对用户或组 ID。交接时先确认接任者能登录再撤销原授权。**权限诊断** 按用户、资源、动作和环境模拟会话权限，不代替具体 API Key 的校验。

![① 停用操作需要确认，② 权限诊断会预填该用户的 ID](/docs/images/platform-user.png)

**全平台审计** 支持时间、主体、组织、资源、请求 ID、动作和决策筛选。导出继承已提交的筛选条件，默认脱敏。只查看最近七天中匹配的最新 5,000 条。授权允许不保证异步任务完成，请同时核查任务状态。普通读取请求不逐条写入审计。**密钥风险** 标识有效且无过期时间、七天内到期或包含通配策略的密钥，核对实际策略后再决定是否撤销。

```sh
cat >diagnose.json <<JSON
{"user_id":"$USER_ID","resource_kind":"workspace","resource_id":"$WS","action":"worker.list","environment":"global"}
JSON
krun platform diagnose --file diagnose.json
```

仅在核对影响后执行下列停用命令。恢复时将 `disabled` 改成 `active`。最后一位有效管理员受保护，返回 HTTP 409 `LAST_ADMIN` 时需先完成交接。

```sh
printf '%s\n' '{"status":"disabled"}' >account.json
krun platform user --id "$USER_ID" --file account.json
```

## 迁移工作空间

**全平台工作空间 → 详情** 中选目标组织并创建计划。进入 **工作空间迁移**，核对源组织、目标组织和阻塞项。双方批准后执行。目录映射由 **身份目录** 管理，登录源配置来自主 YAML。迁移会影响继承权限并使机器密钥和待处理邀请失效。用 CLI 时，先从组织目录确认目标 ID。

```sh
TARGET=org-target
printf '{"workspace_id":"%s","source_organization_id":"%s","target_organization_id":"%s"}\n' "$WS" "$ORG" "$TARGET" >plan.json
krun workspace-transfers plan --file plan.json
```

把 `TRANSFER`、`DIGEST` 换成响应的 `transfer_id`、`plan_digest`。每次批准或执行前先查询最新 `revision`，下例假设从 1 开始且无并发修改。批准需对应组织权限。存在阻塞项时先处理阻塞再核对计划。

```sh
TRANSFER=wst-example
DIGEST=replace-with-plan-digest
krun workspace-transfers get --id "$TRANSFER"
printf '{"side":"source","expected_revision":1,"plan_digest":"%s"}\n' "$DIGEST" >source.json
krun workspace-transfers approve --id "$TRANSFER" --file source.json
printf '{"side":"target","expected_revision":2,"plan_digest":"%s"}\n' "$DIGEST" >target.json
krun workspace-transfers approve --id "$TRANSFER" --file target.json
printf '{"expected_revision":3,"plan_digest":"%s"}\n' "$DIGEST" >execute.json
krun workspace-transfers execute --id "$TRANSFER" --file execute.json
```

## 设置配额与导出月报

打开 **用量与配额**，选择 UTC 月份，搜索组织，点击 **导出 CSV**。月构建次数和运行秒数只统计当前仍保留的构建记录，其他列为当前值。制品字节为构建制品大小，与 Bucket 内业务对象容量分开计算。

![① 输入各项上限，② 点击保存配额](/docs/images/platform-limits.png)

配额默认 0，表示无限制。降低上限不会删除已有数据。执行写入前请先查询并核对当前值和 `revision`。下例用于首次设置，后续修改需提交最新修订号以及全部四项上限。

```sh
krun platform usage --q "$ORG"
printf '%s\n' '{"workers":50,"buckets":10,"active_builds":4,"artifact_bytes":10737418240,"revision":0}' >limits.json
krun platform limits --org "$ORG" --file limits.json
krun platform usage --q "$ORG"
```

成功时确认 `revision` 增加、四项上限与预期一致。HTTP 409 `REVISION_CONFLICT` 时重新查询并核对最新值。HTTP 409 `ORGANIZATION_LIMIT` 表示达到组织上限，请释放资源、等待构建结束或由管理员调整限额。
