# 控制服务事务存储

控制面按**一实体一行**存放在 PostgreSQL。`State` 不再是持久化文档，而是「本次请求可能碰到的行」的工作副本：`Update` 只加载相关分区，执行回调，然后只写回发生变化的行。

设计约束见 [AGENTS.md 第 9 节](../AGENTS.md)：不用外键、事务尽力而为、构建/发布状态最终一致、不留无界数据、热路径不写。

## 代码分层

HTTP 入口位于 `internal/control`，认证、IAM、Workers、仓库、Runtime 配置及审计均有独立业务模块；网络和 SDK 实现集中在 `internal/adapters/`。完整边界见 [代码架构](architecture.md)。

`internal/storage` 集中连接池、SQL、行映射、事务、CAS、租约和清理，对外不暴露驱动类型。共享实体在 `internal/domain`。待提交登录、审计和密文排除在 JSON 之外；授权缓存由授权模块持有，不属于 `State` 或存储层。

`control/models.go` 和 `control/storage.go` 保留命令入口使用的类型转接。表结构与查询的定位入口见 [storage 包说明](../internal/storage/README.md)。边界测试递归检查全部模块的依赖，并禁止 HTTP handler 直接修改实体。

## ORM 与表模型

Bun 只在存储层使用，连接适配复用现有 pgx 连接池；原生批量查询与 ORM 共用连接上限，不额外创建独立业务连接池。

- `internal/storage/models/*_gen.go` 为全部基线表提供类型化行模型，包含列名、主键、JSONB、数组和可空时间映射。共享 domain 类型不带 ORM 标签。
- 模型由唯一 DDL 生成：`go generate ./internal/storage/models`；`make check-storage-models` 和 `make test` 会检查模型是否过期。不能手改生成文件来变更表结构。
- IAM 实体及关联、身份来源、会话和浏览器、登录挑战、仓库连接的普通读写，以及 ORM 事务内的审计写入使用模型。写入显式指定更新列，空字符串、`false` 和 `NULL` 都能被正确保存。
- revision 校验、唯一键冲突和影响行数仍显式处理。没有通用 `Save`、自动关联保存、级联删除、自动建表或迁移。
- 组织和工作空间列表由 [catalog.go](../internal/storage/catalog.go) 使用 Bun 模型一次生成查询模板。pgx 在请求时绑定用户 ID 和密钥 ID，与其他 IAM 查询一起通过 `pgx.Batch` 发送。普通工作空间查询按工作空间授权和管理权限加载对应的父组织。可选的 `directory_org` 用第三个绑定参数指定一个组织，仅当目录授权有效时加载该组织的额外候选行。应用层独立检查来源、屏蔽与读取权限，未授权名称不进入可用账号列表。
- 其他有范围的批量读取、Workers 条件状态迁移、刷新租约、队列认领、配置增量和清理继续使用专用 PostgreSQL 语句。ORM 与这些语句的边界集中在存储层，不扩散到业务包。

ORM 的映射测试对照真实数据库列集，并验证后续 CAS 失败会回滚前面的写入、零值和空值不会被忽略、连接被及时归还。

## 分区

IAM 与 Workers 是两套独立分区，**不共享事务**：

| 分区 | 表 |
| --- | --- |
| IAM | `krun_users`、`krun_organizations`、`krun_org_sources`、`krun_members`、`krun_groups`、`krun_group_members`、`krun_assignments`、`krun_resources`、`krun_api_keys`、`krun_api_key_credentials`、`krun_invitations`、`krun_identity_sources`、`krun_identity_providers`、`krun_meta` |
| Workers | `krun_workers`、`krun_worker_domains`、`krun_worker_environments`、`krun_worker_secret_versions`、`krun_worker_environment_secrets`、`krun_worker_builds`、`krun_worker_build_private`、`krun_worker_artifacts`、`krun_worker_versions`、`krun_worker_deployments`、`krun_worker_version_secrets`、`krun_worker_operations`、`krun_worker_history`、`krun_worker_idempotency`、`krun_repository_connections`、`krun_repository_connect_states` |
| 会话（不属于任何分区） | `krun_sessions`、`krun_browsers`、`krun_login_states`、`krun_email_logins`、`krun_oauth_authorizations`、`krun_oauth_grants`、`krun_oauth_refresh_tokens` |
| 组织邀请（类型化方法，不进入 State） | `krun_org_invitation_links`、`krun_org_invitation_redemptions`；邀请、名额、成员和直接角色在有界 IAM 事务内提交 |
| Runtime 资源分发 | `worker_runtime_bindings`、`worker_runtime_generations`、`worker_runtime_notifications`、`worker_runtime_route_dirty`、`worker_runtime_sessions`、`worker_runtime_resource_acks` |
| 审计与回收 | `krun_audits`、`worker_asset_objects`、`worker_retention_scopes` |

