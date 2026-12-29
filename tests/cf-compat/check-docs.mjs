// Compare the public migration guide with the report that CI just produced.
// Keep failures and exclusions separate so moving a case between them is visible.
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

const guide = "user-docs/src/content/docs/guides/cloudflare-compatibility-gaps.md";
const markdown = readFileSync(guide, "utf8");
const { revision, results, summary } = JSON.parse(
  readFileSync("test-results/cf-compat/report.json", "utf8"),
);
const revisions = [
  ...markdown.matchAll(/github\.com\/cloudflare\/workers-sdk\/(?:tree|blob)\/([\da-f]+)/g),
];
assert.ok(
  revisions.length && revisions.every(([, sha]) => sha === revision),
  guide + " 上游版本不一致",
);

function section(heading) {
  const part = markdown.split("## " + heading + "\n")[1];
  assert.ok(part, guide + " 缺少章节 " + heading);
  return part.split("\n## ")[0];
}

const table = section("上游测试覆盖范围")
  .split("\n")
  .filter((line) => line.startsWith("|"))
  .slice(2)
  .map((line) =>
    line
      .split("|")
      .slice(1, -1)
      .map((cell) => cell.trim().toLowerCase()),
  );
const counts = Object.entries(summary).map(([name, { pass, known, excluded }]) => [
  name,
  pass + known,
  pass,
  known,
  excluded,
]);
const totals = ["合计", ...[1, 2, 3, 4].map((i) => counts.reduce((n, row) => n + row[i], 0))];
assert.deepEqual(
  table,
  [...counts, totals].map((row) => row.map(String)),
  guide + " 用例统计不一致",
);

for (const [heading, status] of [
  ["已知差异", "known"],
  ["未执行的用例", "excluded"],
]) {
  const ids = section(heading)
    .split("\n")
    .filter((line) => line.startsWith("|"))
    .flatMap((line) => [...line.split("|")[1].matchAll(/`([^`]+\/\d+)`/g)].map((m) => m[1]));
  const expected = results.filter((r) => r.status === status).map((r) => r.id);
  assert.deepEqual(ids.sort(), expected.sort(), guide + " " + heading + "编号不一致");
}
console.log("兼容性差异文档与本次上游测试报告一致");
