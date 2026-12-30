---
title: Hyperdrive 接入 PostgreSQL 和 MySQL
description: 用 Wrangler 绑定 Hyperdrive 配置并发布到 krun，让 Worker 通过标准驱动访问 PostgreSQL 和 MySQL。
---

Hyperdrive 由 krun 加密保存源库凭据。绑定了数据库的 Worker 获取源库连接串，通过 workerd 按池的出网规则直接连接 PostgreSQL 或 MySQL。请为 Worker 使用最小权限的数据库账号。
公网和内网数据库使用同一套流程。创建配置时须填写源库域名。

| 用途 | 怎么填 |
| --- | --- |
| 在控制台登记源库 | 分别填写域名、端口、库名、用户名和密码 |
| 在 Wrangler 登记源库 | 传 `--connection-string`，也可以逐项传参 |
| 在 Worker 中连接数据库 | 把 `env.DB.connectionString` 交给 `postgres.js` 或 `pg` |

源库连接串含有源库用户名和密码。Wrangler 在创建配置时解析它，再把源库字段提交给 krun。
`env.DB.connectionString` 由平台生成，包含源库地址和凭据。Worker 项目保存绑定名和配置 ID。
PostgreSQL 源库须支持 TLS，并使用与源库域名匹配、由 workerd 信任的 CA 签发的证书。

## 接入 MySQL

在工作空间的「Hyperdrive」点击创建，数据库类型选择 MySQL，核对默认端口 3306。填写域名、库名、用户名和密码并保存。在 Worker 环境草稿绑定为 `DB` 后发布。已创建配置可更新凭据。请为不同类型的源库分别创建配置。

[![框选创建窗口中的 MySQL 类型](/docs/screenshots/workers-cf/mysql.png)](/docs/screenshots/workers-cf/mysql.png)

或用已登录的 krun CLI 创建，`MYSQL_DSN` 为本地安全注入的 `mysql://用户:密码@域名:3306/库名`，特殊字符需 URL 编码。替换组织、工作空间和配置 ID，更新时传入新的连接串。

~~~sh
krun hyperdrive create orders --org ORG_ID --workspace WORKSPACE_ID --connection-string "$MYSQL_DSN"
krun hyperdrive update CONFIG_ID --org ORG_ID --workspace WORKSPACE_ID --connection-string "$MYSQL_DSN"
~~~

按下文步骤绑定配置。使用 `nodejs_compat` 和 `mysql2@3.27.0` 时，请设置 `disableEval: true`。连接按运行池出网规则直达源库，不提供共享连接池或查询缓存。

:::caution[MySQL 传输限制]
在 workerd 1.20261225.1 上，mysql2 3.27.0 启用 TLS 会因 `checkServerIdentity` 尚未实现而失败。需要 TLS 的部署请先验证驱动与证书，勿通过关闭证书校验解决。下例仅用于隔离测试网络，固定服务端公钥用于认证，查询和结果仍是明文。不要用于公网或要求加密传输的数据库。
:::

在隔离测试项目中运行 `npm install mysql2@3.27.0`，将源库管理员提供的可信服务器认证公钥 PEM 配置到 `MYSQL_SERVER_PUBLIC_KEY`。以下代码通过 `DB` 读取连接信息并执行一次测试查询，避免把凭据输出到日志。

~~~js
import mysql from "mysql2/promise";
export default {
  async fetch(request, env) {
    const { host, port, user, password, database } = env.DB;
    const db = await mysql.createConnection({
      host, port, user, password, database, disableEval: true,
      serverPublicKey: env.MYSQL_SERVER_PUBLIC_KEY
    });
    try {
      const [rows] = await db.query("SELECT 1 AS ok");
      return Response.json(rows);
    } finally { await db.end(); }
  }
};
~~~

## 申请临时 PostgreSQL

如果手头没有源库，可以用 `curl` 申请演示库。Neon 是公网源库，目标 Worker 所在的运行池需要允许公网出网。

:::caution[警告 · 临时数据库]
未认领的 Neon 临时库会在 **72 小时**后到期，以接口返回的时间为准。到期后应用将无法连接，
请只存放测试数据。正式使用前请申请正式 PostgreSQL，为正式库新建 Hyperdrive 配置，
更新 Worker 绑定并重新发布。
:::

