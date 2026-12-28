# Workspace API 与 CLI

Organization 管理下属 Workspace。Organization 和 Workspace 使用稳定 ID，显示名允许重复。手动 Organization 可另设唯一短名。Workspace ID 同时是 Cloudflare API 适配层的 `account_id`。资源路径同时核对 Organization、Workspace 和资源的实际归属。

组织成员（目录同步用户需启用自建）和组织管理员可创建 Workspace。工作空间管理员可邀请已有 krun 用户。被邀请人用自己的 Session 接受后获得该 Workspace 的成员资格。viewer 可查看目录和资源。developer 可开发和构建 Worker。受邀成员不会取得父组织的成员关系和权限。组织的身份来源限制在邀请、接受和访问时生效。

个人 Key 通过 Session 签发。默认跟随用户的当前资源权限，也可以通过 `policy` 收窄到指定 Workspace、资源、动作和环境。撤销 Workspace 成员关系后，Session 和已经签发的个人 Key 都立即失去该成员关系所授予的权限。机器 Key 由 Workspace 持有，可在创建者停用后继续使用，签发时要写明权限。两类 Key 有效期为 60 秒到 90 天，secret 仅在签发和轮换时返回。

新建 Worker 必须指定 Workspace，服务端不会自动选择或创建 Workspace。没有 Workspace 的存量 Worker 无法读取、修改、构建、发布或调用，运行池也不再为其下发可用路由。升级前请先核查并清理旧资源，升级不会自动迁移或删除它们。CLI 支持将完整的 `resource_path` 传给 `--worker` 或 `workers get --id`。

## API

| 方法与路径 | 输入与结果 |
| --- | --- |
| POST /api/v1/orgs/{org}/workspaces | Session。需要 workspace.create。输入 name，成功返回 201 和 workspace_id。按成员自建权限创建时，若无全空间授权则在同一事务中取得 workspace_admin。兼任系统管理员的成员也能在普通视图看到自建空间。仅凭系统权限代建不新增个人授权。创建成功的 `workspace.create` 审计记录包含操作者、所属组织和新空间 ID |
| GET /api/v1/me/workspaces | 默认返回当前凭据可读的工作空间。加 `?view=mine` 时忽略系统管理员角色，对应 `krun workspace list --mine`。可用 `organization_id` 限定组织 ID，仍需满足访问权限。登录会话在 `view=mine` 时可附加 `directory_org=ORG_ID` 查询当前同步部门的其他工作空间名称，单独返回在 `directory` 中。目录只返回名称，平台管理员也不例外。`manage_members` 同样按当前视图计算。不向 API Key 提供名称目录 |
| GET /api/v1/orgs/{org}/workspaces/{workspace} | 返回有权读取的 Workspace |
| GET /api/v1/orgs/{org}/workspaces/{workspace}/permissions | 需要 workspace.read。返回 workspace_id 和当前凭据的产品动作布尔表 actions，以及有权读取的 route_zones（id、name、can_edit）。控制台据此显示产品入口和路由区域。加 `?view=mine` 排除系统授权，对应 `krun workspace permissions --org ORG --workspace WS --mine` |
| GET /api/v1/orgs/{org}/workspaces/{workspace}/role-assignments | 管理员 Session。返回当前空间的显式授权，按主体类型、主体 ID、角色和授权 ID 排序。workspace_admin 标记 revoke_blocked，需在组织级撤销 |
| POST /api/v1/orgs/{org}/workspaces/{workspace}/role-assignments | 管理员 Session。写入用户或用户组的产品角色，201 返回 assignment_id 等字段 |
| DELETE /api/v1/orgs/{org}/workspaces/{workspace}/role-assignments/{assignment} | 管理员 Session。成功返回 204。其他空间的授权 ID 返回 404，撤销 workspace_admin 返回 403 |
| PATCH /api/v1/orgs/{org}/workspaces/{workspace} | 输入 expected_revision、name 或 admission 更新名称或准入策略 |
| POST /api/v1/orgs/{org}/workspaces/{workspace}/invitations | 管理员 Session。输入 user_id、role，返回邀请 ID，七天内有效 |
| GET /api/v1/orgs/{org}/workspaces/{workspace}/members 或 invitations | 管理员 Session。列出显式成员或未过期的邀请 |
| POST /api/v1/orgs/{org}/workspaces/{workspace}/invitations/{invitation}/accept | 仅指定接收人的 Session 可消费，返回成员关系 |
| DELETE /api/v1/orgs/{org}/workspaces/{workspace}/members/{user} | 管理员 Session。移除成员关系 |
| GET、POST /api/v1/orgs/{org}/workspaces/{workspace}/workers 或 models | 查询目录或创建资源 |
| GET、PATCH /api/v1/orgs/{org}/workspaces/{workspace}/workers/{id} 或 models/{id} | 按实际资源授权，更新请求使用 expected_revision |
| DELETE /api/v1/orgs/{org}/workspaces/{workspace}/models/{id} | 删除模型 |
| DELETE /api/v1/cloudflare/client/v4/accounts/{workspace}/workers/workers/{id} | 删除 Worker |
| GET、POST /api/v1/me/api-keys | Session。列表或签发，签发输入 name、expires_in 和可选 policy |
| GET、PATCH、DELETE /api/v1/me/api-keys/{key} | Session。查看、收窄、撤销 |
| GET、POST /api/v1/orgs/{org}/workspaces/{workspace}/api-keys | 管理员 Session。查看机器 Key 或通过显式 policy 签发 |
| GET、PATCH、DELETE .../api-keys/{key} | 管理员 Session。查看、收窄、撤销机器 Key |
| POST .../api-keys/{key}/rotations | Session。两类 Key 均可轮换，输入 expected_revision 和可选 overlap_seconds（最多 900） |
| POST .../api-keys/{key}/policy-replacements | 管理员 Session。输入 expected_revision 和 policy，替换机器 Key 的策略并立即轮换 |
| PUT、DELETE /api/v1/orgs/{org}[/workspaces/{workspace}]/access-blocks/{user} | 管理员 Session。阻止或恢复该用户在指定范围的访问 |

