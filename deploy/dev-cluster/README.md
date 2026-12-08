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