仓库 OAuth 的访问令牌与刷新令牌使用 `workers.secrets_keys` 中的版本化密钥做 AES-256-GCM
加密。加密验证绑定用户、仓库提供商与字段。轮换时保留旧密钥版本，已有连接仍可读取，新连接
及刷新后的令牌使用当前密钥。旧库按 schema fingerprint 校验，受支持的版本可显式升级。

构建日志正文仅存于对象存储；`krun_worker_build_private` 只保留 `log_key` 引用，不含日志正文列。

`internal/storage/schema.sql` 是当前结构快照和模型生成输入。空库直接执行 `migrations/0001_initial.sql`，之后按迁移记录增量升级。

## 读路径

- 认证：会话/API Key 按键查询；登录只加载当前 identity 和邀请，常用请求按 actor / organization / service 过滤；批量行解码复用 `pgx.Batch`，不读取全平台站点。边缘配置投影显式接收 service ID 列表，不通过修改 SQL 文本插入过滤条件。
- `seen_at` 用**节流写**：`UPDATE ... WHERE seen_at < now() - interval '30 seconds'`，不是每请求都写。读请求本身不持久化任何状态。
- 站点列表与详情在分区内进一步按资源范围过滤；资源列表默认每页 100 条，以 `next_after` 翻页。Runtime 元数据按 Version/Artifact 定向读取。

## 写路径

`Store.Update(ctx, partition, fn)` 的语义是「加载分区 → 执行 → 写差异」：

- 只写真正变化的行；未变的行不会被重写，所以改一个用户不会重写所有构建。
- 变化的判定用字段级比较（`sameBuild` / `sameOperation` / `sameEnvironment` 等），不是整行覆盖。
- 回调返回错误则不落库。
- 读请求传 `persist = 0`，跳过用于 diff 的前像克隆。

## 并发

不使用 advisory lock，也不做选主。

构建与发布的状态迁移是**条件更新（CAS）**：

```sql
UPDATE krun_worker_builds SET state='building', claimed_by=$2, claimed_at=now()
 WHERE build_id=$1 AND state IN ('queued','fetching');          -- 0 行 = 别人先认领
```

副本崩溃后，`claimed_at` 超过 60 秒的 `validating` 操作可被其他副本接管。所有下游副作用必须幂等，因为同一操作可能执行两次。

发布提交要求环境行的 `deployment_revision` 仍等于操作校验时的值，否则操作失败而不是覆盖：

```sql
UPDATE krun_worker_environments SET version_id=$4, deployment_revision=deployment_revision+1
 WHERE worker_id=$1 AND env_name=$2 AND deployment_revision=$3 AND enabled;
```

## 边缘收敛

Runtime 将稳定 host/path 绑定单独归一化，发布目标直接读取环境源行，Version 保持不可变。逐资源代次与合并通知在同一源事务提交；副本通知使用 PostgreSQL LISTEN/NOTIFY，主库版本复核修复漏通知。session 与资源 ACK 只记录传播观测。见 [规模边界与验证](performance-scaling.md)。

**Hosts 从域名目录推导，v2 的稳定绑定是可重建的读取投影。** 环境的主机名由域名目录 + 服务的域名选择现算，`workers.Service.NormalizeWorker`、`reconcile` 的 HTTPRoute 生成、边缘增量投影共用同一套推导，因此三者不会漂移。

## 认证数据

