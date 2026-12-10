---
title: Workers 观测
description: 在 Worker 详情的「可观测」中按环境和时间查看指标、业务日志和异常。
---

在[控制台的 Workers 列表](/?page=workers)打开你有权查看的 Worker，选择环境，再点「可观测」①。默认显示「指标」。点击「日志」②可以查看同一个 Worker、环境和时间范围内的业务日志。

[![① 可观测入口，② 日志页签，③ 时间范围，④ 日志滚动区](/docs/screenshots/workers-observability/worker-logs-console.png)](/docs/screenshots/workers-observability/worker-logs-console.png)

用「时间范围」③选最近 15 分钟、1 小时、6 小时或 24 小时。切换页签会保留同一段起止时间，点击「刷新」才会把结束时间更新到现在。在日志框④内滚动可查看选定环境最近的 100 条原始日志，也可以按级别筛选。日志时间显示为「2 分钟前」等相对时间，悬停可查看具体时间。运行时记录的堆栈与日志正文一起显示。截图使用样例日志。

指标看板还可按版本比较请求数、5xx 比例和响应延迟。如果找不到旧版本，先扩大时间范围。若看板要求登录，点击「在 Grafana 中打开」，登录有相应数据源访问权限的 Grafana 账号，再返回控制台刷新。

在 **Environment** 中选择 **All**，可以同时比较生产和预览版本的请求数 ①、HTTP 5xx 比例 ②，以及 P50、P95 和 P99 响应延迟 ③。

[![① 请求数，② HTTP 5xx 比例，③ 响应延迟](/docs/screenshots/workers-observability/workers-metrics-environments.png)](/docs/screenshots/workers-observability/workers-metrics-environments.png)

向下滚动到 **Worker CPU time** 面板 ④，按选定环境和版本对比 CPU 消耗速率。数据汇总自各 serving Pod。面板仅显示使用支持 CPU 计量的 Linux AMD64 runtime 收集的数据。下方截图使用样例数据。

[![④ Worker CPU time 面板](/docs/screenshots/workers-observability/workers-cpu-time.png)](/docs/screenshots/workers-observability/workers-cpu-time.png)

在 **Worker V8 memory by Pod** 面板 ⑤ 中查看同一个版本在各 Pod 上的内存。图例依次显示环境、版本和 Pod。下方截图使用样例数据。

[![⑤ Worker V8 memory by Pod 面板](/docs/screenshots/workers-observability/workers-v8-memory.png)](/docs/screenshots/workers-observability/workers-v8-memory.png)

也可以用 CLI 查询日志或获取看板地址。先按 [CLI 指南](/docs/guides/krun-cli/)安装并登录，或设置 `KRUN_ENDPOINT` 和有 Worker 读取权限的 `KRUN_TOKEN`。用 `krun org list` 查组织 ID，并用 `krun workers list --org ORG_ID` 查 Worker ID。将下面的 ID 替换成查询结果。

```bash
ORG_ID='替换为组织 ID'
WORKER_ID='替换为 Worker ID'
krun workers log-entries --org "$ORG_ID" --worker "$WORKER_ID" \
  --environment production --minutes 15 --level error --limit 50
krun workers metrics --org "$ORG_ID" --worker "$WORKER_ID"
krun workers logs --org "$ORG_ID" --worker "$WORKER_ID"
```

`log-entries` 返回 JSON。`enabled: true` 时，`entries` 是匹配的日志。用 `--environment` 选择你有读取权限的环境，省略 `--level` 时查询全部级别。

## 用 Wrangler 看实时日志

把 `KRUN_ENDPOINT` 设为控制台地址，`KRUN_TOKEN` 设为有生产环境 `worker.read` 权限的 KRUN API Key。可以沿用已有的 Wrangler 登录配置或组织 Key。用 `krun org list` 查 `ORG_ID`，用 `krun workers list --org "$ORG_ID"` 查 Worker 脚本名 `WORKER_NAME`。

```bash
CLOUDFLARE_API_BASE_URL="${KRUN_ENDPOINT%/}/api/v1/cloudflare/client/v4" \
CLOUDFLARE_ACCOUNT_ID="$ORG_ID" \
CLOUDFLARE_API_TOKEN="$KRUN_TOKEN" \
npx wrangler@4.155.0 tail "$WORKER_NAME" --format json
```

如需独立的只读 Key，将以下策略保存为 `worker-tail.yaml`，替换组织和 Worker 资源 ID。由有权创建组织 Key 的用户执行 `krun keys create --org "$ORG_ID" --name worker-tail --expires 24h --policy worker-tail.yaml`，将生成的 Key 保存在本地 `KRUN_TOKEN` 变量中。

