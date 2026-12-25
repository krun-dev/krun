// Offline preview for static examples. Run the actual Runtime transform in workerd.
// No production configuration, tokens or user data are needed.
import { spawn } from "node:child_process";
import { createServer } from "node:http";
import { mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";
import { once } from "node:events";
import { setTimeout as pause } from "node:timers/promises";

const runtime = fileURLToPath(new URL("../../workers/runtime/", import.meta.url));
const types = {
  html: "text/html; charset=utf-8",
  js: "text/javascript",
  css: "text/css",
  png: "image/png",
  svg: "image/svg+xml",
  webp: "image/webp",
};
const handler = `
import {siteBarResponse,stripSiteBarCookie,isSiteBarNavigation} from "./site-bar.js";
export default {
 async fetch(req){
  const headers=new Headers(req.headers);
  headers.set("sec-fetch-mode",headers.get("x-mode"));

  const bytes=await req.arrayBuffer();
  const res=new Response(bytes,{headers:{"Content-Type":"text/html; charset=utf-8","Cache-Control":"no-store"}});
  if(!isSiteBarNavigation(new Request(req.url,{headers})) || stripSiteBarCookie(headers) || headers.get("enabled")!=="true")return res;
  return siteBarResponse({SITE_BAR_SECONDS:headers.get("seconds"),SITE_BAR_GUIDE:headers.get("guide")},res,bytes.byteLength);
 }
}`;
export async function preview(sites, port = Number(process.env.PORT || 4380)) {
  const dir = await mkdtemp(join(tmpdir(), "krun-site-bar-"));
  const workerdPort = port + sites.length + 1;
  const address = "http://127.0.0.1:" + workerdPort;
  await writeFile(join(dir, "entry.js"), handler);
  await writeFile(
    join(dir, "config.capnp"),
    `using W = import "/workerd/workerd.capnp";
const config :W.Config = (services=[(name="entry",worker=(modules=[
(name="index.js",esModule=embed "entry.js"),
(name="site-bar.js",esModule=embed ${JSON.stringify(join(runtime, "site-bar.js"))})],
compatibilityDate="2026-09-28"))],sockets=[(name="http",address="127.0.0.1:${workerdPort}",http=(),service=(name="entry"))]);`,
  );
  const child = spawn(
    join(runtime, "node_modules/.bin/workerd"),
    ["serve", "config.capnp", "-I", "/"],
    { cwd: dir, stdio: "inherit" },
  );
  const servers = [];
  const stop = async () => {
    for (const server of servers) server.close();
    child.kill();
    await rm(dir, { recursive: true, force: true });
  };
  process.once("exit", () => child.kill());
  process.once("SIGTERM", stop);
  process.once("SIGINT", stop);
  try {
    await once(child, "spawn");
    for (let i = 0; i < 60; i++) {
      if (child.exitCode !== null) throw Error("workerd failed to start");
      try {
        await fetch(address);
        break;
      } catch {
        await pause(50);
      }
    }
    for (const [i, site] of sites.entries()) {
      const hostname = site.hostname || "127.0.0.1";
      const host = hostname + ":" + (port + i);
      const server = createServer(async (req, res) => {
        const url = new URL(req.url, "http://" + host);
        if (hostname === "localhost" && req.headers.host === "127.0.0.1:" + (port + i)) {
          res.writeHead(302, { Location: "http://" + host + "/" }).end();
          return;
        }
        if (req.headers.host !== host) {
          res.writeHead(403).end();
          return;
        }
        res.setHeader("Cache-Control", "no-store");
        try {
          if (
            site.mock &&
            site.mock(req, url, (data) => {
              res
                .writeHead(200, { "Content-Type": "application/json", "X-Local-Preview": "1" })
                .end(JSON.stringify(data));
            })
          )
            return;
          const file = url.pathname.slice(1) || "index.html";
          if (
            !["GET", "HEAD"].includes(req.method) ||
            !["index.html", ...(site.files || [])].includes(file)
          ) {
            res.writeHead(404).end();
            return;
          }
          let content = await readFile(new URL(file, site.root));
          if (file === "index.html" && req.method === "GET") {
            const policy = (await site.policy?.()) || { enabled: true, auto_hide_seconds: 30 };
            const r = await fetch(address, {
              method: "POST",
              body: content,
              headers: {
                "sec-fetch-dest": req.headers["sec-fetch-dest"] || "",
                "x-mode": req.headers["sec-fetch-mode"] || "",
                cookie: req.headers.cookie
                  ?.split(";")
                  .some((p) => p.trim() === "__Host-krun-site-bar=1")
                  ? "__Host-krun-site-bar=1"
                  : "",
                enabled: String(policy.enabled && !policy.globally_disabled),
                seconds: String(policy.auto_hide_seconds),
                guide: policy.guide_url || site.guide || "https://github.com/krun-dev/krun",
              },
            });
            if (r.ok) content = Buffer.from(await r.arrayBuffer());
          }
          res.writeHead(200, { "Content-Type": types[file.split(".").pop()] }).end(content);
        } catch (error) {
          console.error(error.message);
          res.writeHead(500).end();
        }
      });
      servers.push(server);
      server.listen(port + i, "127.0.0.1");
      await once(server, "listening");
      console.log(site.name, "http://" + host + "/");
    }
    return stop;
  } catch (error) {
    await stop();
    throw error;
  }
}
if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  await preview([{ name: "KRUN", root: new URL("public/", import.meta.url) }]);
}
