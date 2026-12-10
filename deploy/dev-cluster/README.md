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

开发集群中的 serving runtime 以 OTLP/HTTP 直接写入 VictoriaLogs Service，控制面通过同一个 Service 查询。用 `docker build -t krun-runtime:dev workers/runtime` 重建 runtime 镜像后应用清单。业务 Worker 的 console 日志和异常由运行时采集。Grafana 首次启动需要下载清单指定的签名插件。

在独享开发环境下把 Grafana 转发到本机：

```bash
kubectl -n krun-dev port-forward svc/grafana 3000:3000
```

浏览器打开 [KRUN Worker Logs](http://127.0.0.1:3000/d/krun-worker-logs/krun-worker-logs)，使用 `admin` 和开发 Secret `krun-dev-log-secrets` 的 `GRAFANA_ADMIN_PASSWORD` 登录。可以按 Worker、日志级别和时间筛选，展开异常查看堆栈。看板访问权限适用于整个开发环境。

在控制台的 Worker 详情打开「可观测 → 日志」即可查询原始日志，页面也提供 Grafana 看板入口。开发清单的 `worker_logs.grafana_url` 使用浏览器能访问的回环地址。若浏览器阻止跨站 iframe 携带 Grafana 登录会话，把清单内控制面的 `public_url` 改为 `http://127.0.0.1:30090`，重新应用清单并重启 `deployment/krun-control`。执行 `kubectl -n krun-dev port-forward svc/krun-control 30090:9000`，登录同为 `127.0.0.1` 的控制台和 Grafana。也可从日志页点「在 Grafana 中打开」直接查看。

单集群清单只 provision 日志看板；接已有指标看板时另配置 `worker_metrics`。配置两类看板时，每类使用自己的 Grafana 权限。

通过已配置的控制台地址与 KRUN API Key 使用 [`wrangler tail`](../../user-docs/src/content/docs/guides/workers-observability.md#用-wrangler-看实时日志)。本机通过端口转发测试时，将 `KRUN_ENDPOINT` 设为与控制面 `public_url` 一致的地址。Tail 订阅 VictoriaLogs 中新入库的生产日志，通常延迟几秒。

OTLP 上报超时为 1.5 秒，使用有界队列。故障期间 runtime 仍处理业务请求。通过 `krun_worker_log_records_dropped_total` 查看丢弃数。

## 构建日志

先用 `docker build -t krun-worker-builder:dev workers/builder` 构建新版 Builder 镜像。新 Job 将 build 和 pack 的 stdout/stderr 直写 VictoriaLogs 的 JSON Lines 接口。控制面按构建 ID 查询并验证记录签名。用「构建详情」或 `krun build logs --follow` 查看。开发 VictoriaLogs 的三天保留期同时适用于构建日志和 Worker 运行日志。
