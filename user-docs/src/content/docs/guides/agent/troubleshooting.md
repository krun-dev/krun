---
title: CLI 排障与重试
description: 先定位登录身份、资源范围和发布阶段，再决定等待、修正输入或重试。
---

记录命令名、退出码、时间、请求 ID、目标资源和环境。保留 stdout 的 JSON 与 stderr 的构建、操作进度。不要记录 Key、设备授权链接、Secret、数据库连接串或签名下载地址。

## 按现象处理

| 现象 | 常见原因 | 下一步 |
| --- | --- | --- |
| `invalid CLI config` | 空文件、格式错误或旧凭据格式 | 保留原配置，使用新的命名 profile 登录。不要用 `touch` 初始化 YAML |
| `configuration file must use .yaml or .yml` | profile 或策略文件扩展名不符合要求 | 使用 `--profile team` 或 `--profile ./team.yaml`，Key 策略文件用 `.yaml` 或 `.yml` |
| `UNAUTHENTICATED` | endpoint 切换、会话失效或环境变量覆盖 | 对同一 profile 核对 `config show`、`whoami`。检查 `KRUN_ENDPOINT` 和 `KRUN_TOKEN` 是否已设置，避免打印 Token |
| `items: []` 或 `WORKSPACE_REQUIRED` | 只选择了组织或未获工作空间授权 | 按[资源对照](/docs/guides/agent/resource-model.html)显式传入 `--org` 与 `--workspace`。先复查归属与权限，再决定是否新建 |
| `PERMISSION_DENIED`、HTTP 403 或兼容码 `10000` | 身份、Key 策略、资源或环境授权不匹配 | 组织 Key 不能操作工作空间。原生构建需 `build.start`，读取构建和运行日志需 `log.read`。工作空间 Key 不支持 `worker.invoke`，服务绑定用已授权的成员会话配置 |
| `RESOURCE_NOT_FOUND` 或兼容码 `10007` | 范围、名称、资源类型或权限错误 | 检查 `resource_path`。`deployments wait --operation` 接收操作 ID，`deployments view` 接收部署 ID |
| `LOCATOR_INVALID`、`LOCATOR_CONFLICT` | 名称不合法或已占用 | 选择获准的新名称，禁止直接更新同名资源 |
| `REVISION_CONFLICT` | 读取后配置或路由已变化 | 重新读取、比较实际变更，再使用最新 revision 提交。不要自动覆盖 |
| HTTP 422 或兼容码 `10021` | 兼容日期、flag、绑定或桶状态校验失败 | 读 `errors[].message`；检查日期范围、重复 flag、桶是否在目标工作空间启用。[配置边界](/docs/guides/wrangler-configuration.html) |
| `storage transfer failed` | 能列举桶，但客户端无法完成签名传输 | 先用 `r2 object head` 查元数据，再检查直传域名的网络可达性。[存储排障](/docs/guides/component-object-storage.html) |
| `EBADENGINE` | 当前 Node 与工具要求不一致 | 用 `node -v`、`npm view cf@1.1.0 engines` 核对。示例依赖从锁文件安装，打包复现固定使用 Wrangler 4.173.1 |
| `Could not apply service and environment tags` | Wrangler 未能写入分组标签 | 单独核对退出码、当前部署和业务请求。不要只因标签警告重复发布 |
| HTTP 404、410、503 | 路由未同步、环境停用、未发布或依赖不可用 | 检查域名、环境 enabled、部署和运行日志。应用也可能主动返回这些状态，结合响应体区分 |

## 已发布但 HTTPS 返回 404

如果部署已 `available`、传播已 `current`，先确认请求是否到达预期 Worker。使用 Bash、curl、jq 和[首次发布](/docs/guides/agent/cli-quickstart.html)的 `krun_agent`、`TARGET`、`ENV_NAME`。将 `WORKER_HOST` 设为待检查的业务主机名。以下命令只读，不跟随登录跳转，不输出 Cookie 或跳转参数。

