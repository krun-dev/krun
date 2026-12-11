# 本地开发环境（local-first）

## 在本机启动

安装 Docker、kind、kubectl、Helm、Go、Node.js 和 Python 3。首次启动会构建镜像并下载集群依赖。

```sh
make dev
make dev-down
```

`make dev` 默认启动专用的本地 kind 集群，拉起 PostgreSQL、MinIO、控制面、构建器、workerd 与 kgateway。它会生成并复用 Worker Secret 和 Hyperdrive 的加密密钥。控制台及 API 同源，默认访问 [http://127.0.0.1:8080/](http://127.0.0.1:8080/)，文档在 [/docs/](http://127.0.0.1:8080/docs/)。

本地登录、OIDC 和组织自助创建等身份设置来自 `.data/dev.yaml`。初次启动会生成本地登录示例。需要的秘密值放在 `.data/dev.env`，由启动脚本读取。每次启动复用集群、镜像缓存、数据库、对象存储和加密密钥。`make dev-down` 关闭本机端口转发，开发数据保留在本地集群。

代码含有新的数据库迁移时，使用 `KRUN_DEV_MIGRATE=true make dev` 显式升级本地数据库。

指定 `KRUN_DEV_PORT` 可更改控制台端口。内部和外部 Worker 网关分别转发到本机 4382 和 4383，通过请求的 Host 路由到 Worker。使用真实 OIDC 时，回调地址的端口须与控制台一致。

## 使用远端开发运行池

设置 `KRUN_DEV_REMOTE` 后，`make dev` 使用下述 local-first 拓扑。公司生产集群部署使用 [production 部署包](../deploy/production/README.md)。

## 拓扑

```text
开发机                                远端主机 <dev-host>
├─ krun-server (Go)  :8080             ├─ nginx 80/443
├─ PostgreSQL        :25432            └─ kind: runtime-default + runtime-validator-default + kgateway
├─ 对象存储          本地 MinIO :9000 或外部 S3/TOS
├─ builder (node)    本地子进程
└─ Vite              :5173
        │                                     │
        ├─ 38443 → kind API                   │
        ├─ 38084 → runtime-validator-default:8083 ─┘
        ├─ 38080 → workers-mvp:8080
        └─ 38081 → workers-public:8080
```

- 控制面、Postgres、builder、前端都在开发机；对象存储可使用本地 MinIO 或外部 S3/TOS；改后端或 builder 不需要构建镜像。
- 对象存储统一使用签名读取：runtime 直接访问 `artifact_storage.runtime_endpoint`，不需要 selectorless Service 或集群内 MinIO Pod。
- 集群里只保留 `runtime-default`、不接业务 Gateway 的 `runtime-validator-default` 和 kgateway；旧的 backend/postgres/minio/tester deployment 已 scale 到 0。
- 业务 Worker 的 host 仍然是 `w-xxx-<env>.workers.test`；nginx 把外网域名改写成它。

业务入口统一使用共享路由，DNS / nginx / TLS 必须覆盖业务域名单层通配符。规则见 [域名与路由](workers-domains.md)。

## 远端运行池配置

`.data/dev.yaml` 是唯一的本地开发配置，已被 `git` 忽略。不要再创建 `config/development.yaml`、`.data/development-*.yaml`、`.data/sso-local.yaml` 之类的变体；需要改端口、数据库、Worker 参数或 SSO 来源时直接改这一份。

真实 token、密码、数据库/S3 凭据和内网主机/IP 只放在 `.data/`；提交前运行 `make check-secrets`（`make test` 也会执行），tracked 文件里只保留占位符或 `${KRUN_*}` 引用。

关键字段：

- `development: true`：`public_url` 必须指向回环地址，`listen` 和启用 Workers 时的 `internal_listen` 必须填写回环 IP，例如 `127.0.0.1:8080` 或 `"[::1]:8080"`。集群 runtime 需要直连开发机监听端口时，使用非开发模式和 Kubernetes builder。
- `builder_mode: local`：要求主配置设置 `development: true`，且 `public_url` 指向回环地址。builder 在本机以 `node workers/builder/build-worker.mjs` 运行，不创建 Kubernetes Job。Wrangler/custom build 会执行仓库代码，因此此模式只用于开发者自己的可信仓库；面向不可信租户必须使用 Kubernetes builder，并建议配置 `builder_runtime_class` 为 gVisor/Kata 等强隔离运行时。
- `gateways` / `domains`：网关实例与域名清单。每个域名绑定一个网关，并带一个只用于展示的 `label`；服务从中选择要用哪些域名。
- 网关的 `base`（如 `http://127.0.0.1:38080`）：控制台 invoke 经 SSH 隧道打到对应的集群网关实例。
- `validator_pool: default`：local-first 隧道脚本显式选择独立校验模式；通用部署默认为业务 Pod 校验。
- `runtime_pools[].validator_service: runtime-validator-default`：此 local-first 配置的候选在独立 validator 中加载。
- `runtime_pools[].validator_management_base: http://127.0.0.1:38084`：local-first 控制面通过隧道访问 validator；生产集群内通常留空，直接访问 Pod IP。
- 使用本地 MinIO 时，`artifact_storage.endpoint` 和 `artifact_storage.builder_endpoint` 指向开发机（通常是 `http://127.0.0.1:9000`）；本地 builder 使用同一地址。
- `artifact_storage.runtime_endpoint` 是 runtime 下载制品和静态文件所见的地址。本地 MinIO 使用
  `http://<minio-host>:9000`；该开发机地址由 `dev-runtime-config.sh` 同时加入 workerd
  `restrictPeers` allowlist 和 NetworkPolicy。不能使用 runtime 自己的 `127.0.0.1`。
- `artifact_storage.config_base_url` 可省略，由 runtime endpoint、寻址方式、桶和前缀生成；不能指向控制面的 loopback 地址。

## S3 兼容对象存储

对象存储配置统一放在 `.data/dev.yaml` 的 `workers:` 段，字段、寻址与访问模式
见 [对象存储](object-storage.md)。本地 MinIO 用 `managed`，已有私有桶用 `external`。
两种模式都使用签名读取。

local-first 渲染器对网络地址有以下约束：

- 存储端点支持公网 HTTPS，或显式 IPv4 地址的私有 HTTP/HTTPS 源站；端口来自 endpoint。
- 公网域名允许 DNS 和对应 HTTPS 端口；私有存储只放行指定 IP 和端口，不放行私有 DNS 网段。

`dev-runtime-config.sh` 从主配置生成 workerd 配置和 Secret。`workers.manage_network_policies` 默认 `false`，不生成或下发 NetworkPolicy；设为 `true` 才生成并下发本地开发策略。关闭开关不会删除集群已有策略，需由部署方自行检查和清理。Serving
启动时需要通过本地控制面确认配置代次。先确保 PostgreSQL 已启动，数据库升级按[手动在线迁移](storage.md#手动执行在线迁移)执行，本地使用 `.data/dev.yaml`。如果本地控制面还未运行，在独立终端启动它：

```sh
mkdir -p bin
go build -trimpath -o bin/krun-server ./cmd/krun-server
./scripts/dev-server.sh
```

控制面就绪后更新 Runtime，并刷新指向旧 validator Pod 的隧道：

```sh
curl -fsS http://127.0.0.1:8080/api/healthz
./scripts/dev-runtime-image.sh --build-only
./scripts/dev-runtime-config.sh
./scripts/dev-up.sh --refresh-tunnels
```

需要直连 PostgreSQL 时，在 `.data/dev.yaml` 的 `workers.local_database_egress` 中填写
实际数据库 CIDR 和 TCP 端口，每个目标一条。下例用文档地址表示待替换的 CIDR：

```yaml
workers:
  local_database_egress:
    - cidr: 192.0.2.0/24
      port: 5432
```

默认池和对应网络配置需允许数据库所在网络出网。运行 `./scripts/dev-runtime-config.sh`
重新生成并应用规则。该配置给 serving Pod 开放源库端口和 DNS。Worker 仍须绑定数据库，
并通过 workerd 的池级出网检查。数据库验证步骤见 [Workers 出网](workers-egress.md)。

## 本地变量（gitignored）

`.data/dev.env` 保存环境相关的非代码值；`dev-up.sh` / `dev-runtime-*.sh` 会自动读取，但不会覆盖命令行已设置的变量：

```bash
KRUN_DEV_REMOTE=<dev-host>
KRUN_DEV_KUBECONFIG=~/kind/kubeconfig
KRUN_DEV_CONTROL_HOST=<control-host>
KRUN_DEV_MINIO_HOST=<minio-host>
KRUN_DEV_MINIO_PORT=9000
KRUN_DEV_MINIO_LOCAL_URL=http://127.0.0.1:9000
KRUN_DEV_CLUSTER=<kind-cluster>
KRUN_DEV_RUNTIME_IMAGE=krun-worker-runtime:dev
```

`.data/dev.yaml` 中的 `artifact_storage.runtime_endpoint` 和 `artifact_storage.config_base_url` 可以直接引用
`${KRUN_DEV_MINIO_HOST}`；`dev-server.sh` 同样会先读取 `dev.env`，避免同一地址在两份
gitignored 配置中漂移。

仓库里不保存这些值；缺少 `.data/dev.env` 时脚本会直接报错，而不是使用内网默认值。

## 启动和停止远端运行池模式

```bash
./scripts/dev-up.sh      # 检查本地 MinIO，确保隧道、后端、Vite 都在运行
./scripts/dev-down.sh    # 停脚本管理的本地进程；MinIO / runtime 不动
```

打开：

- 控制台：http://127.0.0.1:5173/
- API：http://127.0.0.1:8080/api/

MinIO 由开发者在本机独立启动，凭据只放 `.data/dev.yaml`；`dev-up.sh` 只探测健康状态，不会把凭据复制到 `.data/dev.env`。脚本会构建一次后端二进制；之后改后端代码只需重新启动 `./scripts/dev-server.sh`（或再跑一次 `dev-up.sh`）。改 builder 代码直接生效，下一次构建就会用新脚本。

## 显式重建开发库之后

重建库必须先停止后端，并由开发者明确确认清空范围。初始化只创建当前 schema，
不会导入旧数据。重新登录后，对该本地用户重新执行一次 bootstrap。

新库初始化时生成新配置代次。复用原来的制品存储 prefix 时，新 checkpoint 发布到
`config/pools/<pool>/epochs/<epoch>/`，可以保留不可变制品和业务对象。若从备份还原已有库，
按[备份恢复步骤](../deploy/production/README.md#失败回滚与备份恢复)在启动前轮换恢复库的代次。
确认 serving 管理端 `/ready` 返回 200，并核对 `config_epoch`。

## Runtime 镜像与集群配置

serving runtime 与 validator 共用同一个 runtime 镜像。修改 `workers/runtime/` 后执行：

```bash
./scripts/dev-runtime-image.sh
```

它会构建 `krun-worker-runtime:dev`、加载到 kind、更新 `runtime-default` 与 `runtime-validator-default` 并等待 rollout。

如果集群重建，或开发机/MinIO 地址变化，重新应用 runtime 配置：

```bash
./scripts/dev-runtime-config.sh
```

脚本从 `.data/dev.env` 读取主机地址；需要临时改地址时直接覆盖环境变量，例如：

```bash
KRUN_DEV_CONTROL_HOST=<new-control-host> ./scripts/dev-runtime-config.sh
```

该脚本会写入 `runtime-config` 和不启动配置跟随/Ack 的 `validator-config`，确保独立
validator Deployment/Service 存在；启用策略管理时更新 runtime/validator NetworkPolicy，并把 in-cluster 的
backend/postgres/minio/tester 缩到 0。业务 runtime 下载制品时使用
`artifact_storage.runtime_endpoint` 的开发机地址。

validator 或 Gateway rollout 会让本地 38084/38080/38081 的 port-forward 失效；`./scripts/dev-up.sh` 会探测 `/ready` 并自动重建隧道。

## 外网域名

Worker 的外网访问：

```text
https://<worker-name>.<external-domain>/
```

内网入口：

```text
https://<worker-name>.<internal-domain>/
```

nginx 保留完整 Host，分别转发到域名绑定的 Gateway。

两个入口是**真正分开的两条数据路径**：

| 域名 | nginx upstream | 集群 Gateway 实例 |
| --- | --- | --- |
| `<external-domain>` | NodePort → `workers-public` | `workers-public`（listener `public`） |
| `<internal-domain>` | NodePort → `workers-mvp` | `workers-mvp`（listener `private`） |

- 域名本身就是路由 host，nginx 不再改写 Host，只把它转发到该域名绑定的网关实例。
- 服务在「路由与域名」里选择用哪些域名；每个环境在选中的每个域名下各有一个地址。
- **隔离边界**：内网和公网入口必须使用[互不重叠的通配域名](workers-domains.md#路由与隔离)。这样把一个入口的 Host 发到另一个 Gateway 才会返回 404。

在 kind 宿主机上验证（NodePort 32284 = 公网，30739 = 内网）。将
`EXTERNAL_WORKER_HOST` 和 `INTERNAL_WORKER_HOST` 设为已发布 Worker 的公网和内网主机名，
`NODE_ADDRESS` 设为 kind 节点地址：

```bash
curl -o /dev/null -w '%{http_code}\n' -H "Host: $INTERNAL_WORKER_HOST" "http://$NODE_ADDRESS:32284/"  # 404
curl -o /dev/null -w '%{http_code}\n' -H "Host: $EXTERNAL_WORKER_HOST" "http://$NODE_ADDRESS:30739/"  # 404
curl -o /dev/null -w '%{http_code}\n' -H "Host: $EXTERNAL_WORKER_HOST" "http://$NODE_ADDRESS:32284/"  # 200
curl -o /dev/null -w '%{http_code}\n' -H "Host: $INTERNAL_WORKER_HOST" "http://$NODE_ADDRESS:30739/"  # 200
```

## 远端 runtime 的前置条件

执行 `dev-runtime-config.sh` 后，kind runtime 指向开发机：

- `platform` 地址：`<control-host>:9001`（开发机控制面的 internal listener）。
- `CONFIG_BASE`：`http://<minio-host>:9000/<bucket>/config/pools/default`。
- `storage` network allow：`<minio-host>/32`、`<control-host>/32`。
- 启用 NetworkPolicy 管理时，检查策略允许 runtime 到上述地址的 9000/9001，以及本地管理隧道访问 8083。

如果开发机 IP 变了，需要同步改 runtime ConfigMap 里的 `<control-host>`、`CONFIG_BASE` 的 MinIO 地址（如果 MinIO 主机也变了）以及已启用的 NetworkPolicy，然后重启 runtime。

## 构建与发布流程

1. 在控制台创建服务，或调用 `POST /api/v1/orgs/{org}/workers`。
2. 上传源码包（`POST .../workers/{worker}/source-uploads` → PUT `source.tar.gz`）。
3. `POST .../workers/{worker}/builds`：控制面在**本机**启动 builder，约 1 秒完成；不创建 Job、不拉镜像。
4. `POST .../environments/production/deployments`：控制面在单个 runtime Pod 上 `/validate`，commit，写入本地控制面的 config revision；runtime 通过 `PLATFORM` 拉取并 ack。
5. 打开 `https://<external_host>/`，或用控制台的 invoke 调 `/headers` 等路径。

存储集成验证使用真实 local builder、对象存储、serving runtime 和浏览器；先登录并
完成本地用户的系统管理员初始化，再运行：

```sh
KRUN_UI_ORIGIN=http://127.0.0.1:5173 \
KRUN_DEV_GATEWAY_ORIGIN=http://127.0.0.1:38080 \
KRUN_DEV_STATIC_HOST=static.example.com \
KRUN_STORAGE_PREFIX=dev/run \
node deploy/workers-dev/storage.e2e.mjs
```

静态域名应填写主 YAML 中私有域对应的 `static_domain`。结果和浏览器截图保存到
被忽略的 `.data/dev-storage-e2e/`；测试组织和 Worker 保留，便于检查已部署页面。

## 显式 kubeconfig

本地或集群外运行控制面时，可在唯一主配置 `.data/dev.yaml` 的 `workers:` 段指定
凭证文件和 context：

```yaml
workers:
  namespace: workers-mvp
  kubernetes_kubeconfig_file: /absolute/path/to/kubeconfig
  kubernetes_context: test-cluster
  # 其余 Workers 配置保持在同一段中。
```

`kubernetes_kubeconfig_file` 必须是绝对路径；`kubernetes_context` 可省略，使用该文件的
`current-context`。这两项与 `kubernetes_api`、`kubernetes_token_file`、
`kubernetes_ca_file` 互斥，切换时应删除后三项。不会读取 `$KUBECONFIG` 或合并
`~/.kube/config`，指定文件或 context 不存在时启动失败。

客户端使用 client-go 处理 kubeconfig 的 CA、客户端证书、Bearer Token 和认证 transport；
文件内相对路径以 kubeconfig 所在目录为基准。tokenFile 每次请求重新读取，跟随文件
轮换；嵌入的 token 或证书更新后需重启控制面重新加载。若使用 exec 凭证插件，运行
控制面的主机必须安装文件中指定的插件，且插件须能非交互运行。

API 操作的 namespace 始终使用主配置 `workers.namespace`，不使用 kubeconfig context
中的 namespace。控制面到 runtime/validator、Gateway 和对象存储的网络连通性仍需
按 local-first 拓扑准备；kubeconfig 只负责 Kubernetes API 的连接和认证。

集群内部署应使用专用 ServiceAccount，避免将本机凭证文件打入镜像。运行时 kubeconfig
与 kubectl 使用的 `KUBECONFIG` 是不同入口。
