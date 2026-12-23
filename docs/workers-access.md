# 部署 Krun Access

Access 默认关闭。业务负责人按 Worker 环境配置访问权限，平台管理员负责接入身份源、认证域和入口。控制台的静态资源与 `/api/*` 路由保持原样。业务侧接入步骤、截图、最小权限 Key、CLI 和匿名路径示例见[访客访问控制](../user-docs/src/content/docs/guides/workers-access.md)。

## 首次启用

1. 按[数据库升级说明](../deploy/production/README.md#更新与恢复)应用迁移 0005。先在保持 `access.enabled: false` 的情况下升级所有服务池的 Supervisor、workerd 和入口网关配置。确认旧实例及失联副本已经摘流，再开启访问策略。只允许来自受信入口的私有执行请求，禁止对外暴露内部监听端口和 `/api/internal/*`。
2. 在[主配置](../config/example.yaml)中指定独立的 `access.public_url`，仅允许 HTTPS 域名。它不能与控制台、跳转目标或共享静态域重合。若认证域在 Workers 的托管后缀内，将完整主机名加入对应域名的 `reserved_hosts`。为认证域配置证书，把该主机的 `/cdn-cgi/access/*` 转发给 Go 服务的公开监听端口，保留 Host、查询参数和 Cookie。不要在网关缓存登录响应或记录查询参数、Cookie、身份头。
3. 启用主配置中对应的 OIDC 或 OAuth2 身份源，以 `access.providers[].provider_ref` 引用。在身份提供方登记 `<access.public_url>/cdn-cgi/access/callback/<access.providers[].id>`。例如示例配置的回调是 `https://access.example.org/cdn-cgi/access/callback/corp-oidc`。每个 Access 身份源登记一次，各业务域名无需单独登记。保持身份源 ID 和对应的上游主体命名空间稳定。
4. 配置 `user_id_claim` 和 `groups_claims`，后者可合并多个组或部门字段。仅在组路径具有可靠层级语义时启用 `group_match: path_prefix`。默认按完整值匹配。仅开放身份源能够可靠提供的 `rule_types`，邮箱规则需要已验证的邮箱。组信息在登录时读取，目录变更后可对受影响环境强制重新认证。
5. 使用密钥管理系统向所有 Go 副本注入同一份专用 RSA 私钥，示例变量为 `KRUN_ACCESS_SIGNING_KEY`。使用 PEM 编码的 PKCS#8 或 PKCS#1，长度 2048 到 4096 位。仅公钥下发到服务池。当前仅发布一把公钥，更换时需协调控制面和服务池刷新，预留访客重新登录的窗口。
6. 在所有控制面副本启用 `access.enabled`，确认所有服务池与新控制面重新建立配置连接，再向业务开放策略管理。配置连接会协商 `X-Krun-Access-Protocol: 1`。每个受保护主机须独占根路径前缀 `/`。任一环境受保护时，该 Worker 的共享静态域直链会被拒绝，改用受保护的业务域访问资源。

## 上线检查

安装 curl 和 jq，将下面的地址改为实际认证域。预期返回 HTTP 200 且 jq 输出 true。

```sh
ACCESS_ORIGIN=https://access.example.org
curl -fsS "$ACCESS_ORIGIN/cdn-cgi/access/certs" |
  jq -e '.keys | length == 1 and .[0].alg == "RS256" and .[0].kty == "RSA" and (.[0] | has("d") | not)'
```

使用[业务指南](../user-docs/src/content/docs/guides/workers-access.md)中的 CLI 命令配置测试环境。确认 `propagation.state` 为 `current`，用无痕窗口检查两个不同根域首次登录和第二次免密访问，再验证被排除用户返回 403、公开路径不含身份头、服务令牌撤销后受保护请求返回 401。完整本地复现见[验证流程](verification.md#krun-access)。

| 现象 | 排查和处理 |
| --- | --- |
| 认证域的公钥地址返回 404 或控制台 HTML | 检查认证域的独立路由、Host 和 `access.public_url`。 |
| 配置连接 HTTP 403 `ACCESS_PROTOCOL_REQUIRED` | 运行时过旧或代理吞掉协议头。摘流该节点，升级并检查配置流握手。 |
| `propagation.state` 为 `unknown` | 检查服务池成员发现、连接、协议协商及清单同步。断连副本可能仍按旧策略执行，收紧策略时需摘流或等待重新同步。 |
| 启动提示 `access.enabled is required while protected environments exist` | 数据库中仍有受保护环境。恢复原启用配置和密钥。回退到不支持 Access 的版本前先隔离业务入口，避免将受保护应用暴露为公开应用。 |