```bash
: "${WORKER_HOST:?缺少业务主机名}"
krun_agent workers environments get "${TARGET[@]}" --env "$ENV_NAME" | jq '{enabled,hosts}'
krun_agent workers domains get "${TARGET[@]}" | jq '{network_profile,selected,catalog}'
krun_agent domains list "${TARGET[@]}" | jq '{items,application_hosts}'
curl -sS --max-time 10 -H 'Accept: text/html' -o /dev/null \
  -w 'HTTP %{http_code} version=%header{x-krun-version}\n' "https://$WORKER_HOST/"
```

- `curl` 7.84 之前不支持 `%header{…}`，可改用[首次发布中的响应头检查](/docs/guides/agent/cli-quickstart.html#核对版本与业务响应)。
- 404 有目标版本头时，先查应用是否处理 `/`、静态目录是否有 `index.html`。没有版本头时，核对 HTTPS 网关、域名后缀、环境和路径绑定。HTTP 能跳转不保证 HTTPS 可用。
- 若默认域名缺少 HTTPS 路由，请平台管理员核对入口。已有可用的[应用域名](/docs/guides/workers-hostnames.html)时，可在授权范围内将独立主机的根路径前缀 `/` 绑定到同一生产 Worker，再核对 Access 覆盖的域名。无需重复部署或另建 Worker。
- 切换网络返回 HTTP 409 `WORKER_NETWORK_REASSIGNMENT_REQUIRED` 时，已发布的 Worker 需平台管理员迁移运行实例。先确认确实需要换网。

## 发布超时或收到 504

先区分构建、发布操作、传播和业务请求。使用 Bash、jq 和[原生 CLI 指南](/docs/guides/agent/cli-quickstart.html)中的 `krun_agent`、`TARGET` 和 `ENV_NAME`。按已取得的 ID 选择下面的检查。

1. 只有 `BUILD_ID` 时，执行 `krun_agent build get "${TARGET[@]}" --build "$BUILD_ID"` 和 `krun_agent build logs "${TARGET[@]}" --build "$BUILD_ID" --follow` 查首个失败步骤。构建成功仍要查是否已有发布。
2. 有 `OPERATION_ID` 时，执行 `krun_agent deployments wait "${TARGET[@]}" --operation "$OPERATION_ID" --timeout 3m`。`failed`、`superseded`、`cancelled` 是失败终态。`available` 或 `succeeded` 后再查传播。
3. 请求中断没有操作 ID 时，先运行 `krun_agent deployments list "${TARGET[@]}" --env "$ENV_NAME"` 核对记录。结果不明时停止写入。重试同一次提交只能复用原来的 `--idempotency-key` 和相同输入。
4. 运行下面的只读检查。`pending` 或 `unknown` 时可继续限时等待，等待超时不代表发布失败。

```bash
krun_agent deployments status "${TARGET[@]}" --env "$ENV_NAME"
krun_agent deployments propagation "${TARGET[@]}" --env "$ENV_NAME" --wait --timeout 2m
```

超时后单独查询传播快照和错误日志，避免上一条命令的非零退出码中断收集。

```bash
krun_agent deployments propagation "${TARGET[@]}" --env "$ENV_NAME" |
  jq '{state,target_generation,membership_confirmed,applied,unsubscribed,lagging,unknown,rejected}'
krun_agent workers log-entries "${TARGET[@]}" --environment "$ENV_NAME" --minutes 15 --level error --limit 20 |
  jq '{enabled,events:[.entries[]? | {_time,level,version}]}'
```

`unsubscribed` 表示按需加载，不能单凭它认定未同步。持续无法确认成员、出现拒绝或业务持续 5xx 时，向平台维护者提供时间、版本、操作与部署 ID、脱敏请求 ID 和上述计数。恢复后重新验证 `current`、流量比例、响应头和业务结果。
