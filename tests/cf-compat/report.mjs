import assert from "node:assert/strict";
import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { isDeepStrictEqual, stripVTControlCharacters } from "node:util";

export function failure(error) {
  // Playwright appends source excerpts and local stack paths to toThrow().
  let message = stripVTControlCharacters(error.message)
    .split(/\n\s+(?:at |\d+ \|)/)[0]
    .trim()
    .replace(/(Received string:\s+")[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}"/g, '$1<UUID>"');
  // Only normalize exact whole-second truncation. A stale object, a different
  // rounding direction or another failing assertion must still break CI.
  const timing = message.match(
    /^expect\(received\)\.toBeGreaterThanOrEqual\(expected\)\n\nExpected: >= (\d{13})\nReceived:\s+(\d{13})$/,
  );
  if (
    timing &&
    Number(timing[1]) > Number(timing[2]) &&
    Math.floor(Number(timing[1]) / 1000) * 1000 === Number(timing[2])
  ) {
    message = "Expected >= start, received start truncated to whole seconds";
  }
  const frames = error.stack.slice(error.stack.indexOf(error.message) + error.message.length);
  const line = frames.match(/(?:cache|r2)\.spec\.ts:(\d+)/)?.[1];
  return { type: error.matcherResult?.name ?? error.name, line: Number(line) || null, message };
}

export function evaluate(revision, results, baseline) {
  assert.equal(revision, baseline.revision, "Review baseline for new workers-sdk revision");
  const remaining = new Set(Object.keys(baseline.differences));
  const seen = new Set();
  const summary = {};
  for (const result of results) {
    const { id, suite, excluded, difference } = result;
    assert.ok(!seen.has(id), "Duplicate case " + id);
    seen.add(id);
    const counts = (summary[suite] ??= { pass: 0, known: 0, changed: 0, fixed: 0, excluded: 0 });
    if (excluded) {
      result.status = "excluded";
    } else if (remaining.delete(id)) {
      if (!difference) {
        result.status = "fixed";
      } else if (isDeepStrictEqual(difference, baseline.differences[id])) {
        result.status = "known";
      } else {
        result.status = "changed";
        result.previous = baseline.differences[id];
      }
    } else {
      result.status = difference ? "changed" : "pass";
    }
    counts[result.status]++;
  }
  assert.equal(remaining.size, 0, "Missing baseline cases: " + [...remaining].join(", "));
  return { revision, summary, results };
}

export function report(revision, results) {
  const baseline = JSON.parse(readFileSync(new URL("./baseline.json", import.meta.url)));
  const data = evaluate(revision, results, baseline);
  const directory = "test-results/cf-compat";
  mkdirSync(directory, { recursive: true });
  writeFileSync(directory + "/report.json", JSON.stringify(data, null, 2) + "\n");
  const lines = [
    "## Cloudflare Workers 兼容性",
    "",
    "[workers-sdk " +
      revision.slice(0, 12) +
      "](https://github.com/cloudflare/workers-sdk/tree/" +
      revision +
      ")",
    "",
    "| 组件 | 执行 | 通过（含修复） | 已知差异 | 新增或变化 | 已修复 | 未执行 |",
    "|---|---:|---:|---:|---:|---:|---:|",
  ];
  for (const [suite, { pass, known, changed, fixed, excluded }] of Object.entries(data.summary)) {
    lines.push(
      `| ${suite} | ${pass + known + changed + fixed} | ${pass + fixed} | ${known} | ${changed} | ${fixed} | ${excluded} |`,
    );
  }
  for (const row of results) {
    if (row.status === "changed") {
      process.exitCode = 1;
      lines.push(
        "",
        "- 新增或变化 " + row.id + " " + row.title,
        "",
        "```json",
        JSON.stringify({ previous: row.previous, current: row.difference }, null, 2),
        "```",
      );
    }
    if (row.status === "fixed") {
      lines.push("", "- 已修复，请移除对应基线项 " + row.id + " " + row.title);
    }
  }
  const known = results.filter((row) => row.status === "known");
  if (known.length) {
    lines.push("", "<details><summary>已知差异及首次失败位置</summary>", "");
    for (const row of known) {
      const { line, message, actual, expected } = row.difference;
      const detail = message
        ? "L" + line + " " + message.replace(/\s+/g, " ")
        : JSON.stringify(actual) + " → 预期 " + JSON.stringify(expected);
      lines.push("- " + row.id + " " + row.title + " `" + detail + "`");
    }
    lines.push("", "</details>");
  }
  const markdown = lines.join("\n") + "\n";
  writeFileSync(directory + "/summary.md", markdown);
  console.log(markdown.split("<details>")[0].trimEnd());
}
