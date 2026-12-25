---
title: Krun Access 访客访问控制
description: 按 Worker 环境配置 SSO、成员和组规则，读取访客身份，使用本地代理、个人凭据与 CI 服务令牌。
---

一个 Worker 的生产环境可以只允许财务组查看，预览环境可以单独允许研发组。每个环境的策略覆盖该环境的访问域名。跨根域访问时，认证中心可以复用登录，目标域仍会检查自己的策略并写入仅限当前主机的 Cookie。业务无需注册 SSO 回调。

## 先选登录方式

| 目的 | 使用方式 | 能验证什么 |
| --- | --- | --- |
| 管理 Worker 和策略 | 控制台登录、`krun login` 或工作空间 Key | 管理权限 |
| 本地开发模拟访客 | `krun access dev` | 本机模拟登录、匿名和拒绝路径，不能代替线上 SSO 与组规则 |
| 打开受保护页面 | 在浏览器打开业务域的 HTTPS 地址 | 当前访客的登录、访问权限和页面内容 |
| 从终端以本人身份请求页面 | `krun access token`，在浏览器点「确认授权」 | 当前账号对该业务主机的访问权限 |
| CI 验证部署 | 服务令牌 | 机器访问和页面资源，不能代替个人会话读取资料 |

## 在控制台指定成员

平台管理员需启用 Access，负责人需要目标环境的 `worker.access.read` 和 `worker.access.manage` 权限。控制台成员身份不会自动授予业务访问权。

1. 进入 **Workers**，打开目标 Worker，选择生产或预览环境，再点 **访问控制** ①。确认页首环境、受影响域名和策略版本。
2. 选择访问模式 ②。**公开** 允许所有请求。**登录可访问** 允许通过所选身份源登录且未被排除的访客。**指定规则** 还要求命中允许列表。
3. 选择身份源。在 **允许规则** ③ 点 **添加规则**，选择账号、稳定标识、组、邮箱或邮箱域名，填写对应值。可用类型由管理员配置。图中账号 `alice` 或组 `infra` 命中一条即可。允许列表为空时，指定规则模式会拒绝所有访客。若身份源启用 `path_prefix` 组匹配，`/研发中心` 也包含 `/研发中心/平台部`，请核对授权范围。
4. 在 **排除规则** ④ 加入账号 `guest`，即使该用户在 `infra` 组也会被拒绝。需避免账号回收影响时，优先使用稳定标识（`subject`，值取 Krun 颁发的 `sub`）。邮箱和邮箱域名要求已验证的邮箱，域名只填完整域名，例如 `example.org`。
5. **放行路径** 默认留空。每行可以填写精确路径（如 `/healthz`）或以 `/*` 结尾的路径（如 `/webhook/*`）。`/webhook/*` 不覆盖 `/webhook`，如需同时放行请分两行填写。这些规则对当前环境的所有域名生效。放行路径无需登录，也没有身份头，业务必须自行验证回调签名。平台保留 `/cdn-cgi/access/`。
6. 点 **保存访问策略** ⑤。看到 **操作成功** 后，核对页首版本和已保存的规则。环境发布后，按下方「验证与排错」步骤检查实际访问结果。
7. 给 CI 调用时，在 **服务令牌** ⑥ 填写名称和有效期，点 **创建服务令牌**。立即把密钥写入密钥管理工具。关闭弹窗后只能撤销并重新创建。服务令牌独立于访客规则，持有者可直接访问此环境。创建或撤销服务令牌不会改变策略版本，也不会让已登录的访客重新认证。

[![① 访问控制入口，② 访问模式，③ 允许规则，④ 排除规则，⑤ 保存策略，⑥ 服务令牌](/docs/screenshots/workers-access/policy.png)](/docs/screenshots/workers-access/policy.png)

**保存策略会使旧个人凭据失效。** 控制台保存和 `krun access set` 都会递增策略版本。新策略生效后，浏览器需重新取得该环境的会话，已有中心登录通常可复用。CLI 用户需重新执行 `krun access token`。即使改回原来的策略，旧凭据也不会恢复。保存策略不会撤销服务令牌。

**刷新访问凭据** 会让访客重新检查权限，已有的中心登录仍可复用。**强制重新认证** 会要求该环境的访客回身份源重新登录。两项操作都仅针对当前环境。

## 只放行某些路径

如果公司 SSO 保护整个站点，支付回调和存活探针仍可独立放行。在 **放行路径** 输入以下两行并保存。

```text title="放行路径"
/healthz
/webhook/*
```