登录事务先原子消费（`UPDATE ... WHERE consumed=false`），再在锁外认证，最后写入用户与会话。会话与 `auth_version` 不再同一事务：半写只会导致这次登录需要重来，不会放行已撤销的身份。不需要应用加密密钥；PKCE verifier / nonce、CSRF 与待领取 CLI 凭据直接保存，state、browser token、Session 与 API Key 的认证值保存 SHA-256 摘要。

`krun_api_key_credentials` 保存当前和历史凭据的摘要。每个 Key 最多有一行 `expires_at` 为空的当前凭据。
带宽限期的轮换为上一个凭据保留到期时间，无宽限期的轮换立即替换凭据。每次轮换都清除更早的凭据。
Key 本身的到期时间和撤销状态保存在 `krun_api_keys`，对当前和历史凭据同时生效。

## 数据保留

数据库 retention 每分钟执行一次，有 20 秒预算；对象 GC 独立运行，每 10 秒有 8 秒预算：

| 表 | 保留 |
| --- | --- |
| `krun_sessions` | 30 分钟未活动或超过 8 小时绝对上限 |
| `krun_browsers` / `krun_login_states` / `krun_email_logins` / `krun_oauth_authorizations`、`krun_oauth_grants`、`krun_oauth_refresh_tokens` / `krun_repository_connect_states` / `krun_invitations` | 过期即删 |
| `krun_audits` | 7 天 |
| `krun_api_key_credentials` | 每批最多清理 1000 条已到期、所属 Key 已撤销或不存在的历史凭据 |
| `krun_org_invitation_links` / `krun_org_invitation_redemptions` | 链接到期后 7 天一并清理，每批 1000 条；删除组织显式删除关联行；清理孤儿 redemption |
| `krun_worker_builds` | 每服务最近 100 条终态；临时日志及对象键 7 天后清空；`build-logs/` 私有对象由后台清理器保留 7 天 |
| `krun_worker_operations` | 终态保留 30 天 |
| `krun_worker_artifacts` | 无 version 引用且超过 30 天 |
| `krun_worker_idempotency` | 7 天 |
| `krun_worker_history` | 每 (service, env) 最近 50 条 |
| `krun_worker_hyperdrive_configs` | 连接配置和加密凭据长期保留，仅显式删除。`org_id` 存放工作空间 ID 或历史组织 ID。即使找不到归属记录，后台任务也不会删除配置。 |
| `krun_worker_secret_versions` | 无环境或 Version 引用后保留 30 天 |
| `krun_worker_asset_sessions` / `krun_worker_asset_session_files` | 资产上传能力及逐文件清单，一小时过期；文件先删、会话后删 |

CF 资产临时对象在写入前登记 `krun_worker_source_uploads`，由现有 upload GC 在 24 小时后
删除对象并移除登记；会话过期不会丢失临时对象的清理索引。变量仍属于对应环境或版本行的
配置字段，支持 JSON 值；版本元数据 binding、标签及说明使用显式列，不引入整状态快照。

## Schema 基线

`OpenStore` 在空 schema 执行完整基线 `internal/storage/migrations/0001_initial.sql`，登记迁移
版本、文件名和 SHA-256，再执行后续迁移。此前的开发库需使用新的空 schema，现有数据由操作人员处理。
从当前基线初始化的数据库启动时要求该版本所需的迁移已经执行。发布流程须先完成迁移，再运行 `serve`。
两个迁移命令都会拒绝包含 `DROP`、`DELETE` 或 `TRUNCATE` 的增量 SQL，包括 `ALTER TABLE … DROP COLUMN`。
增量 SQL 支持常用建表、改表、索引和数据回填语句，过程定义和动态 SQL 需单独处理。
删表、删列、清空表和删除记录由数据库操作人员在迁移流程之外执行。
新版迁移可声明兼容的最低 schema 版本，例如 `0002_online_from_0001_add_example.sql` 表示
从基线 0001 开始的控制面可与此迁移后的库并行运行。支持此协议的旧版本启动时会校验自己的完整
历史，以及后续迁移的连续版本、名称和校验和格式；未标记或最低兼容版本过高时拒绝启动。未知迁移
内容无法由旧二进制校验：名称是一项必须经过审查和并发测试的兼容性承诺，不是 SQL 安全证明。

