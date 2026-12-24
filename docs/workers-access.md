# 部署 Krun Access

Access 默认关闭。业务负责人按 Worker 环境配置访问权限，平台管理员负责接入身份源、认证域和入口。控制台的静态资源与 `/api/*` 路由保持原样。业务侧接入步骤、截图、最小权限 Key、CLI 和匿名路径示例见[访客访问控制](../user-docs/src/content/docs/guides/workers-access.md)。

## 首次启用

1. 按[数据库升级说明](../deploy/production/README.md#更新与恢复)应用迁移 0005。先在保持 `access.enabled: false` 的情况下升级所有服务池的 Supervisor、workerd 和入口网关配置。确认旧实例及失联副本已经摘流，再开启访问策略。只允许来自受信入口的私有执行请求，禁止对外暴露内部监听端口和 `/api/internal/*`。
2. 在[主配置](../config/example.yaml)中指定独立的 `access.public_url`，仅允许 HTTPS 域名。它不能与控制台、跳转目标或共享静态域重合。若认证域在 Workers 的托管后缀内，将完整主机名加入对应域名的 `reserved_hosts`。为认证域配置证书，把该主机的 `/cdn-cgi/access/*` 转发给 Go 服务的公开监听端口，保留 Host、查询参数和 Cookie。不要在网关缓存登录响应或记录查询参数、Cookie、身份头。
3. 启用主配置中对应的 OIDC 或 OAuth2 身份源，以 `access.providers[].provider_ref` 引用。在身份提供方登记 `<access.public_url>/cdn-cgi/access/callback/<access.providers[].id>`。例如示例配置的回调是 `https://access.example.org/cdn-cgi/access/callback/corp-oidc`。每个 Access 身份源登记一次，各业务域名无需单独登记。保持身份源 ID 和对应的上游主体命名空间稳定。
4. 配置 `user_id_claim` 和 `groups_claims`，后者可合并多个组或部门字段。仅在组路径具有可靠层级语义时启用 `group_match: path_prefix`。默认按完整值匹配。仅开放身份源能够可靠提供的 `rule_types`，邮箱规则需要已验证的邮箱。组信息在登录时读取，目录变更后可对受影响环境强制重新认证。
5. 使用密钥管理系统向所有 Go 副本注入同一份专用 RSA 私钥，示例变量为 `KRUN_ACCESS_SIGNING_KEY`。使用 PEM 编码的 PKCS#8 或 PKCS#1，长度 2048 到 4096 位。服务池和应用仅接收公钥。日常签发使用一把私钥，轮换期间可以同时信任多把公钥。
6. 在所有控制面副本启用 `access.enabled`，确认所有服务池与新控制面重新建立配置连接，再向业务开放策略管理。配置连接会协商 `X-Krun-Access-Protocol: 1`。每个受保护主机须独占根路径前缀 `/`。任一环境受保护时，该 Worker 的共享静态域直链会被拒绝，改用受保护的业务域访问资源。

## OIDC 组映射

默认从已验证的 ID Token 读取组。若身份源仅通过 UserInfo 提供分组，在 `access.providers[]` 中设置 `groups_source: userinfo`，并在 `groups_claims` 中列出所需字段。每个字段可以是单个非空字符串或字符串数组，支持点分路径。Krun 合并并去重各字段的值，保留每条完整路径。OAuth2 登录继续使用用户资料，省略 `groups_source`。

UserInfo 模式在 OIDC 登录回调时额外请求一次与签发者同主机的 HTTPS 端点，校验 `sub` 一致后只读取配置的组字段。账号、邮箱、邮箱验证状态和认证时间仍来自 ID Token。UserInfo 请求失败、主体不一致、配置的字段缺失或类型无效时，回调返回 401。请检查身份源是否返回全部配置字段，无组用户应返回空数组。切换来源后，已有会话保留登录时的组信息，需要立即更新时请强制重新认证。

例如字段值为 `/engineering/platform` 时，`group_match: path_prefix` 下的组规则 `/engineering` 会覆盖该用户，同时不会匹配 `/engineering-labs`。允许和排除规则都按此边界匹配，排除优先。路径开头的斜杠和大小写须与身份源一致。保存策略后，用已授权访客登录并在启用组身份字段的应用中请求 `GET /cdn-cgi/access/get-identity`，确认返回的 `groups` 数组包含完整路径。

## 签名密钥轮换

`access.signing_key` 是唯一用于签发入口凭据和业务断言的私钥。其公钥自动加入 JWKS。`access.verification_keys` 可选，列表中的每项为一把 2048 到 4096 位 RSA 公钥，采用 PEM 编码的 PKIX（`PUBLIC KEY`）或 PKCS#1（`RSA PUBLIC KEY`）。这些公钥只能用于验签。Krun 按公钥生成 `kid`，合并重复项并按 `kid` 排序，因此新旧副本可以发布相同的 JWKS。

1. **预发布**。保持旧私钥签发。在主配置中取消 `verification_keys` 的注释，用示例变量 `KRUN_ACCESS_VERIFICATION_KEY` 注入新公钥。滚动更新所有 Go 副本，逐一检查下方公钥接口，确认每个副本都返回新旧两把公钥的 `kid`。滚动重启服务池的 Supervisor 以刷新本地配置，并等待业务验签方的 JWKS 缓存更新。公钥接口的缓存时间为 60 秒，应用也可能有自己的缓存。
2. **切换签发**。将 `signing_key` 换为新私钥，同时将 `verification_keys` 换为旧公钥。滚动更新 Go 副本。整个切换期间公钥集合保持一致。确认新登录签发的凭据使用新的 `kid`，之前登录的用户仍能访问受保护路径。
3. **移除旧公钥**。从最后一个旧副本停止签发时起，等所有旧入口凭据和断言过期。按各环境最长 `session_duration` 与 `assertion_ttl` 的较大值预留时间。移除旧公钥，滚动更新所有 Go 副本和服务池，确认 JWKS 仅含预期的在用公钥，业务验签缓存也已更新。提前移除会让仍在有效期内的旧凭据验签失败。

## OIDC 重新认证时间

强制重新认证时，Krun 向身份源发送 `prompt=login` 和 `max_age=0`，要求 ID Token 包含以秒为单位的 `auth_time`。为容纳时钟偏差，允许该时间最早比本次登录开始早 30 秒，最晚比回调处理时间晚 30 秒。该容差仅用于上游时间戳，撤权前发起的登录流程和旧中心会话仍按本地毫秒时间判定。普通 OIDC 登录可省略 `auth_time`，缺失时不能凭该次登录满足强制重新认证要求。

## 上线检查

安装 curl 和 jq，将下面的地址改为实际认证域。预期返回 HTTP 200，第一条命令输出 true，第二条列出每把公钥的 `kid`。

```sh
ACCESS_ORIGIN=https://access.example.org
curl -fsS "$ACCESS_ORIGIN/cdn-cgi/access/certs" |
  jq -e '.keys | length > 0 and (length == (map(.kid) | unique | length)) and
    all(.[]; .alg == "RS256" and .kty == "RSA" and .use == "sig" and
      (.kid | length > 0) and (has("d") | not))'
curl -fsS "$ACCESS_ORIGIN/cdn-cgi/access/certs" | jq -r '.keys[].kid'
```

使用[业务指南](../user-docs/src/content/docs/guides/workers-access.md)中的 CLI 命令配置测试环境。用无痕窗口检查两个不同根域首次登录和第二次免密访问，再验证被排除用户返回 403、公开路径不含身份头、服务令牌撤销后受保护请求返回 401。完整本地复现见[验证流程](verification.md#krun-access)。

| 现象 | 排查和处理 |
| --- | --- |
| 认证域的公钥地址返回 404 或控制台 HTML | 检查认证域的独立路由、Host 和 `access.public_url`。 |
| 启动错误包含 `access.verification_keys[0]` | 第一项不是有效的 RSA 公钥。检查环境变量是否为空，确保每项只包含一把符合长度要求的 PEM 公钥，不要传入私钥或证书。 |
| 强制重新认证后回调返回 HTTP 403 | 检查身份源是否执行了重新登录并返回最新 `auth_time`，同步控制面和身份源时钟后，从业务入口重新登录。 |
| 配置连接 HTTP 403 `ACCESS_PROTOCOL_REQUIRED` | 运行时过旧或代理吞掉协议头。摘流该节点，升级并检查配置流握手。 |
| 修改策略后部分请求仍按旧规则执行 | 检查服务池的配置连接及清单同步。断连副本可能仍按旧策略执行，收紧策略时需摘流或等待重新同步。 |
| 启动提示 `access.enabled is required while protected environments exist` | 数据库中仍有受保护环境。恢复原启用配置和密钥。回退到不支持 Access 的版本前先隔离业务入口，避免将受保护应用暴露为公开应用。 |

验收 `krun access token` 时，分别在首次登录和已有中心会话的浏览器中点「确认授权」。确认页可能由登录回调或登录入口返回，均应保留 `Referrer-Policy: strict-origin`。表单提交到 `/cdn-cgi/access/approve` 后应收到 303，浏览器返回本机 CLI。若为 403 `Invalid origin`，检查网关是否将确认页的策略覆盖为 `no-referrer`，以及是否原样转发了 `Origin`。保留服务端同源校验，不接受 `null` 或缺失的来源。排查时不要记录回调 URL 和一次性码。
