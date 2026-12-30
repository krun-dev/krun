# 部署

已有 Kubernetes + Gateway API/kgateway 的公司环境，使用
[部署说明](../deploy/production/README.md)包含镜像构建和主配置示例。Kubernetes 资源及 Gateway 由部署方维护。

生产控制台是纯静态站点：`npm run build` 生成 `dist/console/index.html`、`assets/`、用户文档和多平台 CLI 下载文件。构建需要 Go 工具链、Git、Python 3 和 Node.js 22.23.4 或更新的受支持版本（22.x 或 24+）；这些 CLI 是静态文件，无需生产 Node 运行时。把 **`dist/console/` 的内容** 上传到 OSS bucket 根目录；生产
环境不运行 Node，也不要把仓库、`dist/` 的其他内容或配置文件一起上传。

控制台与控制面 API 共用一个公开 origin。这个 origin 前的 CDN / 反向代理必须实现且只实现：

| 外部路径 | 上游 |
| --- | --- |
| `/api/*` | Go 控制面，保留原始路径 |
| `/*`（其余路径） | OSS 静态 bucket；不存在的对象返回 404 |

页面状态保存在查询参数中，因此不需要把未知路径重写到 `index.html`。OSS 的 default
document 设为 `index.html` 即可。只有 bucket 域名、没有同域 `/api/*` 转发能力的
静态托管不能运行本控制台。

CLI 的正式版本来自当前干净提交上的唯一 `cli-vYYYY.M.N` Git 标签。月和当月发布序号从 1 开始，不补零。发布者按 UTC 月份分配序号，建议在发布提交上创建注解标签，例如 `cli-v2026.11.3`，再从该标签构建控制台。同一标签重建时继续使用同一版本号。未打标签的构建使用 `dev+<提交号>`，有本地改动时再加 `.dirty`。

控制台只构建 macOS ARM64、Linux AMD64 和 Windows AMD64 三个 CLI 下载包。下载清单的版本号与打包进二进制的版本号一致，并记录提交、发布时间和各平台文件的 SHA-256。控制台用户的自动检查只读取当前同源入口的 `/downloads/manifest.json`。上传时先上传二进制，最后更新下载清单。

加载包含 Workers 的配置示例前，先提供各 pool 的随机 Runtime 和管理令牌（例如
`openssl rand -hex 32`），以及 `workers.secrets_keys` 对应的环境变量（`openssl rand -base64 32`）。
配置了业务对象存储游标时，提供 32 字节随机密钥的无填充 Base64URL 编码。

## 后端配置

```yaml
listen: 0.0.0.0:8080
public_url: https://console.example.com
development: false
static_dir: ""
trusted_proxy_cidrs:
  - 10.20.0.0/16 # 只填写真实 CDN / 反向代理的源网段
db: ${KRUN_DATABASE_URL}
```

`public_url` 必须是浏览器实际使用的 HTTPS origin。OAuth 回调地址是
`https://console.example.com/api/auth/<provider-id>/callback`，CLI 使用
`krun login --endpoint https://console.example.com`。后端不会从 Host 或
`X-Forwarded-*` 猜测公开地址。

`trusted_proxy_cidrs` 只决定哪些直接上游有权提供 `X-Forwarded-For`；未列出的来源
即使伪造该头也不会改变认证限流身份。生产应在防火墙层同时限制后端只能由这些上游
访问。

浏览器认证依赖同源 Cookie（Secure、HttpOnly、SameSite=Lax），后端不提供 CORS。
不要把前端改成请求另一个域名，也不要在前端注入后端地址或凭据。

### 拆分公开 API 与 Runtime 控制面（`--role`）

`krun-server serve` 默认以 `--role=all` 在单进程内同时提供公开 API、后台协调器和 Runtime 内部控制面。生产环境可将两者拆为独立 Deployment 隔离故障域并分别扩缩容，继续共用同一份主配置和 PostgreSQL：