### 发布时自动执行在线迁移

在发布流程中用即将部署的二进制和同一份应用配置执行。命令失败会阻断后续发布。

```sh
KRUN_CONFIG=/path/to/main.yaml
krun-server migrate --online-only --config "$KRUN_CONFIG"
```

空库通过预检，随后由 `serve` 初始化。已有库在锁定迁移账本后校验历史，并在一个事务中执行待处理的
在线迁移。若批次包含维护迁移，或要求先部署中间版本，整批会被拒绝。部署方应先确认在线迁移所声明的
最低版本覆盖仍在运行的所有副本。发生锁等待超时可以重试整个发布步骤。

### 手动执行在线迁移

需要人工触发在线迁移时，使用待发布的二进制和目标环境的主配置：

```sh
KRUN_CONFIG=/path/to/main.yaml
krun-server migrate --online-only --config "$KRUN_CONFIG"
```

命令在事务内校验迁移账本、执行 SQL 并登记版本，失败时整批回滚。迁移成功后滚动部署新版本，
确认旧、新 Pod 同时健康及读写正常，再完成发布。
如执行结果因连接中断不明，先核对迁移记录与数据库状态，不要直接重复或手工修改记录。

文件名的 `online_from_NNNN` 标记必须对应已发布的最低兼容 schema。在线迁移仅做兼容性扩展。
大表回填须分批、可恢复且能处理并发写入；建索引等可能长时间
锁表的操作需单独设计，例如在事务外预先创建并验证并发索引。SQL 不得自行提交事务；不支持
事务内的 `CREATE INDEX CONCURRENTLY`。每次迁移须验证旧、新版本并发读写、重启、超时、失败及恢复。

### 0009 到 0010 保持业务在线

仅适用于独立 API 和 Runtime 控制面的部署。迁移文件和历史校验和保持不变。`--online-only` 仍会拒绝 0009 到 0010 的自动升级。这里允许并存的是提供业务请求的进程，禁止两个版本的管理写入者同时运行。

1. 备份数据库并验证恢复。使用专用数据库账号直连 PostgreSQL，所有副本和迁移任务使用同一个登录角色。不要通过事务连接池执行。预先检查没有以 `prv_` 开头的旧 Preview 名称、缺少对应环境的 Preview 版本或配置。保留可关联的 Preview、版本和配置。迁移后新的 Preview 幂等键按实例划分，不要跨切换重放老的 Preview 请求。生产和预览模板的幂等作用域不变。
2. 在 0009 上先滚动更新 `serve --role=runtime`。新旧回调副本可同时处理请求。至少保留一个可用副本，每次等新副本 Ready 后才摘流旧副本，等在途请求完成再结束进程。验证配置流重连、冷加载、凭据续签和 Service Binding。不要重启 Serving Runtime。
3. 暂停发布、构建和配置变更，等待在途任务终结。在公开入口滚动替换为新版 `serve --role=access`，保留访客 Access、健康检查，其他管理请求返回 503 和 `Retry-After`，发布、定时调度和回收暂停。禁止旧副本自动拉起。确认所有旧进程和所有 `api`、`all` 实例已退出，两个流量角色保持在线。此时可以回退到 0009。
4. 用新二进制执行一次下列命令。它只接受精确的 0009 或 0010 历史。发现同库同登录角色下其他客户端连接（包括空闲连接）、未完成的任务或无法关联的 Preview 数据会中止。会话检查只能辅助判断，部署侧仍须阻止旧进程重新接流。

```sh
krun-server migrate --writers-drained --config "$KRUN_CONFIG"
```

5. 检查账本版本为 10、两项实例约束均已验证。保持流量角色运行，执行 `krun-server migrate --online-only --config "$KRUN_CONFIG"` 添加脚本设置列。确认账本版本为 11 后再启动新版管理写入者。
6. 将公开入口从 `access` 滚回新版 `api`，保留同一配置、Access 密钥和运行池。验证各池的配置代次、真实业务路径及一次发布后恢复写入。

