---
title: KRUN 站点顶栏
description: 用控制台或 CLI 管理 Worker 的品牌标识（自动悬浮胶囊与模板全宽顶栏），了解访客关闭、自动淡出和兼容条件。
---

开启后，KRUN 会按站点接入方式自动选择合适形态展示品牌标识，访客可点击「我也想建站」打开建站指南。**新旧 Worker 默认开启，普通站点无需修改源码或加载 SDK：**

- **未预留占位符的站点（自动注入）**：在页面右下角展示**轻量悬浮胶囊**，挂载在 `<html>` 末尾的独立 Closed Shadow DOM + Popover Top Layer 中，**不修改 `<body>` 结构、不改变页面高度（0 布局偏移）**。自动按「右下 → 左下 → 底部居中」避让交互元素与角落浮动组件，三处均冲突时自动退让。
- **预留了占位符的站点（模板接入）**：在页面预留的 `<div data-krun-site-bar hidden></div>` 中展示 **40px 黑色全宽顶栏**，与页面自身布局融为一体。

开启只表示允许展示，遇到受保护或不适合注入的页面会自动原样透传。

## 访客怎样关闭

点击右侧的 **×（标记 3）** 立即关闭。浏览器在当前主机保存关闭 Cookie（HTTPS 下为 `__Host-krun-site-bar=1`，非 HTTPS 内网域名为 `krun-site-bar=1`），有效期间再次打开本站的任何路径都不再展示。即使开发者重新开启，也会保留访客的选择。

![分享会页面的黑色顶栏及关闭按钮](/docs/screenshots/site-bar/preview.png)

- Cookie 使用 `Path=/` 和 `SameSite=Lax`（HTTPS 下附带 `Secure`），不设置 `Domain`。不同子域名互不影响，同一主机不同端口共用。最长保存 400 天，浏览器可以提前清除或拒绝保存。清除此 Cookie 可恢复显示。
- **轻量悬浮胶囊（自动注入）**：不点击时默认 **30 秒**后平滑淡出（页面不发生任何位移），不记录关闭选择；鼠标悬停、键盘聚焦或切到后台标签页时自动暂停倒计时。刷新或重新进入页面可再次展示。
- **全宽顶栏（模板预留）**：仅在访客手动点击 `×` 时关闭，不做定时自动收起，避免页面顶部高度突然变化导致误触。

## 开发者怎样停用

在控制台打开 **Workers → 目标 Worker → 路由与域名（标记 1）**，取消勾选 **显示 KRUN 站点顶栏（标记 2）**。需要 `worker.update` 权限。配置同步后刷新页面即可，适用于这个 Worker 的生产、预览和自定义域名。无需重新发布业务代码。手写在页面里的旧顶栏不受此开关控制。

![Worker 路由与域名设置和站点顶栏开关](/docs/screenshots/site-bar/settings.png)

已登录 CLI 或配置 `KRUN_ENDPOINT` 和 `KRUN_TOKEN` 后，设置组织、工作空间和 Worker 参数，按需选择一条命令执行。

```sh
# 查看当前状态、自动收起秒数和配置版本
krun workers site-bar get --org "$ORG" --workspace "$WORKSPACE" --worker "$WORKER"

# 对所有访客关闭
krun workers site-bar disable --org "$ORG" --workspace "$WORKSPACE" --worker "$WORKER"

# 恢复自动展示
krun workers site-bar enable --org "$ORG" --workspace "$WORKSPACE" --worker "$WORKER"
```

写入时可通过 `--revision N` 指定上次查询返回的 `revision`。发生冲突时先重新读取并确认其他人的改动。

## 建站提示词

```text prompt title="新建普通网页"
请在 KRUN 上创建一个普通网站。先阅读 {{KRUN_ORIGIN}}/docs/guides/site-bar.md.txt 。
默认使用平台提供的黑色顶栏。在公共布局的 body 开头、应用根节点外预留一次 <div data-krun-site-bar hidden></div>，不要手写第二条顶栏，也不要引入额外脚本。
如果我明确要求关闭，请使用 Worker 开关。保留访客关闭选择。验证手机和桌面下的导航、表单、关闭和自动收起，确保收起后没有空白。
我的需求：
```