| 启动参数 | 监听端口 | 后台循环 | 健康检查路径 |
| --- | --- | --- | --- |
| `--role=all`（默认） | `listen` + `internal_listen` | 构建/发布/保留清理 | `/api/healthz`、`/api/internal/healthz` |
| `--role=api` | 仅 `listen`（`/api/*`） | 构建/发布/保留清理 | `/api/healthz` |
| `--role=access` | 仅访客 Access 与公开健康检查，用于[在线切换](storage.md#0009-到-0010-保持业务在线) | 无 | `/api/healthz` |
| `--role=runtime` | 仅 `internal_listen`（`/api/internal/workers/*`） | 无（纯数据面配置/凭据服务） | `/healthz`、`/api/internal/healthz` |

```bash
# 公开控制面与后台协调
krun-server serve --config /config/control.yaml --role api

# 仅面向 Runtime / Validator Pod 的内网配置与凭据服务（可独立 HPA）
krun-server serve --config /config/control.yaml --role runtime
```

注意：`--role=runtime` 要求配置 `workers` 与 `internal_listen`；`merged_deployment: true` 模式仅支持 `--role=all`。

### 按来源 IP 跳转到内网控制台

当 Go 通过 `static_dir` 直接提供控制台时，可以在同一份主 YAML 中启用域名跳转。
以下字段合并到现有配置。将 `trusted_proxy_cidrs` 换成直接连接 Go 的可信代理网段，将
`domain_redirect.ips` 换成请求头中实际出现的出口 IP 列表。列表支持 IPv4 和 IPv6 单地址。

```yaml
public_url: https://console.example.com
static_dir: dist/console
trusted_proxy_cidrs: [192.0.2.0/24]
domain_redirect:
  ips: [198.51.100.10, 198.51.100.11, "2001:db8::10"]
  target_url: https://console-internal.example.com
```

Go 先确认直接上游可信，再从右向左解析 `X-Forwarded-For`，剥离可信代理地址。
该头缺失时依次查找 `X-Forward-For` 和单值 `X-Real-IP`。最外层代理须清除客户端传入的
这三个头，再写入由代理确认的地址。保留原始 `Host`，以便 Go 识别 `public_url` 的域名。

来源命中时，原入口的控制台 GET 和 HEAD 请求返回 302，保留路径和查询参数。
API、健康检查和 Runtime 请求继续由原入口处理。CLI 安装脚本、下载文件、浏览器授权页及其
静态资源也由原入口提供，CLI 继续使用已配置的 endpoint 完成授权、续期和升级。
目标入口需要将相同路径转发到控制面。身份提供商和仓库 OAuth 应用需要登记目标域名下的
回调地址。两个入口分别使用各自的浏览器 Cookie，CLI 在其配置的 endpoint 上完成授权。
如果启用对象存储浏览器直传，物理桶 CORS 还须允许目标 origin。省略 `domain_redirect` 即关闭跳转。
静态内容由 OSS/CDN 直接提供时，在静态请求到达 OSS 之前由入口网关执行跳转规则。

使用更新后的 YAML 重启控制面。从已列出的出口网络运行下列命令，将示例域名替换为实际入口。
预期返回 302，且 `Location` 为目标域名下的 `/?page=workspaces&workspace_resource=workers`。从其他网络执行时，预期返回正常控制台响应。

```bash
curl -sSI 'https://console.example.com/?page=workspaces&workspace_resource=workers'
```

已发布 CLI 制品时，从同一网络执行 `krun upgrade --check --endpoint https://console.example.com`，
预期正常显示已安装或已发布版本。

## 路由示例

仓库中的 [`deploy/production/nginx.conf.example`](../deploy/production/nginx.conf.example)
是同一契约的 Nginx 模板。替换证书路径、域名和上游，将静态根目录指向完整的
`dist/console/`，然后执行 `nginx -t`。模板服务控制台、文档和 CLI 下载；未知路径返回 404。
使用云 CDN 时配置等价的两个 origin behavior：优先匹配
`/api/*` 到 Go，其余请求到 OSS；OSS 对不存在的对象返回 404。

代理必须透传 Host、Cookie、Authorization、Origin、X-CSRF-Token 和响应
Set-Cookie；`/api/*` 不得缓存。每一层代理都应把自己的直接下游地址追加到
`X-Forwarded-For`；最外层 CDN 应清洗公网传入的同名头。Go 会从右向左剥离
`trusted_proxy_cidrs`，并采用遇到的第一个不可信地址作为客户端地址。

Starlight 的页面、搜索索引、Markdown 原文和客户端资源均随构建输出到 `/docs/`，无需登录。文档入口为 `/docs/`，静态托管需将目录默认文档设为 `index.html`；CLI 下载文件也需随静态产物一起上传。

CLI 的 `krun upgrade` 从同源 `/downloads/manifest.json` 读取版本和各平台文件的 SHA-256，再下载对应二进制。构建脚本将 Git tag/commit（工作区有修改时带 `-dirty`）同时写入二进制版本和 manifest。部署时先上传二进制、最后上传 manifest，并让 `/downloads/*` 每次重新验证缓存（不要 immutable）；发布期间文件与 manifest 不一致时，CLI 会拒绝替换并提示重试。上述文件均为公开静态资源，不需要新后端路由或运行期代理。

`index.html` 和 `/docs/` 必须 `no-store`（或至少每次重新验证），带内容哈希的 `/assets/*` 才能
长期 immutable 缓存。静态入口还应下发 CSP、`nosniff`、点击劫持和 Referrer-Policy
等浏览器安全头；Nginx 模板给出了与当前纯静态前端兼容的基线。

启用文件浏览器时，文件字节使用后端授权的短期链接直连对象存储。物理桶必须允许控制台
origin 的 CORS，静态 HTML 的 CSP `connect-src` 必须增加精确的对象存储 origin；Go API
仍只走同源 `/api/*`。操作步骤与自有 CDN 域名见 [文件与分发](bucket-objects.md)。

健康检查访问 `/api/healthz`。它执行轻量数据库连通性检查，不加载完整 IAM 或
Workers 状态。启用 `workers:` 时必须配置 `internal_listen`，并通过内部 Service 与
NetworkPolicy 仅暴露给 runtime；该端口承载配置流、制品下载和 ACK。默认仅在集群内使用；需要域名回调时，
部署方可显式设置 `workers.runtime_api_url`，由选定 Gateway 将
`/api/internal/workers/*` 转发到内部 Service，继续校验 pool 凭据，见
[资源池配置](workers-pools.md#runtime-api-地址)。任一监听器绑定失败都会让进程退出，不会留下半健康实例。

## 本地

日常开发遵循 local-first 拓扑，详见 [local-dev.md](local-dev.md)。Vite 只在本机把
`/api/*` 代理到 Go。也可以执行 `npm run build` 后让 Go 用 `static_dir: dist` 直接
托管 `dist/console/`，访问 `http://127.0.0.1:8080/`。

## 发布门禁

```bash
npm ci
npm run build
make check-secrets check-static-build
```

只有输出包含 `publish_allowed=true` 且 `dist/console/` 中仅有静态产物时才上传。
CI 还会运行 Go race 测试以及 builder/runtime 测试。

## 合并部署兼容模式

只暴露一个 HTTP 端口的发布平台可在主 YAML 中配置：

```yaml
listen: 0.0.0.0:8080
internal_listen: 0.0.0.0:8081
merged_deployment: true
```

默认 `false` 保持主端口与 Runtime API 入口分离。开启后，主端口仅将
`/api/internal/workers` 及其子路径转发到本机内部监听器，不转发其他路径；
通配绑定使用 loopback，指定本机地址时使用该绑定地址，不使用进程的 HTTP 代理。
Authorization、X-Runtime-Pool、方法、请求体和查询参数保持原样，内部端口继续校验
pool 凭据；匿名请求仍返回 403。内部监听不可用时返回 503，两个监听器仍都必须启动。

`workers.runtime_api_url` 控制 workerd 回调地址；`merged_deployment` 控制主入口是否接收
该回调。开启后，部署方可将域名的 Runtime API 路由指向主 Service，统一
转发整个域名到主端口。此模式不拆分进程或改变后台任务认领机制。