加列使用常量默认值。环境、版本按主键分批回填，每批最多 500 行。索引构建允许读取。默认值切换、两项约束和账本登记在同一短事务内提交，然后在线验证约束。若命令失败或连接中断，先查账本。仍为 9 时，已提交的扩展列和索引兼容旧版，保持流量角色运行，排除原因后重试。已为 10 时，可用相同命令补做约束验证，不允许重新拉起 0009。此时先保持新版流量角色运行并向前修复，必须降级时按[备份恢复](../deploy/production/README.md#备份恢复后的配置代次)处理。

### 在维护窗口执行迁移

常规维护命令需要停掉所有连接目标数据库的控制面实例。期间冷加载、Service Binding、登录和凭据续签可能失败。需要保持业务在线的 0009 分离部署请使用上面的分阶段流程。执行前备份 PostgreSQL，
并在独立数据库验证恢复。使用包含该迁移的新版本 `krun-server`，将 `KRUN_CONFIG` 改为目标环境的主配置路径：

```sh
KRUN_CONFIG=/path/to/main.yaml
krun-server migrate --config "$KRUN_CONFIG"
```

升级成功后启动新版本。较旧控制面会在启动时拒绝通过此迁移的数据库。迁移失败会回滚；
若迁移已经成功、仍需切回旧版本，则从迁移前的备份恢复。不带 `--writers-drained` 的常规维护命令在执行 0010 前仍要求清理存量 Preview 环境及其版本、配置，保留 `production` 与 `@previews-base`。

新增迁移时，追加连续编号的迁移文件，保持已发布文件不变。同步更新 `schema.sql`、生成模型和数据库测试，确保新库和升级库结构一致。备份、历史版本升级与恢复步骤见[生产部署](../deploy/production/README.md#更新与恢复)。

## 已知限制

- 站点列表已按组织/资源 ID 游标下推，默认 100 条、最多 200 条；批量 IAM 管理仍有独立的加载语义。
- `ensureAdmin`（至少保留一个系统管理员）是「先写、再查、不满足就写回」的补偿，并发降级可能短暂出现零管理员，需要人工 `krun-server bootstrap` 恢复。
- 常用身份与站点路径按主体裁剪授权上下文，权限缓存仅限单次只读请求。
- 数据库集成测试需要 `KRUN_TEST_POSTGRES_URL`，未提供时跳过。存储包的数据库测试使用独立 schema，控制层集成测试通过独立测试连接布置数据，不开放生产连接池。

单版本部署的专属地址保留 30 天。部署记录到期或目标环境删除后由后台有界清理，删除同时入队路由撤销。
保留中的 Deployment 保护其版本，版本继续保护 Artifact 与 Secret。退场版本的哈希资产另由
`krun_worker_retained_assets` 保护至配置的保留期，运行时在提供文件前检查到期时间。

OAuth 请求保留 5 分钟；access Session 最长 1 小时；授权与旋转 refresh 记录最长 30 天。
授权码与刷新令牌仅保存摘要，单次兑换使用条件更新；过期及孤儿行接入统一后台清理。

Worker Version 的 `created_by` 与 `created_by_name` 保存创建者 ID 和保存时的姓名，
作为不可变版本元数据，与 `created_at` 一同持久化；相同版本再次部署时不覆盖。
新增列需同时提供迁移 SQL 和更新 `schema.sql` 快照。

## Worker 命名配置历史

`krun_worker_configurations` 一份配置一行，普通变量保存在 `variables` 列中。
Secret、R2 和 Hyperdrive 引用分别保存在同一行的 `secret_bindings`、`r2_bindings` 和
`hyperdrive_bindings` 列中。配置不可变，不包含代码、域名和流量指针。
`krun_worker_versions.configuration_id` 记录配置来源，发布仍使用版本中冻结的完整配置。

创建时校验环境 revision，在同一小事务中保存配置及引用，不新增外键。删除预览时显式删除
对应配置行，删除 Worker 后由后台清理其配置。非活动配置 30 天过期。当前版本、已确认版本、
灰度候选版本和进行中的部署所引用的主版本及候选版本都保留对应配置。
`RetainExpired` 每批清理最多 1000 份。Secret 版本清理
同时检查配置引用，防止尚存配置丢失 Secret。配置接口见 [Workers 后端](workers-backend.md)。
