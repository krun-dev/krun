---
title: 评估与迁移已有服务
description: 找出旧服务依赖的进程、网络、存储和触发方式，按业务语义逐项迁移并比较行为。
---

先交付一份基于仓库证据的判断。如果用户只要求评估，不改源文件。需要迁移时，先选一个有代表性的 HTTP 接口，跑通后再处理其余路由。

从 Cloudflare Workers 迁移时，先对照 [Cloudflare 兼容性差异](/docs/guides/cloudflare-compatibility-gaps.html)（[Markdown 原文](/docs/guides/cloudflare-compatibility-gaps.md.txt)）检查对象写入、缓存和分页逻辑。

## 盘点项目

在仓库根目录执行只读检查。以下命令依赖 ripgrep，只输出匹配文件名，排除本地凭据和生成目录。没有匹配时 rg 返回 1。再从命中的文件中定位实际调用点，排除注释、测试替身和未使用的代码。

```sh
rg --files -g 'wrangler.*' -g 'package.json' -g '*lock*' -g 'Dockerfile*' -g '!node_modules' -g '!dist'
rg -l -g '*.{js,jsx,mjs,cjs,ts,tsx}' -g '!node_modules' -g '!dist' \
  'listen\(|createServer\(|node:fs|process\.env|setInterval\(|cron\(|fetch\(|new Map\(|request\.cf'
rg -l -g 'wrangler.*' 'kv_namespaces|d1_databases|durable_objects|queues|crons|hyperdrive|r2_buckets'
```

对每个依赖记录 **文件与行号、依赖的行为、KRUN 对应能力、改动、如何验证**。为每项选择「直接保留」「需要改造」「缺少平台能力」或「需要环境信息」。每项都要给出判断依据。

## 按行为选择改造路径

| 现有行为 | 改造方向 | 验收重点 |
| --- | --- | --- |
| Express 等启动监听端口 | 抽出业务函数，增加模块式 `fetch(request, env)` 入口。保留原有鉴权、请求限制、状态码和响应头 | 已登录、未登录、非法输入、未知路由 |
| 从 `process.env` 读配置 | 区分构建变量与运行时绑定，逐项改用 `env.NAME`，敏感值通过 Secret 提供 | 缺少必需配置时可定位错误，日志不泄露内容 |
| 写入本地上传目录 | 将持久文件放入 R2，授权后根据业务 ID 生成对象键 | 同名覆盖规则、对象不存在、跨用户读取 |
| 用进程内 Map 存会话或计数 | 明确一致性和过期要求。需要事务时评估 PostgreSQL。允许缓存丢失时再考虑 Cache API | 多请求并发、重启、跨实例访问 |
| 依赖定时器、Cron、Queues 或常驻消费者 | 保留独立调度或消费服务。仅在已有可信调用方、鉴权和幂等方案时抽出 HTTP 入口 | 重试、重复投递、处理顺序与失败恢复 |
| 使用 D1、Workers KV、Durable Objects | 记录依赖的 SQL 方言、TTL、顺序或单实例语义。按业务需要重新设计，不能只改 binding 名称 | 列出仍无法满足的语义和影响范围 |
| 访问外部 HTTP 服务 | 核对目标运行池的出网权限。同组织的目标 Worker 可以评估服务绑定 | 从目标环境实测超时、失败和鉴权，不以开发机可达为准 |

## 校验构建和迁移结果

1. 确认构建根目录内有入口和依赖声明。建议提交与包管理器匹配的唯一锁文件。没有锁文件时平台会尝试非锁定安装，依赖版本可能随时间变化。monorepo 引用了目录外的包时，先在现有构建流程里生成自包含产物，再选上传目录。不要把含凭据的整个仓库打包。
2. 逐项核对 [Wrangler 配置支持范围](/docs/guides/wrangler-configuration.md.txt)。`nodejs_compat` 可以支持部分 Node API，不能据此假设原有框架或原生依赖可直接运行。对未支持的配置指出替代路径。
3. 用同一组测试数据调用旧入口和新入口。对比 HTTP 状态、关键响应头、JSON 字段和持久化副作用。写请求使用隔离数据，避免对真实业务重复执行。
4. 运行 [本地测试和构建预演](/docs/guides/agent/worker.md.txt)。标明哪些行为已证明等价，哪些需要 [存储联调](/docs/guides/agent/data.md.txt) 或 [发布后验证](/docs/guides/agent/release.md.txt)。
