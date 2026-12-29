---
title: 全栈应用与本地测试
description: 在同一域名提供静态前端和 Worker API，验证请求处理、前端路由和异常响应。
---

本例先实现 `GET /api/health`，再加一个会调用它的首页。只展示固定内容时可直接用[静态网站](/docs/guides/examples-static-site.html)。已有项目沿用原来的入口、包管理器、路由和测试工具。

## 生成最小 HTTP 项目

安装 Node.js 24 和 npm，在空目录创建以下三个文件。请求逻辑测试只使用 Node.js 内置模块，打包和预览使用 Wrangler。

`wrangler.jsonc`

```json
{
  "name": "krun-health-demo",
  "main": "src/index.js",
  "compatibility_date": "2026-09-28"
}
```

`package.json`

```json
{
  "private": true,
  "type": "module",
  "scripts": { "test": "node --test" }
}
```

`src/index.js`

```js
export default {
  async fetch(request) {
    const { pathname } = new URL(request.url);
    if (pathname !== "/api/health") {
      return Response.json({ error: "not_found" }, { status: 404 });
    }
    if (request.method !== "GET") {
      return new Response(null, { status: 405, headers: { Allow: "GET" } });
    }
    return Response.json({ ok: true });
  },
};
```

## 补上可执行的验收测试

创建 `test/health.test.js`。直接调用入口，不启动服务器，也不需要登录 KRUN。

```js
import test from "node:test";
import assert from "node:assert/strict";
import worker from "../src/index.js";

const call = (path, method = "GET") =>
  worker.fetch(new Request("https://worker.test" + path, { method }), {});

test("health returns JSON even with a query string", async () => {
  const response = await call("/api/health?probe=1");
  assert.equal(response.status, 200);
  assert.match(response.headers.get("content-type"), /application\/json/);
  assert.deepEqual(await response.json(), { ok: true });
});

test("wrong method advertises GET", async () => {
  const response = await call("/api/health", "POST");
  assert.equal(response.status, 405);
  assert.equal(response.headers.get("allow"), "GET");
});

test("unknown API path returns 404", async () => {
  assert.equal((await call("/api/missing")).status, 404);
});
```

在项目目录执行以下命令。已有锁文件时使用项目原有的包管理器。新建 npm 项目可生成并提交 `package-lock.json`，将 `.worker-build/` 加入忽略列表。

```sh
npm install --package-lock-only
npm test
npx --yes wrangler@4.173.1 deploy --dry-run --outdir .worker-build
```

预期三个测试全部通过，打包目录中有 Worker 入口。若用了 TypeScript，再运行项目的类型检查。Node 测试只覆盖请求逻辑，打包预演不验证线上绑定、网络和权限。发布前将示例名称替换为已确认的目标名称。

## 加上静态页面

新建 `public/index.html`。页面和 API 使用同一域名，浏览器用相对路径访问接口。顶栏占位放在应用根节点外，详见[站点顶栏](/docs/guides/site-bar.html)。

```html
<!doctype html>
<html lang="zh-CN">
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>服务状态</title>
<body>
  <div data-krun-site-bar hidden></div>
  <main><h1>服务状态</h1><p role="status">检查中…</p></main>
  <script type="module">
    const message = document.querySelector('[role="status"]');
    try {
      const response = await fetch("/api/health", { cache: "no-store" });
      if (!response.ok || (await response.json()).ok !== true) throw new Error();
      message.textContent = "服务正常";
    } catch {
      message.textContent = "服务暂时不可用";
    }
  </script>
</body>
</html>
```

将下面的 `assets` 合并到已有 `wrangler.jsonc` 顶层，保留 `main`。例子演示单页应用的前端路由。只需要首页时可以去掉 `not_found_handling`。

```json
{
  "assets": {
    "directory": "./public",
    "run_worker_first": ["/api/*"],
    "not_found_handling": "single-page-application"
  }
}
```

## 验证页面和接口

在项目目录重新打包并启动本地预览。

```sh
npx --yes wrangler@4.173.1 deploy --dry-run --outdir .worker-build
npx --yes wrangler@4.173.1 dev --local --port 8787
```

打开 `http://127.0.0.1:8787/`，预期看到「服务正常」。另开终端，使用 curl 验证以下请求。

```sh
curl -i http://127.0.0.1:8787/api/health
curl -i http://127.0.0.1:8787/api/missing
curl -i -X POST http://127.0.0.1:8787/api/health
curl -i -H 'Sec-Fetch-Mode: navigate' http://127.0.0.1:8787/dashboard
```

依次应得到 HTTP 200 和 `{"ok":true}`、404、405 和 `Allow: GET`、200 和首页 HTML。本例配置了 `run_worker_first` 路径数组，未命中 `/api/*` 的不存在路径都会回退到首页 HTML；若未配置 `run_worker_first`，则只有带 `Sec-Fetch-Mode: navigate` 的导航请求会触发回退。若 API 返回 200 和 HTML，检查 `run_worker_first` 的路径。页面一直显示「服务暂时不可用」时，先检查接口状态和响应类型。Wrangler 本地预览不包含 KRUN 平台顶栏和真实的访问策略。

可按需求读取 [Hono 示例](/docs/guides/examples-hono.md.txt) 和 [Wrangler 配置字段](/docs/guides/wrangler-configuration.md.txt)。
