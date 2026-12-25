---
title: 发布、验收与排障
description: 使用 Cloudflare 兼容 API 核对工作空间、发布 Worker，并验证生产流量和业务请求。
---

在项目目录用 Wrangler 打包并发布，用 Cloudflare CLI（`cf`）检查版本。两者共用工作空间 API Key 和 KRUN 的 Cloudflare 兼容 API 地址。只做本地开发时，完成[测试和打包预演](/docs/guides/agent/worker.md.txt)即可。

先确认用户授权的控制台、工作空间、Worker 名称和目标环境。**直接执行 `wrangler deploy` 会改变生产流量。** 只要求预览时，使用本地服务器，或在明确获准的情况下[上传预览版本](/docs/guides/cloudflare-workers.html#4-管理版本和预览)。版本预览会访问实际绑定的资源。

## 需要登录保护时先配置入口

区分控制台、认证中心和访客使用的业务域名。`krun access token --url` 接收业务域的 HTTPS 地址。

新应用在首次上传前，按[原生 CLI 首次发布指南](/docs/guides/agent/cli-quickstart.md.txt)创建 Worker 并选择访客可达的网络，再按[访客访问控制](/docs/guides/workers-access.md.txt)保存策略，确认受保护的根路径未被放行。使用已有 Worker 时先核对现有策略和域名，保留成员限制与排除规则。完成后再用 Wrangler 或原生 CLI 发布到同一目标。

## 核对工作空间和 Worker

准备 curl、jq、npm 和 Node.js 24.22.0 至 24.x。按 [Wrangler 账号准备与核对](/docs/guides/cloudflare-workers.html#1-准备账号)设置 `CLOUDFLARE_API_BASE_URL`、`CLOUDFLARE_ACCOUNT_ID` 和 `CLOUDFLARE_API_TOKEN`，并完成工作空间 ID 校验。Agent 可读取 [Wrangler 指南原文](/docs/guides/cloudflare-workers.md.txt)。使用凭据管理工具提供工作空间 Key，避免输出密钥。

在同一终端将 `WORKER_NAME` 设为已确认的名称，与 Wrangler 配置中的 `name` 一致。检查项目中的 `account_id` 是否与目标工作空间一致。不要自动选取账号列表第一项。

```sh
set -eu
: "${CLOUDFLARE_API_TOKEN:?missing workspace API key}"
: "${WORKER_NAME:?missing Worker name}"
ACCOUNT_URL="${CLOUDFLARE_API_BASE_URL:?missing API base URL}/accounts/${CLOUDFLARE_ACCOUNT_ID:?missing workspace ID}"
SCRIPT_URL="$ACCOUNT_URL/workers/scripts/$WORKER_NAME"
curl -fsS "$ACCOUNT_URL/organizations" -H "Authorization: Bearer $CLOUDFLARE_API_TOKEN" |
  jq -e 'select(.success) | .result[] | {id, name}'
curl -fsS "$ACCOUNT_URL/workers/scripts" -H "Authorization: Bearer $CLOUDFLARE_API_TOKEN" |
  jq -e --arg name "$WORKER_NAME" 'select(.success) | [.result[] | select(.id == $name) | {id, tag}]'
```

查询需要 `workspace.read`、`worker.list` 和 `worker.read`。先核对工作空间与父组织。脚本列表中的 `id` 是名称，`tag` 是 Worker ID。更新已有 Worker 时，先核对 ID、当前版本和绑定。查不到时先排查权限。仅在用户要求新建时才允许首次发布创建 Worker。

## 通过 Cloudflare 兼容 API 发布

发布前检查 Key 的 `worker.update`、`worker.version.create`、`worker.version.read` 和 `worker.publish` 权限。首次创建还需要 `worker.create`。

1. 记录源提交和当前稳定版本，检查 `assets.directory` 和打包目录，排除 `.env`、`.dev.vars`、`.npmrc` 等凭据文件。
2. 在项目目录运行 `npx --yes wrangler@4.173.1 deploy --dry-run --outdir .worker-build`。按[存储指南](/docs/guides/agent/data.html)核对绑定名、目标资源和权限。缺少预期的 `DB` 或 `FILES` 时先修复配置。注意：如果实际发布改走原生 `krun` CLI 或控制台源码上传，`dry-run` 或构建日志列出 `FILES`/`DB` 并不能证明线上已绑定，发布前须在目标环境配置并核对已发布版本的 `r2_buckets` 或 `hyperdrive` 绑定。
3. 选择一种获准的发布方式，按 [Wrangler 发布步骤](/docs/guides/cloudflare-workers.html#使用-wrangler)操作，或按[原生 CLI 首次发布](/docs/guides/agent/cli-quickstart.html)上传。缺少兼容 API 地址时不要执行 Wrangler 发布。

如果使用环境 API 配置了服务绑定，Wrangler 未提交任何服务绑定时会沿用原配置和授权人。提交非空的 `services` 列表前，核对所有需要保留的绑定和目标调用权限。显式解绑步骤见 [Wrangler 配置指南](/docs/guides/wrangler-configuration.md.txt)。

### 可选的单文件上传

[单文件上传命令](/docs/guides/cloudflare-workers.html#直接调用-workers-api)适用于只有一个 ES 模块、没有静态资源或绑定的项目。它会立即发布。已有前端产物或数据库绑定时，使用完整项目配置打包。

## 验证实际行为

沿用上面的环境变量，用 `cf` 查看已上传版本。`--worker-id` 在这里传 Worker 名称。若要查平台构建日志，按[日志指南](/docs/guides/workers-observability.md.txt)配置 `log.read` 并取得构建 ID。

```sh
npx --yes --package=cf@1.1.0 cf workers versions list --worker-id "$WORKER_NAME" --page 1 --per-page 10
```

使用 `wrangler versions upload` 且启用了版本预览时，先用输出的 `Version Preview URL` 请求一个只读接口，核对状态码、响应内容及 `X-Krun-Version`。预览会访问实际绑定的资源。不要为了验证预览而切换生产流量。

版本列表只能确认上传结果。再查询最近一次已提交的生产部署。对照发布返回的版本 ID 和 `versions[].version_id`，核对对应的流量百分比。若发布超时或返回 HTTP 504，先查部署记录和配置传播，避免重复提交。

```sh
curl -fsS "$SCRIPT_URL/deployments" \
  -H "Authorization: Bearer $CLOUDFLARE_API_TOKEN" |
  jq -e 'select(.success) | .result.deployments[0] | select(.) | {id, created_on, versions}'
```

1. 记录部署 ID、版本 ID 和流量比例。没有记录或版本不匹配时，将发布标为待确认。
2. 查看目标环境的流量分配和配置传播。至少一个实例已就绪不代表全部实例已同步。灰度发布要分别验证候选版本和稳定版本，参考 [灰度与定向验证](/docs/guides/workers-gradual-deployments.md.txt)。
3. 用实际业务域名发送无副作用请求。以下示例仅适用于上面的最小 Worker，`WORKER_URL` 是不带末尾斜杠的访问地址。其他项目换成对应路径和断言。

```sh
set -eu
: "${WORKER_URL:?missing Worker URL}"
body=$(curl -fsS --max-time 10 "$WORKER_URL/api/health")
printf '%s' "$body" | node -e 'const fs = require("node:fs"); if (JSON.parse(fs.readFileSync(0, "utf8")).ok !== true) process.exit(1)'
test "$(curl -sS --max-time 10 -o /dev/null -w '%{http_code}' "$WORKER_URL/api/missing")" = 404
```

### 验收开启 Access 的页面

使用[登录验收清单](/docs/guides/agent/identity.html)分别测试匿名访问、允许和拒绝的账号。CI 服务令牌只能验证机器访问。无法登录时，把个人资料和权限测试标记为未验证。

## 根据症状收集证据

| 症状 | 首先检查 | 下一步 |
| --- | --- | --- |
| 版本已同步但 HTTPS 返回 404 | 按[路由检查](/docs/guides/agent/troubleshooting.html#已发布但-https-返回-404)核对版本头、默认域名、应用域名和根路径 | 确认业务域的路径指向预期 Worker 并受正确的 Access 策略保护。不要改用 HTTP 或重复创建 Worker |
| 保存 Access 策略后旧个人凭据返回 401 | 核对策略版本与业务域名。恢复旧策略也不会恢复旧凭据 | 在浏览器重新登录或对业务域名重新执行 `krun access token`。使用新凭据后仍返回 403 时检查访问规则 |
| Wrangler 提示 Cron 只支持空数组 | 先查部署记录和流量比例，确认代码是否已发布 | 触发器失败不会回滚已经发布的版本。去掉 Cron 配置，按需申请回滚 |
| CLI 确认授权返回 403 `Invalid origin` | 核对确认页的响应策略和表单请求的 `Origin` | 按 Krun Access 指南中的「验证与排错」检查认证中心。普通访客可直接打开业务地址，单独验证登录 |
| 构建失败 | 项目目录、锁文件、入口、构建日志中的首个失败命令 | 用相同目录和依赖版本本地复现 |
| 未授权或找不到 Worker | endpoint、身份、组织、工作空间、环境和资源权限 | 核对授权范围，先排除目标选错，避免重复创建 |
| 页面能打开，API 返回 HTML | 单页应用回退、`assets.run_worker_first`、路径与内容类型 | 用不存在的 API 路径验证 404 |
| 发布后部分请求仍是旧版本 | 灰度比例、配置传播、缓存和实际命中版本 | 区分正常分流与未完成同步 |
| 应用返回 HTTP 503 `database_not_bound`，或 `env.DB`、`env.FILES` 未定义 | 目标环境是否配置同名绑定、对应配置是否已发布 | 核对 Worker 版本和绑定名后再测 |
| 5xx 或超时 | 同一时间窗的版本、错误日志、运行池网络和下游耗时 | 对照稳定版本，提供脱敏的请求 ID 和错误摘要 |

如果业务地址返回 HTTP 503，且配置传播显示所有实例状态未知，先请平台侧核对运行实例和配置订阅。提供工作空间、Worker、版本、部署 ID 和请求时间，只附上定位问题所需的脱敏日志。

交付时写清已验证的版本、请求和未解决的问题。未经授权不要改变流量或回滚。应用回滚不会自动撤销数据库变更。