这会对所有 HTTP 方法开放上述路径。携带有效登录 Cookie 的请求命中这些路径时也按匿名处理。平台移除保留身份头和 Access Cookie，业务仍能读取自己的签名头。不要将仅限内网的管理接口加入列表。

从 Cloudflare Access 迁移时，请逐个核对域名。[Cloudflare 公开路径](https://developers.cloudflare.com/cloudflare-one/access-controls/applications/http-apps/self-hosted-public-app/#make-specific-paths-public) 在某个目标域名下配置，使用 [cf CLI](https://developers.cloudflare.com/cloudflare-one/access-controls/cli-commands/) 的 `cf zero-trust access applications` 命令组管理。Krun 使用下文的 `krun access set`，不接受 Cloudflare 应用 JSON 或官方 CLI 写入。如果同一环境的两个域名需要不同的公开路径，请先拆分环境。Krun 不支持段内通配或全站 `/*`。

## 在业务代码中使用身份

仅需登录保护时，在 **开发者集成** 中选 **仅门禁**，无需修改代码。默认的 **身份请求头** 适用于所有外部请求都经过 Krun 入口的 Worker。入口会清除客户端传入的保留身份头。额外字段需要勾选并保存。

服务令牌不代表个人访客，通过门禁后**不会**注入 `X-Krun-Access-Sub`、`X-Krun-Access-User-Id` 或邮箱头（与 Cloudflare Access 规范一致）。需要个人身份的写接口（例如投票、个人提交）检查 `X-Krun-Access-Sub` 非空即可拦截服务令牌；若需在后端识别机器客户端，请启用「身份请求头和签名 JWT」并读取断言中的 `common_name`。

```js
export default {
  async fetch(request) {
    const sub = request.headers.get("X-Krun-Access-Sub");
    if (!sub) return new Response("Unauthorized", { status: 401 });
    return Response.json({
      sub,
      userId: request.headers.get("X-Krun-Access-User-Id"),
      email: request.headers.get("Cf-Access-Authenticated-User-Email"),
    });
  },
};
```

### 静态页面展示当前登录人

原生 HTML 页面可以直接请求同源的 `GET /cdn-cgi/access/get-identity`，无需自建登录接口或数据库。选择「登录可访问」和「身份请求头」，按需勾选字段。只配置「仅门禁」时，身份接口返回 403。

- 个人会话始终提供 `sub`。可选的 `identity_fields` 只有 `user_id`、`email`、`groups`。添加 `name` 会返回 HTTP 422 `ACCESS_POLICY_INVALID`（`Invalid identity fields`）。
- 账号取决于身份源映射。即使勾选了邮箱，身份源返回 `email_verified=false` 时，身份接口和身份请求头也会省略邮箱。可优先显示 `user_id`，缺失时显示 `sub`。组的含义由平台映射决定。页面应能处理缺失字段，避免把组名直接当作部门。
- 在[静态页面](/docs/guides/examples-static-site.html)的 `index.html` 中加入 `<p id="account"></p><script src="/account.js" defer></script>`，把下面的内容保存为同目录的 `account.js`。每次显示页面时读取当前会话，离开页面时清空资料。

```js
const account = document.querySelector("#account");
window.addEventListener("pagehide", () => { account.textContent = ""; });
window.addEventListener("pageshow", async () => {
  account.textContent = "正在读取账号…";
  try {
    const response = await fetch("/cdn-cgi/access/get-identity", { cache: "no-store" });
    if (response.status === 401) {
      account.textContent = "登录已过期，请刷新页面重新登录。";
      return;
    }
    if (!response.ok) throw new Error();
    const me = await response.json();
    account.textContent = me.user_id || me.email || me.sub;
  } catch {
    account.textContent = "读取失败，请检查访问权限和身份字段设置。";
  }
});
```

### 后端验签

内部服务绑定默认不会传递原访客身份。需要独立验签的后端可选 **身份请求头和签名 JWT**。在 **验签配置** 里复制 `ACCESS_ISSUER`、`ACCESS_AUD` 和 `ACCESS_JWKS_URL` 到后端配置，确保后端网络能访问公钥地址。对 `Cf-Access-Jwt-Assertion` 验证 RS256 签名、`typ=krun-access-assertion+jwt`、签发者、受众及有效期；个人接口要求 `sub` 非空，服务令牌断言的 `type` 同样为 `app`、`sub` 为空字符串 `""`，可通过 `common_name` 识别客户端。任一配置缺失都应拒绝请求。业务断言不能用作入口凭据。

## 本地调试

安装 [krun CLI](/docs/guides/krun-cli.html)。无需登录控制台即可在本机模拟访客。已有服务监听 8787 端口时运行以下命令，然后浏览器打开终端打印的代理地址，默认是 `http://127.0.0.1:8788`。直接访问应用原端口会跳过模拟。

```sh
krun access dev --target http://127.0.0.1:8787 --user alice --email alice@example.org --groups 'infra,engineering'
```

需要验签时停止上一个代理。项目已安装 Node.js 和 npm 依赖，且 `npm run dev` 监听 5173 端口时，运行以下命令。若端口不同请修改 `--target`。

```sh
krun access dev --delivery signed_jwt --target http://127.0.0.1:5173 --user alice -- npm run dev
```

托管启动时，代理会给子进程设置 `PORT`。只有 `signed_jwt` 模式会生成临时签名密钥、在终端显示验签参数和 JWKS 地址，并向子进程设置 `ACCESS_ISSUER`、`ACCESS_AUD` 和 `ACCESS_JWKS_URL`。开发身份仅用于本机，不要在生产配置中信任该签发者。默认模式为 `headers`，可改成 `--delivery none`，或单独使用 `--anonymous`、`--denied` 验证 401、403 页面。代理支持 SSE 和 WebSocket。真实 SSO、组声明和跨域登录需要在已发布的测试环境验证。

## 用 CLI 管理策略

首次部署时，按[首次发布前确认网络和访问方式](/docs/guides/agent/cli-quickstart.html#首次发布前确认网络和访问方式)先初始化网络。用 `krun config get endpoint` 核对控制台，使用命名配置时沿用同一个 `--profile`。执行 `krun access --help` 出现 `unknown command "access"` 时，按**目标控制台**的[安装说明](/docs/guides/krun-cli.html#安装)更新 CLI，再确认平台已开启 Access。

以下示例使用 Bash、krun、jq 和 curl。在同一个终端运行，关闭命令追踪。将 `CONSOLE_ORIGIN` 替换为控制台 HTTPS 地址。登录后用 `krun workspace list` 选择同一条记录中的 `organization_id` 和 `workspace_id`，再从 Worker 列表取得 `WORKER_ID`。以下示例限定生产环境，可将 `production` 换成实际预览环境名。

```bash
set -eu
set +x
umask 077
export KRUN_ENDPOINT='CONSOLE_ORIGIN'
krun login
krun workspace list
ORG_ID='ORG_ID'
WORKSPACE_ID='WORKSPACE_ID'
krun workers list --org "$ORG_ID" --workspace "$WORKSPACE_ID"
WORKER_ID='WORKER_ID'
target=(--org "$ORG_ID" --workspace "$WORKSPACE_ID" --worker "$WORKER_ID" --env production)
workdir="$(mktemp -d)"
krun access get "${target[@]}" > "$workdir/current.json"
jq '{enabled,can_manage,available_providers,available_rule_types,domains,policy_version}' "$workdir/current.json"
```

### 新站点允许登录后访问

以下示例仅用于刚创建、仍为公开模式的新环境。把 `PROVIDER_ID` 设为上一步 `available_providers` 中确认的身份源 ID。示例仅开放账号字段，没有匿名放行路径。已有策略请保留原有允许和排除规则，避免扩大访问范围。提交 `krun access set` 时，`policy_version` 必须传入 `krun access get` 返回的**当前版本号**（不要自行加 1），保存成功后由服务端自动递增。

```bash
: "${PROVIDER_ID:?请选择身份源 ID}"
jq -e --arg id "$PROVIDER_ID" '
  select(.enabled and .can_manage and .mode == "public" and
         (.available_providers | index($id) != null)) |
  . + {mode:"authenticated", providers:[$id], identity_delivery:"headers",
       identity_fields:["user_id"], bypass_paths:[]}
' "$workdir/current.json" > "$workdir/policy.json"
krun access set "${target[@]}" --file "$workdir/policy.json"
krun access get "${target[@]}" |
  jq -e --arg id "$PROVIDER_ID" '.mode == "authenticated" and .providers == [$id] and
    .identity_fields == ["user_id"] and .bypass_paths == []'
```

### 无人值守管理

需要自动化管理策略时，由有权委派的工作空间管理员创建下列工作空间 Key。选择器只包含指定 Worker 的生产环境。仅查询策略时删除 `worker.access.manage`。不要使用 `*`，工作空间 Key 必须明确列出操作。Key 只用于管理 API，调用业务请使用服务令牌。

```bash
cat > "$workdir/access-key.yaml" <<EOFKEY
name: access-manager
expires_in: 3600
policy:
  schema_version: 1
  statements:
    - effect: allow
      actions: [worker.access.read, worker.access.manage]
      resource: {kind: worker, ids: ["$WORKER_ID"]}
      conditions: {environments: [production]}
EOFKEY
krun workspace-keys create --org "$ORG_ID" --workspace "$WORKSPACE_ID" --file "$workdir/access-key.yaml" |
  jq -er '.key' > "$workdir/management-key"
```

将该文件中的值放入 CI 的受保护环境变量 `KRUN_TOKEN`，并设置 `KRUN_ENDPOINT`。CI 无需运行 `krun login`。目标参数与上面一致。以下命令从当前策略复制并修改规则，使用实际版本号保存。请将 `company-sso`、`alice`、`infra`、`guest` 替换为实际的身份源 ID、账号和组，确保管理员已开放 `user` 和 `group`。示例会替换原规则及放行路径。

```bash
krun access get "${target[@]}" > "$workdir/current.json"
jq -e '.enabled and .can_manage' "$workdir/current.json"
jq '. + {
  mode:"restricted", providers:["company-sso"], session_duration:"24h",
  allow:[{type:"user",provider:"company-sso",value:"alice"},
         {type:"group",provider:"company-sso",value:"infra"}],
  exclude:[{type:"user",provider:"company-sso",value:"guest"}],
  bypass_paths:[], identity_delivery:"headers", identity_fields:["user_id","groups"]
}' "$workdir/current.json" > "$workdir/policy.json"
krun access set "${target[@]}" --file "$workdir/policy.json"
krun access get "${target[@]}" | jq '{mode,providers,allow,exclude,policy_version}'
```

如果只需追加公开路径，使用下列命令保留当前策略中的其他字段和已有放行路径。先核实列出的每个域名都应公开这两个路径。

```bash
krun access get "${target[@]}" > "$workdir/current.json"
jq -e '.enabled and .can_manage and .mode != "public"' "$workdir/current.json"
jq '.domains' "$workdir/current.json"
jq '.bypass_paths = ((.bypass_paths + ["/healthz", "/webhook/*"]) | unique)' \
  "$workdir/current.json" > "$workdir/policy.json"
krun access set "${target[@]}" --file "$workdir/policy.json"
krun access get "${target[@]}" | jq '{bypass_paths,policy_version}'
```

按需选择下列一项，执行后会影响整个目标环境的访客。

```bash
krun access revoke "${target[@]}"
```

```bash
krun access revoke "${target[@]}" --reauthenticate
```

## 用个人身份或服务令牌访问

将 `APP_ORIGIN` 替换为受保护的业务域 HTTPS 地址，不带路径。个人调用在运行 CLI 的同一台机器上打开浏览器，核对目标域后批准。CLI 在本机回环地址接收一次性码，换取只对该业务主机有效的入口凭据，调用时通过 `cf-access-token` 请求头（或 `CF_Authorization` Cookie）传递，不能使用 `Authorization: Bearer`。需要手动打开链接时加 `--browser=false`（登录链接会输出到 `stderr`）；无浏览器或无法回调本机的无头/自动化环境请改用下方的服务令牌。

```bash
APP_ORIGIN='APP_ORIGIN'
personal="$(krun access token --url "$APP_ORIGIN")"
printf 'cf-access-token: %s\n' "$personal" | curl -fsS --header @- "$APP_ORIGIN/"
unset personal
```

CI 调用业务时，先用上文的管理凭据在受控环境创建服务令牌。将一次性返回的 `client_id` 和 `client_secret` 存入 CI 密钥管理工具。创建或撤销服务令牌通过异步配置流下发到运行实例（通常需 1–2 秒），刚创建后立即请求可能短暂返回 401，自动化验收建议先对只读页面做有限重试。以下示例在本地创建、使用并立即撤销测试令牌。不要把密钥放进命令参数、构建日志或仓库。

```bash
krun access service-tokens create "${target[@]}" --name deploy-ci --ttl 24h > "$workdir/service.json"
krun access service-tokens list "${target[@]}"
client_id="$(jq -er '.client_id' "$workdir/service.json")"
client_secret="$(jq -er '.client_secret' "$workdir/service.json")"
printf 'CF-Access-Client-Id: %s\nCF-Access-Client-Secret: %s\n' "$client_id" "$client_secret" |
  curl -fsS --retry 5 --retry-delay 1 --retry-all-errors --header @- "$APP_ORIGIN/"
krun access service-tokens revoke "${target[@]}" --client-id "$client_id"
unset client_secret
rm -f "$workdir/service.json" "$workdir/management-key"
```

## 验证与排错

对使用「身份请求头」且根路径受保护的站点，先执行以下匿名检查。把 `APP_ORIGIN` 设为业务域 HTTPS 地址，不含路径或末尾斜杠。命令不跟随跳转，不输出登录参数。

```bash
: "${APP_ORIGIN:?缺少业务域 HTTPS 地址}"
curl -sS -o /dev/null -w '页面 %{http_code}\n' -H 'Accept: text/html' "$APP_ORIGIN/"
curl -sS -o /dev/null -w '身份 %{http_code}\n' "$APP_ORIGIN/cdn-cgi/access/get-identity"
```

预期为页面 302、身份 401。普通 curl 请求没有 `Accept: text/html` 时，访问页面也可能收到 401。然后在浏览器打开业务地址，登录后应看到自己的资料。换一个独立浏览器会话登录另一个获准账号，确认显示随账号改变。服务令牌请求页面得到 200 只能验证机器访问，拿它请求身份接口会得到 403。

| 现象 | 原因和处理 |
| --- | --- |
| `krun access token` 点「确认授权」后，`POST /cdn-cgi/access/approve` 返回 403 `Invalid origin` | 认证中心未收到匹配的请求来源。核对确认页响应头 `Referrer-Policy: strict-origin` 和提交请求的 `Origin` 是否与认证域一致。若为 `null`，请管理员检查控制面版本和网关是否覆盖响应头。修复后重新发起 CLI 授权。普通访客可直接打开业务域。 |
| 版本已生效，业务域 HTTPS 返回 404 | 按[网关和路由排查步骤](/docs/guides/agent/troubleshooting.html#已发布但-https-返回-404)核对域名和目标环境。 |
| `enabled: false` 或 HTTP 503 `ACCESS_DISABLED` | 平台未开启 Access。请平台管理员检查主配置中的 `access.enabled` 和身份源。 |
| HTTP 400 `INVALID_REQUEST`（`krun access set` 回提 `get` 结果时） | 旧版 CLI 未剥离服务端新增的只读字段，或 JSON 包含拼写错误的字段名。先按目标控制台说明升级 `krun` CLI；暂不升级时，可先用 `jq '{mode,providers,allow,exclude,session_duration,bypass_paths,identity_delivery,identity_fields,policy_version}'` 仅保留可写字段提交，保存成功后重新获取 `policy_version`。 |
| HTTP 409 `ACCESS_ENVIRONMENT_NOT_READY` | 尚未初始化网络。用 `krun workers network list --org "$ORG_ID" --workspace "$WORKSPACE_ID"` 查询方案，将 `PROFILE_ID` 换成所选 ID 后执行 `krun workers network set --org "$ORG_ID" --workspace "$WORKSPACE_ID" --worker "$WORKER_ID" --network-profile PROFILE_ID`。 |
| HTTP 409 `ACCESS_VERSION_CONFLICT` | `policy_version` 与服务端当前版本不一致（可能自行加了 1 或存在并发写入）。用 `krun access get` 重新读取，保留其中的当前 `policy_version` 合并修改后再提交。 |
| HTTP 409 `ACCESS_SHARED_HOST` | 同一主机有其他来源或没有启用根路径前缀。先在「路由与域名」分配独立主机并启用前缀 `/`。 |
| HTTP 409 `ACCESS_TOKEN_LIMIT` | 已有 100 个有效服务令牌。先撤销不用的令牌再创建。 |
| HTTP 422 `ACCESS_POLICY_INVALID` | 核对开放的规则类型、身份源、规则总数和路径格式。 |
| 受保护业务域 HTTP 401 | 个人凭据缺失、传递方式错误、过期或早于当前策略版本。按上文重新执行 `krun access token --url "$APP_ORIGIN"`，并通过 `cf-access-token: <token>` 请求头（或 `CF_Authorization` Cookie）发送，勿用 `Authorization: Bearer`。机器调用请核对服务令牌。 |
| 登录后 HTTP 403 | 当前身份不满足策略。检查身份源、允许与排除规则。若仅身份接口返回 403，检查身份传递方式和凭据类型。 |

策略保存后，用浏览器隐私窗口访问每个受保护域名，确认出现登录流程。再用获准账号和被排除账号分别访问，前者应进入业务，后者应看到 403。验证服务令牌时，用同一组凭据请求同一条受保护路径，撤销前应能访问，撤销后应返回 401。自动化工具可读取[本页 Markdown](/docs/guides/workers-access.md.txt)。
