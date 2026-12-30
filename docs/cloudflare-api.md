# Cloudflare Workers 协议适配

创建项目、构建和发布的简明步骤见 [使用 Wrangler 部署 Workers](../user-docs/src/content/docs/guides/cloudflare-workers.md)。本文记录适配接口与实现细节。

入口为同源 `/api/v1/cloudflare/client/v4`。使用 krun API Key 或 OAuth Token。
新资源的 `account_id` 使用 krun Workspace ID。Script 名使用 Worker 定位符。先用
`krun workspace list` 查看 `workspace_id`，然后设为 `CLOUDFLARE_ACCOUNT_ID`。
控制台、原生 API 和 Wrangler 共同使用同一个 Worker 身份和版本历史。所有 Worker 操作都需要工作空间。组织级旧 Worker 不能继续读取、上传或发布。使用组织 ID 或短名创建新 Worker（包括 Wrangler 首次上传时隐式创建）会返回 HTTP 403。

## 角色与资源范围

参考 [Cloudflare 权限策略](https://developers.cloudflare.com/fundamentals/manage-members/policies/) 和 [角色范围](https://developers.cloudflare.com/fundamentals/manage-members/roles/)。组织管理成员与授权，Workspace 对应 Account，Workers、R2、Hyperdrive 按工作空间授权。组织管理员可显式委派单个或全部空间权限。`/memberships` 的角色列表按账号范围返回。精确授权以 [krun 角色和权限接口](workspaces.md#工作空间角色) 为准。

[Workers Routes](https://developers.cloudflare.com/api/resources/workers/subresources/routes/methods/list/) 支持按 Zone 读写。`GET /zones` 按可见范围过滤，`/zones/{zone_id}/workers/routes` 及其单条路由接口校验当前 Zone。krun 用工作空间和应用域名后缀构造 Zone ID。只授予路由权限不会开放整个域名管理面。组织同步、自建空间、模型和组织直属资源仍沿用 krun 规则，角色 ID 和 API 覆盖面与 Cloudflare 有差异。

## Access 的兼容范围

上述入口未实现 Zero Trust 的 `/accounts/{account_id}/access/apps`。因此，`cf zero-trust access applications` 不能管理 Krun 的访问策略。Krun 支持使用 `CF_Authorization`、`cf-access-token` 和 Service Token 请求头传递 Krun 凭据。两套系统的密钥、令牌和管理权限相互独立。

| 公开路径 | Cloudflare Access | Krun Access |
| --- | --- | --- |
| 设置入口 | 应用的 Destinations → Public path overrides | Worker 的目标环境 → 访问控制 → 放行路径 |
| 管理命令 | `cf zero-trust access applications update` | `krun access set` |
| 字段 | `destinations[].overrides[]` 下的 `behavior: public` 和 `path_pattern` | 顶层 `bypass_paths` 数组 |
| 范围 | 选中的目标 | 同一环境的所有域名 |
| 匹配 | 见 [Cloudflare 公开路径文档](https://developers.cloudflare.com/cloudflare-one/access-controls/applications/http-apps/self-hosted-public-app/#make-specific-paths-public) | 精确路径或末尾 `/*`。`/webhook/*` 不包含 `/webhook` |

迁移时先检查每个域名应开放的范围。若只有一个域名允许匿名访问，不能直接将这条规则复制到多域名共用的 Krun 环境。按域名拆分环境后再按[业务指南](../user-docs/src/content/docs/guides/workers-access.md)追加路径。Cloudflare 管理方式见[官方 CLI 文档](https://developers.cloudflare.com/cloudflare-one/access-controls/cli-commands/)和[应用更新 API](https://developers.cloudflare.com/api/zero-trust/access/applications/methods/update/)。

## 客户端迁移

控制台、krun CLI 和自动化脚本使用下列接口。表中的新路径相对于 `/api/v1/cloudflare/client/v4/accounts/{account_id}`。
已删除组织和工作区下对应的原生路由。升级时同步发布控制台、CLI 和服务端，旧客户端调用这些操作会失败。
CF 成功响应使用 HTTP 200，读取 `result` 字段，错误信息见 `errors[0].message`。

| 原生操作 | CF 路径 | 调用变化 |
| --- | --- | --- |
| Hyperdrive 配置增删改查 | `/hyperdrive/configs[/{id}]` | 列表为数组，连接参数位于 `origin` |
| 创建 R2 桶 | `POST /r2/buckets` | 以桶名引用，创建结果不含 krun 内部 ID |
| 创建、删除 Preview | `POST /workers/workers/{worker_id}/previews`、`DELETE .../previews/{name}` | `ignore_base_config=true` 放入查询参数。创建结果提供 `env` 和 `urls` |
| 删除 Worker | `DELETE /workers/workers/{worker_id}` | 支持 ID 或定位符。删除后名称保留 31 天，期间同名创建返回 409 |

`krun r2 bucket create` 和 `krun workers environments create` 直接输出上述 CF 结果。需要内部 ID、停用状态或配置修订号时，分别使用 `krun r2 bucket info` 和 `krun workers environments get`。
控制台仍使用原生接口管理已停用的桶、创建仅具备创建权限的 Worker，以及查询跨环境历史、配置快照和带修订号的发布操作。

## Wrangler 与 cf

Wrangler 的普通 `deploy` 和 `--env` 生成的不同 Script 名称对应不同服务。
`wrangler preview --name` 对应该服务下的 Preview。地址使用 krun 已配置域名。
Worker 定位符 `domains`、`network-profiles` 和 `repository-providers` 供原生集合接口使用。

```sh
export CLOUDFLARE_API_BASE_URL=https://console.example.com/api/v1/cloudflare/client/v4
export CLOUDFLARE_ACCOUNT_ID=replace-me
export CLOUDFLARE_API_TOKEN=replace-me
npx wrangler@4.173.1 deploy
npx wrangler@4.173.1 versions upload
npx wrangler@4.173.1 versions deploy VERSION_ID@100% --yes
```

cf 1.1.0 的 `workers versions list` 使用 `page` 和 `per_page` 参数，读取 `result` 数组及 `result_info`。Wrangler 4.173.1 的 `versions list` 仍从 `workers/scripts` 读取 `result.items`。两个入口复用相同的权限检查和生产版本记录。

```sh
npx --yes --package=cf@1.1.0 cf workers versions list --worker-id hello-worker --page 1 --per-page 10
npx --yes --package=cf@1.1.0 cf workers versions get VERSION_ID --worker-id hello-worker
```

使用上面的环境变量和具备 `worker.version.read` 权限的 krun API Key，查询 [Worker 构建列表](https://developers.cloudflare.com/api/builds/methods/list/)。将 `WORKER_ID` 替换为 `krun workers list` 输出的 Worker ID（即脚本的 `tag`）。返回的 `build_uuid` 是 krun 构建 ID，可用于读取构建日志。

```sh
npx --yes --package=cf@1.1.0 cf builds list --worker WORKER_ID --page 1 --per-page 10
```

构建列表按可见环境过滤后分页，默认每页 50 条，最多 200 条。`workers/scripts/{script}/versions` 和 `workers/scripts/{script}/deployments` 显式传入 `page` 或 `per_page` 时从第 1 页开始计数，默认每页 10 条，最多 100 条。结果分别保留在 `result.items` 和 `result.deployments`，分页统计在顶层 `result_info`。为了兼容 Wrangler，不带分页参数或查询 `versions?deployable=true` 时仍返回完整可见列表。

使用同一组环境变量和具备对应 Worker 环境 `log.read` 权限的 krun API Key，可直接查看构建详情中的 ID：

```sh
cf builds logs "$BUILD_ID"
# 有下一页时，将结果里的 cursor 传回 --cursor。
cf builds logs "$BUILD_ID" --cursor "$CURSOR"
```

`cf builds logs` 按页读取构建输出。Cloudflare CLI 也可经浏览器向 `krun-cf` 申请 `workers_builds:read`。`wrangler tail` 订阅已部署 Worker 的运行日志，`krun build logs --follow` 持续读取构建输出。连接配置、Key 策略和浏览器授权见 [Workers 观测](../user-docs/src/content/docs/guides/workers-observability.md#配置日志-cli)。

浏览器登录使用与 krun CLI 相同的 OAuth issuer。Wrangler 固定版本 4.173.1 配置：

```sh
export WRANGLER_CLIENT_ID=krun-wrangler
export WRANGLER_AUTH_DOMAIN=console.example.com
export WRANGLER_AUTH_URL=https://console.example.com/api/auth/oauth/authorize
export WRANGLER_TOKEN_URL=https://console.example.com/api/auth/oauth/token
export WRANGLER_REVOKE_URL=https://console.example.com/api/auth/oauth/revoke
# 同时沿用上面的 CLOUDFLARE_API_BASE_URL；OAuth 登录时不要设置 API Token。
npx wrangler@4.173.1 login
npx wrangler@4.173.1 whoami
npx wrangler@4.173.1 deploy
npx wrangler@4.173.1 logout
```

使用现有 krun 登录页和独立授权确认页；同意后回到 Wrangler 的 localhost 回调。
Token 自动刷新、退出撤销、scope 和用户当前权限取交集。Wrangler 默认申请其全部产品
scopes，krun 只签发已支持的子集。Wrangler 4.173.1 默认请求的 `billing:write` 会被过滤，未知 scope 仍会触发 `invalid_scope`。`whoami` 对未签发的其他产品权限可能显示提示。Wrangler 的 `login --device`
将授权端点固定在根级 `/oauth2/device/auth`，当前没有绕过 `/api/` 路由契约提供该路径；
krun CLI 自身的 `login --device` 使用同一 issuer 的规范 `/api/auth/` 接口。

适配层复用原有权限、Cookie/CSRF、审计、不可变 Version、部署 CAS、独立 validator、
Runtime 配置分发和保留期。浏览器会话需要原有 CSRF 校验；CLI 使用 Bearer API Key 或 OAuth Token。
同步上传的制品读写和等待部署都在数据库事务之外。Script 名在组织内由资源行保证唯一。
删除后同名创建会获得新的 Worker ID，版本与密钥属于各自的 Worker 身份。

| 接口（相对于入口） | 行为 |
| --- | --- |
| `GET /accounts`、`GET /accounts/{account}`、`GET /memberships`、`GET /user`、`GET /user/tokens/verify` | 可访问的 Workspace 及当前凭据状态 |
| `PUT /accounts/{account}` | 具备管理权限的 Session 可提交 `id` 与 `name` 修改 Workspace 名称 |
| `GET /organizations`、`GET /organizations/{org}`、`GET /accounts/{account}/organizations` | 可访问的组织、组织详情或 Workspace 的直接父组织 |
| `POST /accounts/{account}/move` | 提交 `destination_organization_id` 执行已获双方批准的 Workspace 迁移 |
| `GET /accounts/{account}/members`、`GET .../members/{member}` | Workspace 管理员查看显式成员及待接受邀请 |
| `GET/POST /accounts/{account}/tokens`、`GET/PUT/DELETE .../tokens/{token}` | 查询、创建、改名、收窄策略和撤销 Workspace 机器 Key |
| `GET .../tokens/permission_groups`、`GET .../tokens/verify`、`PUT .../tokens/{token}/value` | 查可用权限组、使用当前机器 Key 验证、轮换 |
| `GET/POST /accounts/{account}/r2/buckets`、`GET .../buckets/{name}`、`GET .../buckets/{name}/objects` | Workspace 的 R2 桶目录、创建和对象列表 |
| `GET/POST /accounts/{account}/hyperdrive/configs`、`GET/PATCH/DELETE .../configs/{id}` | PostgreSQL 和 MySQL 托管配置管理 |
| `GET /accounts/{account}/builds/workers/{external_script_id}/builds` | 用 Worker ID 分页查看构建 ID、创建时间、状态和构建结果 |
| `GET /accounts/{account}/builds/builds/{build}/logs` | 使用 krun 构建 ID 和游标查询日志，按构建所属环境鉴权 |
| `GET /accounts/{account}/workers/subdomain` | Wrangler 所需的账户子域元数据 |
| `GET /accounts/{account}/workers/scripts` | 已登记且有权读取的 Script |
| `PUT /accounts/{account}/workers/scripts/{script}` | 上传已打包 ES modules，创建 Version 并部署 |
| `POST .../scripts/{script}/assets-upload-session` | 提交资产清单，取得限定 Worker 的一小时上传凭据和待传文件分组 |
| `POST /accounts/{account}/workers/assets/upload?base64=true` | 上传 multipart 资产分组；完整上传后取得部署所需 completion token |
| `POST /accounts/{account}/workers/assets/upload/{hash}` | 上传单个原始资产文件 |
| `DELETE /accounts/{account}/workers/scripts/{script}` | 删除 Worker 资源，后台清理关联实体 |
| `PATCH .../scripts/{script}/script-settings` | 需要 `worker.publish`，部分更新 `tags` 和 `observability` 的日志开关、采样率。启用 Logpush、Tail Consumers 或 Traces 返回 422。设置独立于部署和回滚 |
| `GET .../scripts/{script}/settings`、`.../script-settings` | 配置和脱敏绑定 |
| `GET/PUT .../scripts/{script}/schedules` | 允许查询空列表和传入 `[]` 清空定时任务，供 Void 静态站点发布使用。krun 不执行 Cron Trigger，非空列表返回 422 |
| `POST/GET .../scripts/{script}/versions`、`GET .../versions/{id}` | 只上传版本、列出版本、读取版本 |
| `POST/GET .../scripts/{script}/deployments`、`GET .../deployments/{id}` | 单版本 100% 或双版本百分比分流，查询实际版本权重和说明 |
| `GET/PUT .../scripts/{script}/secrets`、`DELETE .../secrets/{name}` | Secret 元数据、修改及删除 |
| `PATCH .../scripts/{script}/secrets-bulk` | 有界 Secret 批量修改 |
| `GET/POST .../scripts/{script}/subdomain` | 读取和切换默认生产、平台后缀 Preview 地址 |
| `GET /zones`、`GET /zones/{zone}` | 发现平台已开放的域名后缀 |
| `GET/POST /zones/{zone}/workers/routes`、`GET/PUT/DELETE .../routes/{id}` | Workers Routes 的查询、创建、替换和删除 |
| `GET/PUT .../scripts/{script}/routes` | Wrangler 使用的脚本路由批量查询和替换 |
| `GET/PUT /accounts/{account}/workers/domains`、`GET/DELETE .../domains/{id}` | 查询、绑定、解除生产 Worker Custom Domain |
| `POST .../scripts/{script}/domains/changeset`、`PUT .../scripts/{script}/domains/records` | Wrangler 预览和提交 Custom Domains |
| `GET/PUT /zones/{zone}/rulesets/phases/http_request_origin/entrypoint` | 用 Origin Rules 配置已登记静态站点和 HTTP 服务 |
| `GET/POST /accounts/{account}/workers/workers` | 分页列出 Worker、创建 Worker 身份 |
| `DELETE /accounts/{account}/workers/workers/{worker_id}` | 删除 Worker，沿用 `worker.delete` 权限检查 |
| `GET/POST/DELETE .../scripts/{script}/tails[/{tailID}]` | 列出、创建和停止 `wrangler tail` 会话，支持 `sampling_rate`、`outcome`、`method`、`query` 服务端过滤 |
| `GET .../workers/workers/{worker_id}/versions`、`GET .../versions/{version_id}` | cf 1.1.0 的生产环境版本分页和详情。默认每页 10 条，支持 `latest` 和至少 8 字符的唯一 UUID 前缀，不提供模块下载 |
| `GET/PATCH .../workers/{script}`、`GET .../services/{script}` | Worker 元数据、Previews Base 绑定 |
| `GET/POST .../workers/{script}/previews` | 列出、创建 Preview |
| `GET/DELETE .../workers/{script}/previews/{name}` | 读取、删除 Preview |
| `POST .../previews/{name}/deployments` | 上传并部署 Preview |
| `GET/PATCH .../previews/{name}/deployments/{id}` | 读取或修改 Preview Secret；支持 `latest` |

`PATCH .../script-settings` 只更新传入字段，`tags: []` 清空标签。`observability.logs` 的开关与采样率优先于顶层设置，采样率范围为 0 到 1。首次写入或更新发生冲突时返回 409，重新读取后再提交。

兼容 Wrangler 的默认值 `logs.invocation_logs: true`、`logs.persist: true`、`redact_query_string: false` 和空的 `destinations`。关闭追踪时可以携带 `traces.persist` 和 `traces.head_sampling_rate`，这些字段不会启用追踪。指定非空日志或追踪目标、开启查询串脱敏、单独关闭调用日志或日志持久化会返回 422。未知字段返回 400。

Workspace Token 管理要求 Workspace 管理员 Session。创建请求沿用 `name`、`expires_on` 和
`policies`。`resources` 使用 `{"com.cloudflare.api.account.<workspace_id>":"*"}`，
`permission_groups[].id` 使用该 Workspace 的权限组查询结果。权限组 ID 由 krun 签发。

Hyperdrive 配置读取需要 `hyperdrive.read`，写入需要 `hyperdrive.manage`。兼容权限组为 `hyperdrive-read` 和 `hyperdrive-write`。旧策略中仅有 Workers 权限时，按需更新并轮换对应的工作空间 Key。

需要按单个资源、动作或环境授权时，使用[原生 Key API](workspaces.md)。
要扩大权限或更换有效期，签发新的 Token。原生 API 可以用策略替换接口扩大权限并同时轮换 secret。

Account move 使用 Cloudflare 路径和请求字段。先通过 [Workspace 迁移 API](workspaces.md#跨组织迁移)建立计划并取得双方批准，再执行 `POST /accounts/{account}/move`。同时沿用 Workspace 的迁移阻塞条件。

Workspace 兼容验证覆盖 Account、显式成员和邀请查询、机器 Token、Script、版本读取、R2 桶和 Hyperdrive 配置。
原版 Wrangler 4.173.1 的测试覆盖 `versions list` 和 `triggers deploy`，后者覆盖 Workers Routes 和 Custom Domains。
Wrangler 4.173.1 的[独立 kind 端到端测试](../deploy/workers-kind/README.md#workspace-迁移与-wrangler)在迁移前后分别执行 `deploy`，读取运行中的 Worker 和静态资产，验证 Secret 保持可用及发布进入 `available`。Workspace 邀请的创建与接受使用[原生 API](workspaces.md)。

Version 固定代码、普通变量和 Secret 引用；只上传不会改变生产流量。Secret 修改基于
当前已部署代码生成并部署新版本；存在更新但未部署的 Version 时返回 `10215`。首次
`wrangler secret put` 沿用 Wrangler 创建占位 Worker 后再写 Secret 的流程。
Previews Base 只在创建 Preview 时复制；不会覆盖已存在 Preview 或生产环境。
上传后启用的 Version URL 可以在部署前访问版本绑定。Hyperdrive、R2 和服务调用要求版本地址仍启用，且对应运行池有匹配 Worker、环境和版本的有效路由。首次加载依赖失败时，该加载结果会被移除，下一次请求或预热探测重新加载。
单版本部署的固定地址保留 30 天，删除目标环境或服务后失效。灰度期间使用环境地址。

当前支持 `plain_text`、`json`、`secret_text`、`version_metadata`、`assets`、`hyperdrive`、`r2_bucket` 和 `service`，以及已打包 ESM、CommonJS 依赖、文本、数据、Wasm
和 source map 模块；主模块必须为 ESM。沿用 krun 的模块、变量、Secret、Preview 数量
和请求大小限制。错误采用 Cloudflare envelope 和数字 code，底层仍执行 krun 权限。

JSON 变量保留对象、数组、数字、布尔及 null 类型，随 Version 冻结；原生控制台同样可以编辑。
`keep_bindings: ["plain_text", "json"]` 支持 Wrangler `--keep-vars`，保留未提交的变量；
同名新值仍覆盖，普通上传默认替换变量。
`version_metadata` 将 `{id,tag,timestamp}` 注入指定 binding。上传 annotations 的
`workers/tag`、`workers/message` 分别保存版本标签和说明，长度上限为 100、1000 bytes。

官方 Wrangler 的资产部署、只上传 Version、Preview 和纯静态 Worker 均使用上述上传流程。
清单逐文件保存，按 Wrangler 的内容 hash 和声明大小校验；上传凭据不能跨组织，completion
token 只能绑定到签发时的 Worker，且未传完或过期时不能部署。资产打包进现有不可变制品，
因此部署、回滚和固定地址复用原有运行链路；`keep_assets` 可以保留当前部署的资产。
会话和文件元数据保留一小时，临时对象登记到现有 upload 清理任务，最长保留 24 小时。

任意外部域名、通配主机名、通用 Ruleset、定时任务、KV/D1/DO/Queue、
Service Worker 格式仍超出兼容范围。资产路由支持 `run_worker_first`、`base_path`，
`none` / `single-page-application` / `404-page`，以及 `none` / `auto-trailing-slash` /
`force-trailing-slash` / `drop-trailing-slash`。`_headers` 支持路径、域名、占位符、
合并和删除响应头；`_redirects` 支持 301/302/303/307/308 和站内 200 重写，
不代理外部站点。规则仅作用于静态响应，随资产版本冻结。部署说明使用 `annotations["workers/message"]`，版本标签和说明随版本保存。
缺失接口和不支持的绑定会返回错误。静态资产也可以继续走 krun 原有构建入口。
原版 `wrangler tail` 使用同一个 KRUN API 入口，见[实时日志命令](../user-docs/src/content/docs/guides/workers-observability.md#用-wrangler-看实时日志)。

## Void 静态站点的兼容范围

在独立 kind 集群用 Void 1.15.1 和工作区凭据验证了首次发布和具名 Preview。需要注意以下限制。

- `CLOUDFLARE_API_BASE_URL` 只配置控制面。Void 默认向 `workers.dev` 发送 `/__void/ready` 请求。自托管时还需确保就绪请求到达对应的 krun 网关。测试中使用本地转发，没有做公网 DNS 或 TLS 验证。
- Void 只接受 HTTPS Preview URL。开发模式返回 HTTP 地址时，即使部署成功，CLI 仍会报错。具名 Preview 使用独立的环境和部署记录，不等同于生产版本的 Preview Alias。
- 同一站点再次发布时，经 Wrangler 上传的版本会记录 `last_deployed_from=wrangler`，其他 API 上传保持 `last_deployed_from=api`。使用 Wrangler 更新现有 Worker 时，仍可分别上传版本、切流和回滚。

## 域名与路由

使用 Account ID 和 Zone 名查找 `zone_id`。兼容写入可在平台开放的后缀下自动申请单层子域；
每个完整域名只允许一个所有者。普通 Routes 支持精确 Host、精确路径及尾部 `/*`，后者按完整路径段匹配，
例如 `/api/*` 也匹配 `/api`。查询串不会参与精确匹配。普通 Routes 使用平台启用 `application` 的后缀。
Zone Routes、Worker 的路由与域名页及组织的应用域名页使用同一张路由表。按脚本提交
`routes` 时，Wrangler 替换通过该接口为此 Worker 发布的路由，保留控制台独立添加的路由。Custom Domains 使用启用 `worker_custom` 的后缀，把整域绑定到一个
生产 Worker。krun 默认开启 Custom Domain 的 Preview，并兼容显式的 `previews_enabled: false`
和 `enabled: false`。
`workers_dev` 控制默认生产地址，`preview_urls` 控制平台后缀上的 Preview 地址。
Version URL 在 `wrangler versions upload` 的版本校验完成后生成，且不会改变生产发布。
上传时可通过 `--preview-alias`（`annotations["workers/alias"]`）指定小写 DNS 标签别名，生成 `<alias>-<worker>.<suffix>` 地址并在同别名再次上传时原子切换至最新版本。
平台可以为同一个后缀启用多种用途，每个完整主机名只能用于一种。Wrangler 字段沿用 Cloudflare 格式。
Wrangler 的路由配置和示例见
[域名使用指南](../user-docs/src/content/docs/guides/workers-hostnames.md)。

Origin Rules 沿用 `action: route` 和 `action_parameters.origin.host`。Host 必须为平台给该组织、
后缀登记的目标；如果指定了端口和 `host_header`，必须与登记值相同。用以下请求体
`PUT` 到 Zone 的 Origin Rules 入口。请求会完整替换该 Zone 的非 Worker 路由，
保留所有 Workers Routes 和 Custom Domains。

```json
{
  "rules": [{
    "action": "route",
    "expression": "http.host eq \"shop.apps.example.com\" and (http.request.uri.path eq \"/legacy\" or starts_with(http.request.uri.path, \"/legacy/\"))",
    "action_parameters": {"origin": {"host": "legacy.origin.example.com"}}
  }]
}
```

API Key 需要 `worker.hostname.read`、`worker.hostname.manage`；脚本路由写入还需目标
Worker 的 `worker.update`，读取脚本需 `worker.read`。Wrangler OAuth 会使用
`zone:read` 和 `workers_routes:write`。兼容错误通过 Cloudflare envelope 返回：
`10000` 为认证或权限错误，`10007` 为资源不可见或不存在，`10021` 为其他请求错误；
发生冲突或不支持的匹配时可读取 `errors[].message`。

有本地 Node 和隔离 PostgreSQL 测试库时，可运行应用 Route 与独立 Custom Domain 的原版
Wrangler 集成测试。将 `KRUN_TEST_POSTGRES_URL` 指向该测试库，再执行：

```sh
npm --prefix workers/builder ci
KRUN_TEST_WRANGLER="$PWD/workers/builder/node_modules/.bin/wrangler" \
  go test ./internal/control -run '^TestOfficialWranglerHostnameTriggers$' -v
```

## 版本灰度

先用 `versions list` 获取当前 Worker 的两个版本 ID，将它们设为 `STABLE_VERSION` 和
`CANDIDATE_VERSION`。沿用上方的 Wrangler 连接配置和具备该环境 `worker.publish` 的凭据。

```sh
npx wrangler@4.173.1 versions deploy "${STABLE_VERSION}@100%" "${CANDIDATE_VERSION}@0%" --yes
npx wrangler@4.173.1 versions deploy "${STABLE_VERSION}@95%" "${CANDIDATE_VERSION}@5%" --yes
npx wrangler@4.173.1 deployments status
npx wrangler@4.173.1 rollback "$STABLE_VERSION" --yes --message "Restore stable"
```

krun CLI 同样支持 `versions deploy VERSION_ID@PERCENTAGE%` 的双版本语法，查询与回滚示例见
[灰度发布指南](../user-docs/src/content/docs/guides/workers-gradual-deployments.md#从终端发布)。

Cloudflare 协议使用 `strategy: "percentage"` 和 `versions` 列表。最多两个同一环境的版本，
百分比合计 100，0% 版本可定向验证。非法权重或重复版本返回 HTTP 422 / Cloudflare 错误
`10021`（`UNSUPPORTED_DEPLOYMENT`）。跨 Worker 的版本返回 HTTP 404 / `10007`。
修正版本 ID 或百分比后重新提交。

`Krun-Workers-Version-Key` 和 `Cloudflare-Workers-Version-Key` 使用相同分桶，同时出现时
以 krun Header 为准。正式域名使用 `Cloudflare-Workers-Version-Overrides: SCRIPT="VERSION"`
定向验证，其中 `SCRIPT` 为 Worker 定位符，`VERSION` 为当前部署成员的版本 ID。验证要求
`worker.publish` 权限，通过 `Authorization: Bearer …` 提交 krun 凭据。需要传入业务
`Authorization` 时改用 `Krun-Workers-Verify-Authorization` 提交 krun 凭据。权限不足
返回 HTTP 403，需更换为有目标 Worker 和环境发布权的凭据。核对响应的 `X-Krun-Version`。
鉴权与验证请求绕过共享响应缓存。公开响应缓存按实际版本隔离。

已承流版本的不可变哈希文件可以在过渡期通过原路径读取。平台通过
`workers.gradual_asset_retention_seconds` 设置保留窗口，默认为 24 小时。环境可通过原生 API 的
`gradual_asset_retention_seconds` 覆盖该设置。值为 `0` 时停止保留后续退场版本的哈希资产。
固定部署地址继续使用其独立保留期。

## 服务绑定

Wrangler 配置中的 `services` 绑定跟随同一组织内目标 Worker 的发布。目标使用 Worker
定位符，调用方版本冻结 binding 配置，调用者通过 `env.BINDING.fetch(request)` 发起 HTTP 请求。
没有提交任何 `service` 项的上传会保留原有绑定和授权人，提交非空列表默认替换。删除全部绑定需在环境 PATCH 中显式传入 `service_bindings: {}` 和当前 `expected_revision`，再生成新版本。
绑定建立时要求来源的 `worker.publish` 和目标的 `worker.invoke`，运行时复核目标调用权限。

```json
{
  "services": [{ "binding": "CATALOG", "service": "catalog", "environment": "production", "entrypoint": "Catalog" }]
}
```

krun 原生环境配置的 `service_bindings` 可以指定同一目标环境的 `version_id`，用于固定版本调用。
可选 `entrypoint` 对应目标导出的 WorkerEntrypoint 类，缺省调用默认入口。具名入口直接调用该类的 `fetch`，不经目标静态资产路由。仅支持 HTTP 调用，导出名称在请求时解析。默认和具名 HTTP 入口支持同池和跨池。目标被禁用、删除或授权被撤销时，调用失败。需要沿用会话选版时，
在发给 binding 的 Request 中传入 `Cloudflare-Workers-Version-Key`。

## 端到端验证

先按[独立 kind 验收步骤](../deploy/workers-kind/README.md)启动集群和控制台同源入口。
沿用该步骤的 `KUBECONFIG`、`KIND_CLUSTER_NAME` 以初始化本次测试的管理员。
将 kind 的私网 `workers-mvp` 和公网 `workers-public` Gateway 服务的 8080 端口
分别转发到本机 4382 和 4383。以下命令假定控制台转发到 4380。

默认网关按域名固定入口 Pod。跨 Pod 分桶和缓存断言要求同一域名的请求能到达两个副本。
仅在本次验收专用的临时 kind 集群中，将默认池哈希键改为未设置的测试请求头。
验收后销毁该临时集群，或把请求头改回 `:authority`。

```sh
test "$(kubectl --kubeconfig "$KUBECONFIG" config current-context)" = "kind-${KIND_CLUSTER_NAME:?}" || exit 1
kubectl --kubeconfig "$KUBECONFIG" -n workers-mvp patch backendconfigpolicy runtime-default --type=json \
  -p='[{"op":"replace","path":"/spec/loadBalancer/ringHash/hashPolicies/0/header/name","value":"x-cf-e2e-key"}]'
npm ci --prefix workers/builder
KRUN_UI_ORIGIN=http://127.0.0.1:4380 \
  KRUN_CF_E2E_GATEWAY_ORIGIN=http://127.0.0.1:4382 \
  KRUN_CF_E2E_PUBLIC_GATEWAY_ORIGIN=http://127.0.0.1:4383 \
  node deploy/workers-kind/cloudflare.e2e.mjs
```

脚本使用 Wrangler 4.173.1，验证上传、双版本部署、分桶、定向验证、回滚、资产、缓存、
服务绑定和原有 Secret / Preview 操作。成功时输出 `CF WRANGLER E2E PASSED` 并保存本地结果。

## R2 bucket bindings

支持标准上传 metadata `r2_bucket` 的 `name`、`bucket_name`，以及 `keep_bindings`
中的 `r2_bucket` 和按名称 `inherit`。binding 按组织解析并随 Version 冻结。
`default` 以外的 jurisdiction 会明确拒绝，不把它映射成另一个区域。

桶元数据接口为 `/accounts/{account}/r2/buckets` 的 GET/POST 和
`/accounts/{account}/r2/buckets/{bucket}` 的 GET，均位于本文开头的适配前缀下。
显式创建桶使用 `application/json` 并需要 `storage.bucket.create`。Wrangler 4.173.1 自动建桶提交的 `text/plain` JSON 不会创建资源，返回 HTTP 422 和兼容码 `10021`，提示核对桶名及预先建桶。工作区和组织的读取权限分别为 `workspace.read` 和 `organization.read`。部署 binding 使用
既有 `worker.publish` 权限，不要求发布者额外持有对象访问凭据。
支持范围及现有限制见 [R2 binding](workers-r2.md)。

`GET /accounts/{account}/r2/buckets/{bucket}/objects` 还支持 `prefix`、`delimiter`（空或 `/`）、
`cursor`、`start_after`、`per_page`（1–1000），需要独立 `storage.object.read`。
返回逻辑 key、size、etag、last_modified，以及 result_info 中的 cursor、delimited 和
is_truncated、per_page；列表不逐项 HEAD，不包含对象 version 或 HTTP/custom metadata。
`.../objects/{key...}` 支持原版 Wrangler `r2 object put|get|delete --remote`。PUT 按 `storage.object.write` 签名后流式转发，GET 按 `storage.object.read` 返回 302 短期签名地址，DELETE 要求 `storage.object.delete`。仅支持默认 jurisdiction 与 Standard。容量和部署要求见[对象传输](bucket-objects.md)。

## 分批升级

从 0010 升级先执行 `krun-server migrate --online-only --config "$KRUN_CONFIG"` 应用 0011。先升级所有目标池 runtime、supervisor 和 validator，再升级控制面，最后启用新 builder。旧解析器无法加载含 `binding_requirements` 的新产物，旧运行时也没有 `/service-invoke-named`。升级前请核对池里的实际引擎，仓库运行时测试锁定 workerd 1.20261225.1，较早的自建镜像可能不支持新日期或开关。公开 Dockerfile 的 x64 默认镜像保留带逐版本 CPU 和内存指标的定制引擎，镜像内的校验上限为 `2026-11-16`。arm64 默认使用标准引擎，支持至 `2026-12-25`，没有这两项扩展指标。启用新日期或 `fetch_redirect_error` 前，请统一升级目标池。自建新版定制引擎时传入 `KRUN_WORKERD_URL` 和解压后文件的 `KRUN_WORKERD_SHA256`，构建会核对引擎日期为 `2026-12-25`。

原生 `GET .../workers/{worker}/builds/{build}/preflight?environment=production` 要求构建读取和目标发布权限，返回 `ready` 与 `checks`。生成清单仅保存最终配置的类型、名称与服务入口名。[预检与设置示例](../user-docs/src/content/docs/guides/wrangler-configuration.md)

## 控制台配置版本与兼容接口

控制台命名配置库使用原生 `/api/v1/.../configurations` 接口，独立于 Cloudflare
协议资源。应用配置时复用当前代码创建普通 Worker Version，再通过相同 Deployment
队列发布；配置名称与说明写入版本的 `workers/tag`、`workers/message` annotations。
Cloudflare 客户端读取版本仍得到标准 bindings 和 annotations，不需要识别原生
`configuration_id`。原生配置库可以复制兼容 API 写入的当前环境或版本配置。

代码更新且绑定未变时保留已有命名配置的关联；Cloudflare 或原生 API 改变绑定后，
下一版本不再沿用旧配置关联。Previews Base 仍只在创建 Preview 时复制，直接 Secrets
API 的自动发布行为也保持不变。

Hyperdrive 配置接口仅接受 PostgreSQL。原版 Wrangler 将 `--connection-string` 解析为
源库字段后提交，响应只返回源库元数据。绑定使用配置 ID，部署后注入源库直连串。
创建、绑定和密码轮换见 [PostgreSQL 托管接入](../user-docs/src/content/docs/guides/workers-hyperdrive.md)。