`admission` 支持 `require_org_membership`、`disable_personal_keys` 和 `disable_machine_keys`。组织与 Workspace 的限制同时生效。Worker 版本、构建和发布沿用 Worker 详情下的路径。Cloudflare 接口的路径和覆盖范围见[协议适配](cloudflare-api.md)。

## 控制台

左侧打开「工作空间」。在列表右上角或空列表提示下方点击「创建工作空间」，核对组织，填写名称并提交。详情页按当前权限列出可用的产品入口。进入产品时自动筛选当前空间。

![① 独立入口，② 搜索，③ 管理能力，④ 创建](../user-docs/public/images/workspace-hub.png)

![① 组织，② 名称，③ 提交](../user-docs/public/images/workspace-create.png)

![① 所属组织和 ID，② 产品入口，③ 内部授权，④ 协作者邀请](../user-docs/public/images/workspace-detail.png)

1. 切换到目标组织，在左侧的计算、存储、数据库和网络分组中打开所需资源。列表汇总该组织下你有权查看的资源。
2. 用「按工作空间筛选」缩小范围。切换资源页或刷新时会保留筛选，切换组织后会回到所有工作空间。列表的「工作空间」列和资源详情顶部均显示实际归属。可在「工作空间」详情查看 Wrangler 与 Cloudflare API 使用的 Account ID。
3. 创建资源时，如果你在当前 Workspace 有创建权限，表单会默认选中它。确认或更换 Workspace 后，再填写资源配置。如果当前没有可用的 Workspace，先从提示进入「创建工作空间」，或请组织管理员创建并授予访问权限。

