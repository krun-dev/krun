---
title: 接入 R2 与 PostgreSQL
description: 选择持久化方式，落地 R2 分页与 PostgreSQL 原子更新，验证绑定、并发和重试行为。
---

为应用列一张绑定表。记录代码属性、类型、目标资源、环境和验证状态，避免把凭据写进表里。以下 `FILES` 和 `DB` 都是示例名，替换时要同时修改代码、配置和测试。

| 业务需求 | 绑定 | 先确认 |
| --- | --- | --- |
| 保存文件、按前缀列目录 | `env.FILES` → R2 桶 | 桶已启用，当前主体有对应读写权限 |
| 关系查询、事务、并发计票 | `env.DB` → Hyperdrive → PostgreSQL | 源库域名、TLS、运行池网络、最小权限账号和表结构 |
| 可丢失的请求缓存 | `caches.default` | 允许随时未命中，不能用作锁、会话或持久计数器 |

使用 Wrangler 发布时，确认 `r2_buckets[].bucket_name` 和 `hyperdrive[].id` 指向目标工作空间中已有的资源。只有实际生效的绑定才能从 `env` 读取。

## R2 文件与分页

先验证调用者身份和对象归属，再从已授权的租户标识拼出前缀。不要直接接受客户端指定的其他租户前缀。单次列表最多 64 项。以下函数每次只读一页，将下一页游标交给调用方。

```js
export async function listFiles(env, prefix, cursor) {
  const options = { prefix, limit: 64 };
  if (cursor) options.cursor = cursor;
  const page = await env.FILES.list(options);
  return {
    keys: page.objects.map(({ key }) => key),
    next: page.truncated ? page.cursor : null,
  };
}
```

- 读取时先处理 `get(key)` 返回 `null` 的情况。使用条件请求时，还要区分只有元数据和带有 `body` 的结果。
- 在隔离前缀写入 65 个小对象。第一页应有 64 项和非空游标，第二页应有 1 项且 `next` 为 `null`。合并后去重应有 65 项。再验证空前缀结果和越权读取。
- 批量删除上限为 1000 个键，且不保证原子性。清理测试时只删除此次生成的键，并核对失败项。更多方法见 [R2 接口范围](/docs/guides/component-object-storage.md.txt) 和 [文件应用示例](/docs/guides/examples-r2-workers.md.txt)。

## 用 Wrangler 绑定 PostgreSQL

准备 Node.js 24 和 npm。按[发布指南](/docs/guides/agent/release.md.txt)设置并核实 `CLOUDFLARE_API_BASE_URL`、`CLOUDFLARE_ACCOUNT_ID` 和 `CLOUDFLARE_API_TOKEN`。在项目目录查询已有配置。列出配置需要 `worker.list` 权限。

```sh
: "${CLOUDFLARE_API_BASE_URL:?missing API base URL}"
: "${CLOUDFLARE_ACCOUNT_ID:?missing workspace ID}"
: "${CLOUDFLARE_API_TOKEN:?missing workspace API key}"
npx --yes wrangler@4.173.1 hyperdrive list
```

把下列字段合并到 `wrangler.jsonc`，保留已有的兼容标志和其他绑定。将 `HYPERDRIVE_ID` 替换为目标配置的 32 位 ID。没有配置时先按 [Hyperdrive 指南](/docs/guides/workers-hyperdrive.md.txt)创建。不要把源库密码或连接串写入项目。

```jsonc
{
  "compatibility_flags": ["nodejs_compat"],
  "hyperdrive": [{ "binding": "DB", "id": "HYPERDRIVE_ID" }]
}
```

用 Wrangler 预演并确认输出包含 `DB`，获准后再直接发布。Worker 通过 `env.DB.connectionString` 连接数据库。若改走仓库构建或源码上传，需在目标环境另行配置绑定。若应用返回 HTTP 503 `database_not_bound`，先查实际接收流量的版本是否包含 `DB`，修复后重新发布并验证读写。

## PostgreSQL 并发写入

以分享会投票为例。下面实现「每个账号对同一议题最多投一票」。如果产品规则是整场活动只能选一个议题，唯一约束应改成活动与账号的组合。先确认规则，再设计表。

使用 psql 或数据库管理工具，在隔离测试库执行建表 SQL。线上变更应走项目现有迁移流程。

```sql
CREATE TABLE votes (
  topic_id text NOT NULL,
  voter_id text NOT NULL,
  PRIMARY KEY (topic_id, voter_id)
);
```

在 npm 项目目录执行 `npm install postgres@3.4.8`，在 Wrangler 的 `compatibility_flags` 中加入 `nodejs_compat`。由路由层检查议题是否合法，以及当前用户是否有权投票。`voterId` 取自已验证的身份，不能采信请求体自报的账号。

```js
import postgres from "postgres";

export async function castVote(env, topicId, voterId) {
  const connectionString = env.DB?.connectionString;
  if (!connectionString) {
    return { error: "database_not_bound" };
  }

  const sql = postgres(connectionString, { max: 1, connect_timeout: 5 });
  try {
    const rows = await sql`
      INSERT INTO votes (topic_id, voter_id)
      VALUES (${topicId}, ${voterId})
      ON CONFLICT (topic_id, voter_id) DO NOTHING
      RETURNING topic_id
    `;
    return { recorded: rows.length === 1 };
  } finally {
    await sql.end();
  }
}

// 在路由完成身份、议题和投票权限校验后调用。
export async function voteResponse(env, topicId, voterId) {
  try {
    const result = await castVote(env, topicId, voterId);
    return Response.json(result, { status: result.error ? 503 : 200 });
  } catch {
    return Response.json({ error: "database_unavailable" }, { status: 503 });
  }
}
```

使用参数化查询统计该议题的票数。不要先查票数再加一写回。一次请求内的连接在使用后关闭，Hyperdrive 当前提供 PostgreSQL 连接信息，应用仍需控制并发连接数。

在投票路由中返回 `voteResponse(env, topicId, voterId)`。用同一议题测试，正常请求应返回 HTTP 200，并从数据库核对票数。

1. 同一账号并发提交 10 次，只有一次返回 `recorded: true`，其余为 `false`，总票数为 1。
2. 再用 10 个不同的新账号并发投票，总票数应为 11。重建客户端后再次查询，结果不变。
3. 在测试环境移除 `DB` 绑定，预期 HTTP 503 和 `{"error":"database_not_bound"}`。检查当前版本的 Hyperdrive 绑定名称和配置 ID。
4. 保留绑定并模拟源库不可达，预期 HTTP 503 和 `{"error":"database_unavailable"}`。检查运行池到源库的连通性、TLS 和数据库权限。不要向客户端返回底层异常，也不要在日志中记录连接串。

完整项目见 [PostgreSQL 待办示例](/docs/guides/examples-postgres-todo.html)。发布后按[验收流程](/docs/guides/agent/release.html)核对绑定和业务响应。