```yaml
schema_version: 1
statements:
  - effect: allow
    actions: [worker.read]
    resource:
      kind: worker
      organization_id: ORG_ID
      ids: [WORKER_ID]
    conditions:
      environments: [production]
```

会话建立后向生产 Worker 发起一次会打印日志的请求，等待几秒，终端会收到原始日志。支持基础 Tail 命令。历史日志可通过控制台「可观测 → 日志」或 `krun workers log-entries` 查询。

| 现象 | 检查方式 |
| --- | --- |
| HTTP 401 或 403，错误码 `10000` | 核对 KRUN Key 和生产环境的 `worker.read` 权限。 |
| HTTP 404，错误码 `10007` | 核对组织 ID 和 Worker 脚本名。 |
| HTTP 422，错误码 `10021` | 使用不带服务端过滤选项的 `wrangler tail`。 |
| HTTP 503，错误码 `10021` | 检查 KRUN Server 的 `worker_log_query_url` 与 Worker 密钥配置。 |
| 已建立会话但无日志 | 发起新的生产请求，确认请求会打印日志，检查网关对 WebSocket Upgrade 的转发。 |

## 指标口径

| 面板 | 含义 |
| --- | --- |
| Requests | 每个图表时间区间内转发到 Worker 执行并结束的 HTTP 请求数。静态资产直出走独立路径。 |
| HTTP 5xx ratio | 上述请求中返回 HTTP 5xx，或转发后在拿到响应前失败的比例。无请求时该时间区间留空。 |
| Response latency | 从转发开始到拿到 Worker 响应的 P50、P95 和 P99，包含调用过程中发生的冷加载。 |
| Worker CPU time | 每秒消耗的请求执行线程 CPU 秒数。I/O 等待、Worker 启动和其他线程的 CPU 时间不计入。异常退出或采集间隙可能导致少记。 |
| Worker V8 memory by Pod | 同一 Pod 上该版本仍在 Loader 缓存中的实例，最近一次采样的 V8 堆与外部内存之和。实例移出 Loader 后不再产生样本。容器内存工作集在 Workers Runtime 看板按 Pod 查看。 |

版本级数据从平台升级 serving runtime 后开始积累。如果三个面板都显示 `No data`，先选中有流量的环境和时段，再请求一个已知会执行 Worker 的 HTTP 路径。采集周期默认为 30 秒。发送请求后等待至少两个采集周期，再刷新看板。

## 看板排查

| 现象 | 原因和处理 |
| --- | --- |
| 「尚未配置 Grafana 指标看板。」 | 联系平台管理员配置 `worker_metrics.grafana_url`。 |
| 「尚未配置 Grafana 日志看板。」 | 联系平台管理员配置 `worker_logs.grafana_url` 和对应的数据源权限。 |
| `log-entries` 返回 `enabled: false` | 平台管理员还没有在主配置里设置 `workers.worker_log_query_url`。配置 `vlselect` 查询地址后重新发布 Go 控制面。未配置期间，控制台可使用已启用的 Grafana 日志看板。 |
| `422 LOG_QUERY_INVALID` | 检查日志级别、时间范围和条数。查询窗口最长 24 小时，`--limit` 取 1 到 200。 |
| `503 LOG_UNAVAILABLE` | 控制面访问日志存储失败。请平台管理员确认 Go 控制面能访问 `vlselect` 的 `/select/logsql/query`，再刷新。 |
| `403 FORBIDDEN` | 当前登录用户或 API Key 缺少对应 Worker 环境的 `worker.read` 权限。选择有读取权限的环境。 |
| **Worker V8 memory by Pod** 显示 `No data` | 所选版本尚未加载、已移出 Loader，或 serving runtime 未启用内存采样。向该版本发送会进入 Worker 的请求，等待一个采集周期后刷新。 |
| 直开 Grafana 后仍提示无权访问 | 当前 Grafana 账号缺少看板或数据源的访问权限。联系 Grafana 管理员为账号授予对应范围的访问权限。 |
| 直开 Grafana 能看到数据，嵌入区域为空或浏览器显示拒绝连接 | 嵌入设置或浏览器会话可能阻止加载。先在 Grafana 登录并刷新可观测页。若仍失败，请让平台管理员检查两端的 CSP 与 Grafana 嵌入配置。 |

[Markdown 原文](/docs/guides/workers-observability.md.txt)
