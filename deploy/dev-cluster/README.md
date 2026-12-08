# krun 单集群一键开发环境

无需 LoadBalancer，无需 Gateway API / kgateway CRD，单文件一键拉起完整开发栈：

- **PostgreSQL**：单节点 + `PersistentVolumeClaim` (`postgres-data`)
- **MinIO**：单节点 + `PersistentVolumeClaim` (`minio-data`)
- **krun-control**：控制台与控制面 API，暴露在 `NodePort 30090`
- **krun-runtime**：基于 Pingora Supervisor 托管的多 `workerd` 执行池（含 Watchdog 自愈、动态 CPU 降级隔离、短请求超时兜底与 Peer 子集化），暴露在 `NodePort 30080`

## 快速启动

1. 按目标集群的 StorageClass 和镜像仓库替换 `krun-dev.yaml` 中的 `storageClassName` 与 `image` 字段（请勿将生产凭据或 kubeconfig 提交到仓库）。
2. 一键拉起：

```bash
kubectl apply -f deploy/dev-cluster/krun-dev.yaml
kubectl -n krun-dev get pods,svc
```

3. 配置本机 Host（把 `<NODE_IP>` 替换为集群任意 Ready 节点 IP）：

```text
<NODE_IP>  console.krun.local hello.krun.local
```

4. 访问 HTTP 场景：

```bash
# 控制台 / API
curl http://console.krun.local:30090/api/healthz

# Worker HTTP 请求（无需 LB，直接通过 Host 路由）
curl -H "Host: hello.krun.local" http://<NODE_IP>:30080/

# 查看 Supervisor 指标（含 Watchdog 重启、自动降级到 Compute 组计数等）
kubectl -n krun-dev port-forward svc/krun-runtime 8084:8084
curl -s http://127.0.0.1:8084/metrics | grep -E 'krun_execution_(slot_watchdog|auto_demot|routes_total)'
```

## Worker 业务日志

开发集群清单同时启动一个日志入口、带 PVC 的 VictoriaLogs 和 Grafana。用 `docker build -t krun-runtime:dev workers/runtime` 重建镜像，再应用清单，运行池和日志入口使用同一个镜像。workerd 通过平台绑定发送五个 console 级别和请求、`waitUntil` 异常，业务 Worker 不需接 SDK。入口和 Grafana 都通过内网 Service 访问。修改 `krun-dev-log-config` 的 `KRUN_VICTORIALOGS_URL` 可以为日志入口、控制面和 Grafana 统一指定已有的 VictoriaLogs。Grafana 首次启动需要能下载 YAML 中配置的签名插件。

在独享开发环境下把两个 Service 转发到本机：

```bash
# 一个终端
kubectl -n krun-dev port-forward svc/grafana 3000:3000
# 另一个终端
kubectl -n krun-dev port-forward svc/krun-log-receiver 9080:8080
```

浏览器打开 [KRUN Worker Logs](http://127.0.0.1:3000/d/krun-worker-logs/krun-worker-logs)，使用 `admin` 和开发 Secret `krun-dev-log-secrets` 的 `GRAFANA_ADMIN_PASSWORD` 登录。可以按 Worker、日志级别和时间筛选，展开异常查看堆栈。看板访问权限适用于整个开发环境。

在控制台的 Worker 详情打开「可观测 → 日志」即可查看同一个看板。开发清单的 `worker_logs.grafana_url` 使用浏览器能访问的回环地址。若浏览器阻止跨站 iframe 携带 Grafana 登录会话，把清单内控制面的 `public_url` 改为 `http://127.0.0.1:30090`，重新应用清单并重启 `deployment/krun-control`。执行 `kubectl -n krun-dev port-forward svc/krun-control 30090:9000`，登录同为 `127.0.0.1` 的控制台和 Grafana。也可从日志页点「在 Grafana 中打开」直接查看。

单集群清单只 provision 日志看板；接已有指标看板时另配置 `worker_metrics`。配置两类看板时，每类使用自己的 Grafana 权限。

分别将 `ORG_ID` 和 `WORKER_ID` 填为 krun 的组织和 Worker ID（不是脚本名或 Host）。用下面的命令打开日志，再向 Worker 发请求：

```bash
export CLOUDFLARE_API_BASE_URL=http://127.0.0.1:9080/client/v4
export CLOUDFLARE_ACCOUNT_ID="$ORG_ID"
export CLOUDFLARE_API_TOKEN="$(kubectl -n krun-dev get secret krun-dev-log-secrets -o jsonpath='{.data.LOG_TAIL_TOKEN}' | base64 --decode)"
npx wrangler@4.155.0 tail "$WORKER_ID" --format json
unset CLOUDFLARE_API_BASE_URL CLOUDFLARE_ACCOUNT_ID CLOUDFLARE_API_TOKEN
```

Tail 使用单副本的开发日志入口及独立开发 token。该 token 允许读取开发集群内任意组织的 Tail；替换清单中的开发占位凭据，保持这些 Service 不对公网开放。此入口支持原版 Wrangler 的基础订阅，暂不支持 Tail 过滤选项。应用配置后重启相应 Deployment 可使引用的环境变量生效。

日志发送有 250 ms 超时和有界队列。故障期间仍处理业务请求，丢弃记录由 runtime 的 `krun_worker_log_records_dropped_total` 和日志入口 `/health` 的 `writeErrors` 记录。

## 构建日志

新 Kubernetes Builder Job 将构建和打包阶段的 stdout、stderr 推送给同一个日志入口，由 VictoriaLogs 保存。控制面和日志入口使用 `krun-dev-log-secrets` 中的 `LOG_BUILD_SIGNING_KEY`。每个阶段使用短期凭据，日志身份由凭据决定。开发清单同时配好写入和查询地址，无需额外采集组件。

在「构建详情」或 `krun build logs --follow` 查看输出，也可用具备对应环境 `log.read` 权限的 krun API Key 从控制面运行 [`cf builds logs get`](../../docs/cloudflare-api.md)。开发 VictoriaLogs 的日志保留期为三天。日志入口超时或队列溢出时可能丢行，Builder 保持原有退出码。

升级时先更新控制面、日志入口和 Builder 镜像。开发清单会移除控制面读取 `pods/log` 的权限，应用前等旧构建任务结束。旧构建已保存的日志仍可按原保留期查询。