```text prompt title="检查已有网站"
请按 {{KRUN_ORIGIN}}/docs/guides/site-bar.md.txt 检查当前 Worker 的顶栏配置，不要覆盖已关闭的设置。
先测试平台能否自动展示，无需改代码就保留原样。若已有手写顶栏，检查它的业务链接，迁移时只保留一条。
如果是全屏或带固定导航的页面，先检查布局能否安全留出位置。无法兼容时说明原因，不放宽 CSP，不改业务脚本。
```

## 可选布局模板

普通页面无需占位。需要精确控制位置时，在公共布局中放一个空元素，放在框架管理的节点之外。运行时只在显示期间移除 `hidden`。

```html
<body>
  <div data-krun-site-bar hidden></div>
  <main id="app"></main>
</body>
```

如果整个页面只有顶栏和主内容区，可以让主体占用剩余高度，关闭后自动恢复。

```css
body { margin: 0; display: flex; flex-direction: column; height: 100dvh; }
[data-krun-site-bar] { flex: none; }
main { flex: 1; min-height: 0; overflow: auto; }
```

在开源仓库根目录运行以下命令，可用本地 workerd 预览一张没有占位元素的普通网页。打开终端输出的地址，点击 × 后刷新，再用无痕窗口验证自动收起。

```sh
npm ci --prefix workers/runtime
node examples/site-bar/preview.mjs
```

## 为什么某些页面没有显示

- 仅处理浏览器顶层 GET 导航，要求状态为 200、UTF-8 HTML、已知 `Content-Length` 且不超过 25 MiB，包含完整的 `</body>` 结束标签（全程走 `workerd` 原生流式 `HTMLRewriter`，零整页缓冲，支持大体积单文件原型与静态资产；未声明 `Content-Length` 的未知长度流式响应会原样透传，避免超限内容被改写）。浏览器未发送所需导航请求头时也会跳过。
- API 请求、iframe、下载、范围请求、压缩内容、显式 `transfer-encoding` 流、限制内联脚本的 CSP（`script-src-elem`/`script-src`/`default-src` 不允许 `'unsafe-inline'` 或含 nonce/hash）、`no-transform`、`immutable` 或带完整性签名的页面会跳过。仅含 `frame-ancestors` 等无关指令的 CSP 不会被误杀。检测到旧版 KRUN 顶栏时也会跳过。
- 自动注入模式下，全屏状态或右下、左下、底部居中三处同时存在交互元素/角落浮窗时会自动退让跳过（忽略 `pointer-events: none` 与全屏 `fixed` 背景层）。强制刷新前，请先检查站点开关、Cookie 和浏览器缓存。不要为了显示品牌标识而降低安全策略。

组件使用独立的 Closed Shadow DOM，不修改原有 JS 文件，自动注入模式也不触碰 `<body>` 子节点与页面高度。运行时会向 HTML 末尾插入一段自清理脚本；实际发生注入时，原页未声明 `no-store` 的响应会设为 `Cache-Control: private, no-cache` 与 `Vary: Cookie`（保留 bfcache 并阻止共享缓存污染），原页已声明 `no-store` 的响应保持 `private, no-store`。依赖原始响应字节完整性校验的站点，请关闭此开关。

## 平台管理员配置

进入 **管理员后台 → 平台设置 → 系统配置**。遇到异常时，取消勾选标记 **1** 的「全局允许显示 KRUN 站点顶栏」。开关独立保存，作用于所有 Worker。重新开启会保留各 Worker 的偏好，访客的关闭记录仍然有效。

![管理员后台的顶栏总开关、建站地址和展示时长](/docs/screenshots/site-bar/admin.png)

在「我也想建站」跳转地址中填写公开的 HTTPS 指南地址，不要包含账号、密码或令牌。填写自动收起时间后点击「保存顶栏设置」。清空字段并保存即可恢复部署默认值。修改需要 `system.configure` 权限。

平台只写一份全局设置，运行时通过已有的配置连接接收变更。不会逐个修改 Worker、重新发布业务或重启运行时。同步存在延迟，已加载的页面继续按原计时收起，断线实例需要等待同步。只有修改单个 Worker 的设置才更新对应站点的路由。

### 部署默认值

在服务配置的 `workers` 下设置默认时长和链接。正整数范围为 1 到 86400 秒，省略或填 0 时使用 30 秒。建站入口默认是平台 `public_url` 下的 `/docs/`，可指定其他 HTTPS 指南地址。

```yaml
workers:
  site_bar_auto_hide_seconds: 30
  # site_bar_guide_url: https://docs.example.com/getting-started
```