![① 打开 Workers，② 按工作空间筛选，③ 查看列表中每条资源的归属](../user-docs/public/images/workspace-collaboration.png)

![① 创建资源时自动选中的工作空间](../user-docs/public/images/workspace-resource-create.png)

Workspace 管理员可以打开「工作空间」，选中一个 Workspace，展开「工作空间协作者」，搜索并选择已有用户或粘贴本地 ID 并生成邀请链接。接收者登录自己的账号后打开链接并接受邀请。

工作空间管理员可用 `krun users search --org ORG_ID --workspace WORKSPACE_ID --query lin` 查同事。邀请外部协作者时添加 `--invite` 并给出完整 LDAP 账号或已验证邮箱。核对结果后将 `user_id` 用于授权或邀请。详见[用户搜索接口](auth-api.md#搜索本地用户)。

## 工作空间角色

组织管理员可针对一个工作空间授予 `workspace_admin`。工作空间管理员可将下表中的产品角色分配给本组织的用户或用户组。角色叠加，撤销一项不影响其他来源。

| 角色 | 权限 |
| --- | --- |
| `workers_read` / `developer` | Workers、版本、源码和日志只读 / 额外允许新建、修改、生成版本和构建 |
| `workers_deploy` / `workers_admin` | 查看、发布、回滚和调用 / 额外允许开发和删除 |
| `workers_platform_read` / `workers_platform_admin` | Workers、应用域名、R2 和 Hyperdrive 的组合只读或管理，不含成员、密钥、Access 或模型管理 |
| `r2_read` / `r2_admin` | 查看对象 / 管理桶和读写删除对象 |
| `hyperdrive_read` / `hyperdrive_admin` | 查看 / 管理 Hyperdrive 配置 |
| `domains_read` / `domains_admin` | 查看 / 管理应用域名 |
| `zone_routes_read` / `zone_routes_edit` | 查看 / 编辑指定 Zone 的 Workers 路由。必须传 conditions.zone_id |
| `access_read` / `access_admin` | 查看 / 管理 Worker Access 配置 |
| `models_read` / `models_admin` | 查看 / 管理模型目录 |

在「工作空间角色授权」中选择组织内的用户或用户组，搜索同事或填写用户组 ID，再选产品角色。授权需 `workspace.member.manage` 和登录会话，路径决定范围。向 `POST /api/v1/orgs/{org}/workspaces/{workspace}/role-assignments` 发送以下 JSON，替换示例 ID。列表只显示直接绑定在该空间的策略。邀请成员另见 `members`，当前凭据能做什么见 `permissions`。

```json
{"subject_kind":"user","subject_id":"usr-example","role_id":"hyperdrive_read"}
```

![① 展开授权，② 用户 ID，③ 角色，④ 授权](../user-docs/public/images/workspace-product-roles.png)

### 仅授权指定 Zone

在同一工作空间授权接口提交以下请求。Zone ID 从管理员的 `permissions.route_zones` 获取，须属于目标工作空间已启用的应用域名区域。仅这两个路由角色接受 `conditions.zone_id`，不能附加环境条件。

```json
{"subject_kind":"user","subject_id":"usr-example","role_id":"zone_routes_read","conditions":{"zone_id":"ZONE_ID"}}
```

```sh
krun workspace permissions --org ORG_ID --workspace WORKSPACE_ID
krun workspace grant --org ORG_ID --workspace WORKSPACE_ID --subject USER_ID --role zone_routes_read --zone-id ZONE_ID
```

![① 用户，② 路由角色，③ 选择区域，④ 授权](../user-docs/public/images/zone-grant.png)

只读角色可在空间详情查看该区的路由规则和目标脚本。编辑角色支持用 Cloudflare 兼容 API 修改该区的路由，关联脚本仍需目标 Worker 的 `worker.update`。对其他区域、源站规则和自定义域名的操作需要额外授权。机器 Key 策略不支持按 Zone 授予这两个角色。

![① 路由区域，② Zone ID，③ 规则和脚本](../user-docs/public/images/zone-routes.png)

### 管理员授权

授予或撤销 `workspace_admin` 需在组织级「角色授权」操作。组织管理员可向 `POST /api/v1/orgs/{org}/role-assignments` 提交以下 JSON，通过 `DELETE /api/v1/orgs/{org}/role-assignments/{assignment}` 撤销。

```json
{"subject_kind":"group","subject_id":"group-example","role_id":"workspace_admin","scope_kind":"workspace","scope_id":"ws-a"}
```

![① 资源范围，② 工作空间 ID，③ 角色](../user-docs/public/images/organization-product-roles.png)

跨组织转移遇到 `WORKSPACE_POLICIES_ACTIVE` 时，先由组织管理员撤销该空间的角色授权（包括自建时自动授予的 `workspace_admin`），再重新创建转移计划。转移后由新组织按需重新授权。

工作空间机器 Key 需要显式申请 `hyperdrive.read` 或 `hyperdrive.manage`。旧 Key 只含 `worker.list` 或 `worker.create` 的，需单独授权并轮换。Cloudflare 适配接口对应权限组为 `hyperdrive-read` 和 `hyperdrive-write`。

## OIDC 目录

平台管理员在 **平台管理 → 身份目录** 查看登录来源、标识字段和目录命名空间。来源配置只从主 YAML 加载，修改配置后重新部署。可通过 `krun platform providers` 查看生效摘要，使用 `krun directory-mappings list` 检查映射。

`user_id_claim` 可填写 `preferred_username` 等经过验证的 ID Token 字段。账号仍凭 OIDC `sub` 绑定到本地 ID，用户名变更后权限随原账号保留。留空时使用 `sub`。

每个 OIDC Provider 都可以单独配置 `organization_sync`，并从验证后的 ID Token 或 UserInfo 读取该公司的字段。省略这段配置时，只使用该 Provider 登录。完整配置见 [OIDC 配置样例](../config/example.yaml)。

| 配置 | 行为 |
| --- | --- |
| `organization.id_claim` / `workspace.id_claim` | 读取稳定的外部 ID。系统用目录命名空间、对象类型和外部 ID 查找映射。 |
| `organization.name_claim` / `workspace.name_claim` | 读取显示名。组织名称最多 512 字节，Workspace 名称最多 128 字节，均按 UTF-8 计算。外部 ID 保持稳定时，下次登录同步改名。 |
| `organization.full_name_claim` | 可选。读取组织全名或完整路径，最多 512 个 UTF-8 字节。可与 `name_claim` 指向同一字段。仅用于组织，需同时配置 `id_claim` 和 `name_claim`。 |
| `organization.auto_create` / `workspace.auto_create` | 分别控制是否在首次登录时创建未映射的组织和 Workspace。默认关闭。 |
| `organization.auto_membership` / `workspace.auto_membership` | 分别控制是否授予组织成员或 Workspace 只读成员资格。默认关闭。 |

设置 `first_member_admin: true` 且启用组织自动创建和自动加入后，只有首次创建映射的登录者取得组织管理员角色。设置 `member_create_workspace: true` 允许本部门成员自行创建工作空间。两个开关默认关闭。未配置 workspace 同步时，部门起初为空。目录有效期默认 3600 秒，过期或转部门后，仅凭目录身份生效的权限失效。授权记录保留，成员资格恢复后可重新生效，永久撤权应删除相应授权。

例如，设置 `name_claim: org_name` 和 `full_name_claim: org_chain` 后，控制台默认显示部门名称，鼠标移到左上角组织名称上时显示完整路径。目录按外部 ID 匹配组织，只有路径变化时也会在下次登录同步。未配置全名、全名为空、超限或与显示名相同时，组织接口省略 `full_name`，客户端显示 `name`。组织短名 `short_name` 仍用于寻址。

可以关闭自动建组织，将外部组织 ID 事先映射到现有组织，再开启自动创建 Workspace 和自动加入。单一组织的 Provider 也可以配置 `organization.fixed_id` 指向现有组织。

成功重新同步后，已有 Session 和个人 Key 会读取该用户最新的目录授权。未重新登录时，目录授权到期后失效。手动邀请的成员权限独立记录。平台正式身份源默认要求注册邀请，只对可信来源显式启用 `registration: jit`。

目录 ID 更换时，系统管理员可在一个批次停用旧映射并将新 ID 绑定到原对象。先用 `krun directory-mappings list` 获取当前映射及 revision，再创建 `directory-change.json`。把命令中的示例 ID 和 revision 替换成查询结果。

```json
{
  "mappings": [
    {"namespace":"company","kind":"organization","external_id":"dept-old","target_id":"org_example","active":false,"revision":1},
    {"namespace":"company","kind":"organization","external_id":"dept-new","target_id":"org_example","active":true,"revision":0}
  ]
}
```

`krun directory-mappings batch --file directory-change.json` 使用 `POST /api/v1/system/directory-mappings/batch` 原子提交最多 100 条映射。新 ID 的 revision 为 0。停用旧映射会撤销对应目录授权，用户重新使用新 claim 登录后获得目录权限。

## 跨组织迁移

`POST /api/v1/workspace-transfers` 接受 `workspace_id`、`source_organization_id`、`target_organization_id`。`GET /api/v1/workspace-transfers/{transfer}` 返回计划、revision、`plan_digest` 和阻塞条件。双方组织管理员分别向 `/{transfer}/approvals` 提交 `side`、`expected_revision` 和 `plan_digest`。每次批准后，采用响应返回的最新 revision。两方批准后，提交相同摘要和最新 revision 到 `/{transfer}/execute`。

迁移保留 Workspace、Worker、Version 和 Model ID。Worker 的运行时命名空间使用 Workspace ID，制品、静态资产、Secrets、绑定、运行池和现有域名随 Workspace 保持可用。源组织的继承授权失效，目标组织的继承授权生效。待接受邀请、Workspace 机器 Key 和未完成的资产上传凭据会失效。

已有生产发布可以继续承流。执行迁移时，控制面校验 Workspace 归属修订，并使用同一行的数据库锁阻止并发管理写入越过切换。带旧组织路径的请求在切换后返回 `404`，在切换前已通过授权的 Worker 写入若在切换后提交则返回 `409 WORKSPACE_OWNERSHIP_CHANGED`。Cloudflare 客户端继续使用原 Account ID。

| 迁移阻塞项 | 处理方式 |
| --- | --- |
| `WORKER_BUILD_IN_PROGRESS` 或 `WORKER_RELEASE_IN_PROGRESS` | 等待构建或发布提交完成后重试。已提交的版本可在迁移后继续传播 |
| `WORKER_REPOSITORY_AUTHORIZATION_ATTACHED` | 解除源组织下的 Worker 仓库绑定，迁移后按目标组织的授权重新绑定 |
| `DIRECTORY_MAPPING_ACTIVE` | 停用 Workspace 的旧目录映射，然后创建新计划 |

阻塞项可从计划的 `blockers` 读取。执行时若阻塞项仍存在，会返回 `409 WORKSPACE_TRANSFER_BLOCKED`，归属保持原值。

CLI 依次使用 `krun workspace-transfers plan --file plan.json`、`krun workspace-transfers get --id "$TRANSFER_ID"`、`krun workspace-transfers approve --id "$TRANSFER_ID" --file approval.json` 和 `krun workspace-transfers execute --id "$TRANSFER_ID" --file execute.json`。JSON 字段与以上 API 一致，`TRANSFER_ID` 使用计划结果的 `transfer_id`。

## CLI

以下命令使用安装好的 `krun`。先通过 `krun login` 登录，把 `ORG_ID`、`GUEST_USER_ID` 替换成实际组织和已有用户 ID。创建结果中的 `workspace_id` 作为 `WS_ID`，邀请结果中的 `invitation_id` 作为 `INVITATION_ID`。

管理员创建 Workspace、资源和邀请：

```sh
krun workspace create --org "$ORG_ID" --name Orders
krun workers create --org "$ORG_ID" --workspace "$WS_ID" --name orders-api
krun models create --org "$ORG_ID" --workspace "$WS_ID" --name Catalog
krun workspace invite --org "$ORG_ID" --workspace "$WS_ID" --user "$GUEST_USER_ID" --role viewer
krun workspace invitations --org "$ORG_ID" --workspace "$WS_ID"
krun workspace members --org "$ORG_ID" --workspace "$WS_ID"
```

查看当前凭据的产品权限。工作空间管理员可授予产品角色，查询后用目标 `assignment_id` 撤销。后两条命令演示组织管理员如何为组授予及移除空间管理权。将 `GROUP_ID`、`USER_ID`、`ASSIGNMENT_ID` 和 `ADMIN_ASSIGNMENT_ID` 替换为实际 ID。

```sh
krun workspace permissions --org "$ORG_ID" --workspace "$WS_ID"
krun workspace grant --org "$ORG_ID" --workspace "$WS_ID" --subject-kind user --subject "$USER_ID" --role hyperdrive_read
krun workspace roles --org "$ORG_ID" --workspace "$WS_ID"
krun workspace revoke --org "$ORG_ID" --workspace "$WS_ID" --id "$ASSIGNMENT_ID"
krun roles grant --org "$ORG_ID" --scope-kind workspace --scope-id "$WS_ID" --subject-kind group --subject "$GROUP_ID" --role workspace_admin
krun roles revoke --org "$ORG_ID" --id "$ADMIN_ASSIGNMENT_ID"
```

受邀用户用自己的登录会话接受邀请并查看资源：

```sh
krun workspace accept --org "$ORG_ID" --workspace "$WS_ID" --id "$INVITATION_ID"
krun workspace list
krun models list --org "$ORG_ID" --workspace "$WS_ID"
krun personal-keys create --name OrdersCLI --expires 24h
```

无人值守读取可从秘密管理器向进程注入 `KRUN_TOKEN`，再执行 `krun models list --org "$ORG_ID" --workspace "$WS_ID"`。签发、接受邀请和撤销等操作要求登录会话。

把 `ws_example` 换成目标 Workspace ID，将下列内容保存为 `workspace-key.json`。策略只授予 Workspace 读取与 Worker 列表权限。按资源 ID 添加更细粒度的规则，避免向当前及未来所有资源授权。

```json
{
  "name": "inventory",
  "expires_in": 3600,
  "policy": {
    "schema_version": 1,
    "statements": [
      {"effect":"allow","actions":["workspace.read","worker.list"],"resource":{"kind":"workspace","workspace_id":"ws_example","ids":["ws_example"]}}
    ]
  }
}
```

`krun workspace-keys create --org "$ORG_ID" --workspace "$WS_ID" --file workspace-key.json` 签发机器 Key。也可以用 `krun personal-keys create --file workspace-key.json` 签发带相同上限的个人 Key。

- `401 UNAUTHENTICATED` 表示凭据无效、已过期、撤销或用户停用，检查凭据并重新登录。
- `403 PERMISSION_DENIED` 表示会话类型、身份来源或角色不满足操作权限，检查当前凭据及所需授权。
- `404 RESOURCE_NOT_FOUND` 表示对象不可见、路径归属不匹配或邀请已失效，核对目标 ID 并使用邀请绑定的用户。
- `409 WORKSPACE_INVITATION_EXISTS` 或 `WORKSPACE_MEMBER_EXISTS` 表示已有有效邀请或成员关系，使用原邀请或当前成员资格。
