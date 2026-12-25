---
title: 快速建站
description: 从一句需求开始，在本机预览网站，再选择发布方式。
---

想做一个活动页、个人主页或团队工具？先让 Agent 做出能打开的页面。只在本机看效果，暂时用不到 KRUN 账号。

## 1. 把需求交给 Agent

点击「复制指令」，把最后一行换成你的需求，发送给可以操作项目目录的编码 Agent。

```text prompt title="做出第一个网页"
请按 KRUN 官方 Agent 开发流程完成下面的需求。
{{KRUN_ORIGIN}}/docs/guides/agent/start.md.txt

先在本地做出可以使用的页面，测试后给我预览地址和验证步骤。暂不发布。
我的需求是做一个手机上也能看的分享会议程页。按时间列出议题、讲师和会议室，支持按讲师筛选，清空筛选后显示全部议题。
```

如果 Agent 无法访问文档站，打开 [Agent 开发流程](/docs/guides/agent/start.html)，点击「复制 Markdown」把正文发给它。想加入登录、投票或修改已有项目，可以直接选用[其他提示词](/docs/guides/agent/prompts.html)。

## 2. 选择实现方式

以分享会为例，先看网页需要处理哪些数据。

| 你想做什么 | 从哪里开始 |
| --- | --- |
| 展示议程，按讲师筛选 | [静态网站](/docs/guides/examples-static-site.html)可以直接在浏览器处理已有数据 |
| 要求登录，显示当前访客 | [登录与身份认证](/docs/guides/agent/identity.html)可以保护静态页面 |
| 让多位访客投票，看到相同的总票数 | [全栈应用](/docs/guides/agent/worker.html)处理请求，[PostgreSQL](/docs/guides/agent/data.html#postgresql-并发写入)保存投票 |
| 给已有服务换部署环境 | 先做[迁移评估](/docs/guides/agent/migrate.html)，找出依赖和需要改造的行为 |

这些网页都可以部署在 KRUN Workers 上。普通网页的黑色 [KRUN 站点顶栏](/docs/guides/site-bar.html)由平台提供。

## 3. 预览和发布

打开 Agent 给出的本地地址。以议程页为例，选一位讲师时只应看到对应议题，清空筛选后条目数应恢复。缩窄窗口，确认时间、讲师和会议室都能读到。

本机的 `localhost` 地址只供本机访问。准备分享时，提供目标控制台、工作空间、站点名称和访问范围，明确要预览还是上线。按[发布与验收](/docs/guides/agent/release.html)检查实际业务地址，再把链接发给访客。
