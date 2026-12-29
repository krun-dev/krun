import { defineConfig } from "astro/config";
import starlight from "@astrojs/starlight";
import pageActions from "starlight-page-actions";
import llmsTxt from "starlight-llms-txt";
import codeBlocks from "./plugins/code-blocks.mjs";
import internalDocs from "./plugins/internal-docs.mjs";

export default defineConfig({
  site: "https://krun.invalid",
  base: "/docs",
  output: "static",
  outDir: "../dist/starlight",
  build: { format: "file", inlineStylesheets: "never" },
  trailingSlash: "never",
  vite: {
    build: { assetsInlineLimit: 0 },
    plugins: [
      {
        // Starlight exposes .md in dev; production also serves a .md.txt alias.
        name: "krun-dev-markdown",
        configureServer(server) {
          server.middlewares.use((req, res, next) => {
            const url = req.url ?? "";
            if (!/\.md(?:\.txt)?(?:\?|$)/.test(url)) return next();
            req.url = url.replace(/\.md\.txt(?=\?|$)/, ".md");
            const setHeader = res.setHeader;
            res.setHeader = function (name, value) {
              if (String(name).toLowerCase() === "content-type" && String(value).startsWith("text/markdown")) {
                value = "text/plain; charset=utf-8";
              }
              return setHeader.call(this, name, value);
            };
            next();
          });
        },
      },
      {
        // Starlight imports Astro virtual modules; keep them inside Vite in this subproject.
        name: "krun-starlight-no-external",
        enforce: "post",
        configEnvironment(name) {
          if (["astro", "ssr", "prerender"].includes(name)) {
            return { resolve: { noExternal: [/^@astrojs\/starlight/] } };
          }
        },
      },
    ],
  },
  integrations: [
    starlight({
      title: "krun 文档",
      pagefind: false,
      defaultLocale: "root",
      locales: { root: { label: "简体中文", lang: "zh-CN" } },
      customCss: ["./src/styles/custom.css"],
      favicon: "/favicon.png",
      tableOfContents: { minHeadingLevel: 2, maxHeadingLevel: 4 },
      expressiveCode: {
        plugins: [codeBlocks],
      },
      components: {
        PageTitle: "./src/components/PageTitle.astro",
        TwoColumnContent: "./src/components/SingleColumnContent.astro",
        SiteTitle: "./src/components/SiteTitle.astro",
        ThemeProvider: "./src/components/ThemeProvider.astro",
        ThemeSelect: "./src/components/ThemeSelect.astro",
        Sidebar: "./src/components/Sidebar.astro",
        Footer: "./src/components/Footer.astro",
      },
      sidebar: [
        { label: "开始使用", items: ["index", "guides/concepts", "guides/organizations", "guides/platform-admin"] },
        {
          label: "网站开发",
          items: [
            "guides/web-development",
            "guides/agent/prompts",
            "guides/agent/start",
            { label: "静态网站", slug: "guides/examples-static-site" },
            { label: "全栈应用与本地测试", slug: "guides/agent/worker" },
            "guides/agent/identity",
            "guides/agent/data",
            "guides/site-bar",
            "guides/agent/migrate",
            "guides/agent/release",
          ],
        },
        {
          label: "组件",
          items: [
            {
              label: "计算 · Workers",
              items: [
                { label: "概览", slug: "guides/component-workers" },
                {
                  label: "项目部署",
                  items: [
                    { label: "概览", slug: "guides/deploy-project" },
                    {
                      label: "Git 仓库",
                      items: [
                        { label: "连接与构建", slug: "guides/git-repositories" },
                        "guides/gitlab-integration",
                        "guides/github-integration",
                      ],
                    },
                    "guides/deploy-local-project",
                    "guides/workers-gradual-deployments",
                  ],
                },
                "guides/workers-runtime-compatibility",
                "guides/cloudflare-compatibility-gaps",
                "guides/workers-access",
                "guides/workers-observability",
              ],
            },
            { label: "存储", items: ["guides/component-object-storage"] },
            { label: "数据库", items: ["guides/workers-hyperdrive"] },
            { label: "网络", items: ["guides/workers-hostnames"] },
          ],
        },
        {
          label: "命令行工具",
          items: [
            {
              label: "Wrangler 使用指南",
              items: [
                { label: "Wrangler 发布与 cf 查询", slug: "guides/cloudflare-workers" },
                { label: "配置兼容范围", slug: "guides/wrangler-configuration" },
              ],
            },
            "guides/krun-cli",
            {
              label: "Agent 与自动化",
              collapsed: true,
              items: [
                "guides/agent/cli-quickstart",
                "guides/agent/resource-model",
                "guides/agent/cli-recipes",
                "guides/agent/troubleshooting",
              ],
            },
          ],
        },
        {
          label: "示例",
          items: [
            "guides/worker-examples",
            "guides/examples-r2-workers",
            "guides/examples-postgres-todo",
            "guides/examples-hono",
            "guides/examples-astro",
          ],
        },
      ],
      head: [
        { tag: "script", attrs: { src: "/docs/docs-enhance.js", defer: true } },
        {
          tag: "link",
          attrs: { rel: "apple-touch-icon", href: "/docs/apple-touch-icon.png" },
        },
      ],
      plugins: [pageActions({ position: "page-title" }), llmsTxt(), internalDocs()],
    }),
  ],
});