在 Bash 或 Zsh 中执行下面的命令，需要安装 `curl` 和 `jq`。命令通过
[neon.new 的临时库 API](https://neon.new/) 创建数据库，将直连连接串保存到 `ORIGIN_DSN`，
终端只显示到期时间。

~~~sh
unset ORIGIN_DSN
if NEON_RESPONSE="$(curl -fsS --max-time 30 https://neon.new/api/v1/database \
  -H 'Content-Type: application/json' \
  --data '{"ref":"krun-hyperdrive-demo"}')" &&
  ORIGIN_DSN="$(printf '%s' "$NEON_RESPONSE" | jq -er '.connection_string | strings | select(length > 0)')"; then
  printf '临时数据库到期时间（UTC）%s\n' "$(printf '%s' "$NEON_RESPONSE" | jq -r '.expires_at')"
else
  printf '%s\n' '未能创建临时数据库，请检查上方错误。' >&2
fi
unset NEON_RESPONSE
~~~

连接串含有源库密码，请妥善保存。使用 Wrangler 时，在同一个终端继续执行下文命令。
使用控制台时，将同一连接串中的域名、端口、库名、用户名和密码分别填入对应字段。

Neon 正逐步停用 `neon.new`。如果接口已下线，可在 [Claimable Neon](https://neon.com/claimable-neon)
创建临时 PostgreSQL，复制直连连接串后继续配置。需要建表和发布一个完整应用时，见
[Workers + PG](/docs/guides/examples-postgres-todo.html)。

## 使用 Wrangler

按 [Wrangler 部署指南](/docs/guides/cloudflare-workers.html) 配置 krun 的兼容 API 地址、工作空间 ID 和 API Key。
使用工作空间 Key 时，读取配置需要 `hyperdrive.read`，创建、修改和删除需要 `hyperdrive.manage`。只授予 `worker.list` 或 `worker.create` 的旧 Key 需要更新。若返回 HTTP 403、错误码 `10000`，请检查目标工作空间和这两项权限。

### 绑定已有配置

在项目目录执行以下命令，按名称和源库核对目标配置。没有列举权限时，向管理员获取配置 ID。

~~~sh
: "${CLOUDFLARE_API_BASE_URL:?缺少兼容 API 地址}"
: "${CLOUDFLARE_ACCOUNT_ID:?缺少工作空间 ID}"
: "${CLOUDFLARE_API_TOKEN:?缺少工作空间 API Key}"
npx wrangler@4.173.1 hyperdrive list
~~~

将以下字段合并到 `wrangler.jsonc`。保留已有绑定和兼容标志，把 `HYPERDRIVE_ID` 替换为目标配置的 32 位 ID。代码使用 `env.DB` 时，绑定名必须为 `DB`。

~~~jsonc
{
  "compatibility_flags": ["nodejs_compat"],
  "hyperdrive": [{ "binding": "DB", "id": "HYPERDRIVE_ID" }]
}
~~~

### 没有配置时创建

已有配置可跳过此步。如果已按上文申请临时库，直接复用 `ORIGIN_DSN`。使用已有源库时，将其连接串从安全渠道存入同一个变量。

~~~sh
npx wrangler@4.173.1 hyperdrive create orders-db \
  --connection-string "$ORIGIN_DSN" \
  --binding DB \
  --update-config
~~~

源库连接串接受 `postgres://` 和 `postgresql://`，例如
`postgresql://app:replace-me@orders.example.test:5432/orders`。主机填写域名，端口默认
`5432`。如果密码含有 `@`、`:` 或 `/` 等 URI 保留字符，先对密码做百分号编码，或改用
`--host`、`--port`、`--database`、`--user` 和 `--password` 分字段传入。

Wrangler 可自动更新 JSON 或 JSONC 配置。使用 TOML 时，把 CLI 输出的绑定复制到项目配置。

~~~toml
[[hyperdrive]]
binding = "DB"
id = "<hyperdrive-config-id>"
~~~

配置可以用 `wrangler hyperdrive list`、`get`、`update` 和 `delete` 管理。使用 `update` 轮换密码时，
传 `--password`。请通过 Hyperdrive 配置接口管理源库凭据。连接串仅交付给运行相应版本的 Worker。

### 发布并验证绑定

在项目目录预演打包。用 `pg` 或 `postgres.js` 时确保已加入 `nodejs_compat`。

~~~sh
npx wrangler@4.173.1 deploy --dry-run --outdir .worker-build
~~~

检查输出中的 `env.DB`、配置 ID 和类型 `Hyperdrive Config`。确认工作空间、Worker 名称和发布权限后，再发布并查询流量分配。

~~~sh
: "${CLOUDFLARE_API_BASE_URL:?缺少兼容 API 地址}"
: "${CLOUDFLARE_ACCOUNT_ID:?缺少工作空间 ID}"
: "${CLOUDFLARE_API_TOKEN:?缺少工作空间 API Key}"
npx wrangler@4.173.1 deploy
npx wrangler@4.173.1 deployments status
~~~

核对实际接收流量的版本，再通过业务接口读写测试数据。若应用返回 HTTP 503 `database_not_bound` 或 `env.DB` 未定义，检查该版本的绑定名和配置 ID。Wrangler 直接部署会提交项目中的绑定。仓库构建或源码上传需要在目标环境另行配置并重新发布。排查时不要输出 `connectionString`。

## 使用控制台

1. 进入组织的「数据库 → Hyperdrive」，点击「创建 Hyperdrive 配置」。
2. 填写配置名称、源库域名、端口、库名和登录凭据。
3. 打开目标 Worker，选择环境，在「配置版本 → 管理环境草稿 → Hyperdrive 绑定」选择刚创建的配置。
   填写绑定名 `DB`，保存后发布新版本。
4. 需要更换源库密码时，在 Hyperdrive 列表点击「轮换源库密码」。先在源库修改密码，再更新 Hyperdrive 配置并发布新版本，使 Worker 获取新连接串。

配置属于当前组织。删除配置会停止发放连接串。撤销已发放的凭据和已建连接需要在源库操作。需要更换源库地址、库名或用户名时，
创建一个新配置，更新 Worker 绑定并发布。

## 使用数据库驱动

安装 `postgres@3.4.8`（postgres.js），在 Wrangler 配置的 `compatibility_flags` 中添加
`nodejs_compat`。将绑定的连接串交给驱动。

~~~ts
import postgres from "postgres";

export default {
  async fetch(_request: Request, env: { DB: { connectionString: string } }) {
    const sql = postgres(env.DB.connectionString, { max: 1 });
    try {
      const [row] = await sql`select 1 as value`;
      return Response.json(row);
    } finally {
      await sql.end();
    }
  },
};
~~~

一个客户端会话对应一条源库连接。应用用完连接后应及时关闭。krun 的 Wrangler 兼容范围覆盖配置管理
和 Worker 绑定。Worker 直连源库，查询缓存与平台连接池超出兼容范围。
