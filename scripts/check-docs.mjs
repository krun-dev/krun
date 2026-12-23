// Check the actual static files, including the raw source used by Copy Markdown.
// Keep this offline so a public build never needs a console or an internal host.
import { spawnSync } from "node:child_process";
import { readFileSync, readdirSync, statSync } from "node:fs";
import { join } from "node:path";
import { parse } from "parse5";
import { fromMarkdown } from "mdast-util-from-markdown";

const root = "dist/console/docs";
const origin = "https://krun.invalid";
const files = new Set(readdirSync(root, { recursive: true }).filter(name => {
  const stat = statSync(join(root, name));
  return stat.isFile() && stat.size > 0;
}));
const anchors = new Map();
const references = [];
const failures = new Set();
const read = file => readFileSync(join(root, file), "utf8").replace(/^\uFEFF/, "");

function walk(node, visit) {
  visit(node);
  for (const child of node.childNodes ?? node.children ?? []) {
    walk(child, visit);
  }
}

for (const file of files) {
  if (file.endsWith(".html")) {
    const ids = new Set();
    anchors.set(file, ids);
    const raw = file.replace(/\.html$/, ".md.txt");
    let source;
    walk(parse(read(file)), node => {
      if (!node.attrs) return;
      const attrs = Object.fromEntries(node.attrs.map(attr => [attr.name, attr.value]));
      if (attrs.id) ids.add(attrs.id);
      if ("data-doc-source" in attrs) source = attrs.href;
      for (const ref of [attrs.href, attrs.src]) {
        if (ref) references.push([file, ref]);
      }
    });
    if (source !== "/docs/" + raw || !files.has(raw)) {
      failures.add(file + " → missing or incorrect Markdown source: " + raw);
    }
  }
  if (file.endsWith(".md.txt")) {
    const md = read(file);
    const html = file.replace(/\.md\.txt$/, ".html");
    if (!files.has(html) || !md.startsWith("# ")) {
      failures.add(file + " → missing HTML or title");
    }
    walk(fromMarkdown(md), node => {
      if (node.url) references.push([file, node.url]);
      if (node.type !== "code" || !["sh", "bash"].includes(node.lang)) return;
      if (/^\s*status=/m.test(node.value)) {
        failures.add(file + ":" + node.position.start.line + " → status is read-only in zsh");
      }
      // Syntax only. Never execute documentation examples or contact a control plane.
      if (file.startsWith("guides/agent/")) {
        const check = spawnSync("bash", ["-n"], { input: node.value, encoding: "utf8" });
        if (check.status !== 0) {
          failures.add(file + ":" + node.position.start.line + " → " + (check.error ?? check.stderr));
        }
      }
      if (file === "guides/krun-cli.md.txt") {
        for (const line of node.value.replaceAll(/\\\n/g, " ").split("\n")) {
          if (/^krun (?:--profile \S+ )?(?:workers list|r2 (?:bucket|object) )/.test(line) &&
              !line.includes("--workspace ")) {
            failures.add(file + " → missing --workspace in " + line);
          }
        }
      }
    });
  }
}

if (!anchors.has("index.html")) throw new Error("Missing docs index");
for (const [file, ref] of references) {
  const url = new URL(ref.replaceAll("{{KRUN_ORIGIN}}", origin), origin + "/docs/" + file);
  if (url.origin !== origin || !url.pathname.startsWith("/docs/")) continue;
  const name = decodeURIComponent(url.pathname.slice(6)).replace(/\/$/, "") || "index.html";
  const target = files.has(name) || /\.\w+$/.test(name) ? name : name + ".html";
  if (!files.has(target)) {
    failures.add(file + " → " + ref);
    continue;
  }
  const page = target.replace(/\.md(?:\.txt)?$/, ".html");
  if (url.hash && anchors.has(page) && !anchors.get(page).has(decodeURIComponent(url.hash.slice(1)))) {
    failures.add(file + " → " + ref);
  }
}

if (failures.size) throw new Error("Invalid docs links:\n" + [...failures].sort().join("\n"));
console.log("Validated HTML and Markdown for " + anchors.size + " pages.");
