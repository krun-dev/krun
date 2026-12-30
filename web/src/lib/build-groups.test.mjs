import test from "node:test";
import assert from "node:assert/strict";
import { buildGroupsOnPage, groupBuilds } from "./build-groups.ts";

const env = { name: "production", enabled: true, version_id: "v1", confirmed_version_id: "v1" };
const data = {
  operations: [],
  builds: [
    { id: "new", state: "succeeded", artifact_id: "a" },
    { id: "other", state: "succeeded", artifact_id: "b" },
    { id: "repeat", state: "succeeded", artifact_id: "a" },
    { id: "failed", state: "failed" },
    { id: "building", state: "building" },
  ],
  versions: {
    v1: { environment: "production", artifact_id: "a" },
    v2: { environment: "production", artifact_id: "b" },
    sameCode: { environment: "production", artifact_id: "a" },
    preview: { environment: "preview", artifact_id: "a" },
  },
  histories: {
    production: ["v1", "v2", "v1", "preview", "missing"].map((version_id) => ({ version_id })),
  },
};

test("groups non-adjacent successes, deduplicates history, and never groups missing outputs", () => {
  const { groups, versionCount } = groupBuilds(data, env);
  assert.equal(versionCount, 2);
  assert.deepEqual(
    groups.map((g) => g.builds.map((b) => b.id)),
    [["new", "repeat"], ["other"], ["failed"], ["building"]],
  );
  assert.deepEqual(
    groups.flatMap((g) => g.deployments),
    [
      { id: "v1", status: "当前版本", percentage: 100 },
      { id: "v2", status: "历史版本", percentage: 0 },
    ],
  );
});

test("different versions of one artifact keep independent traffic shares, including a zero-weight canary", () => {
  for (const weight of [0, 12345, 100000]) {
    const { groups, versionCount } = groupBuilds(data, {
      ...env,
      candidate_version: "sameCode",
      candidate_weight: weight,
    });
    assert.equal(versionCount, 3);
    assert.deepEqual(groups[0].deployments, [
      { id: "v1", status: "当前版本", percentage: (100000 - weight) / 1000 },
      { id: "sameCode", status: "灰度版本", percentage: weight / 1000 },
    ]);
  }
});

test("pending, disabled, and unconfigured environments do not claim confirmed traffic", () => {
  const pending = groupBuilds(data, { ...env, version_id: "v2" });
  assert.deepEqual(
    pending.groups.flatMap((g) => g.deployments),
    [
      { id: "v1", status: "上次已确认", percentage: undefined },
      { id: "v2", status: "生效中", percentage: undefined },
    ],
  );
  assert.equal(groupBuilds(data, { ...env, enabled: false }).versionCount, 0);
  assert.equal(groupBuilds(data, { name: "preview", enabled: true }).versionCount, 0);
});

test("a committed split change is pending even when the stable ID does not change", () => {
  const operations = [{ environment: "production", state: "committed" }];
  const { groups } = groupBuilds(
    { ...data, operations },
    { ...env, candidate_version: "v2", candidate_weight: 20000 },
  );
  assert.equal(groups[0].deployments[0].status, "生效中");
  assert.ok(groups.every((group) => group.deployments.every((d) => d.percentage === undefined)));
});

test("row pages retain labels and group totals without duplicating builds", () => {
  const { groups } = groupBuilds(data, env);
  const first = buildGroupsOnPage(groups, 0, 1);
  const middle = buildGroupsOnPage(groups, 1, 4);
  const last = buildGroupsOnPage(groups, 4, 7);
  assert.equal(first[0].count, 2);
  assert.equal(middle[0].count, 2);
  assert.deepEqual(middle[0].deployments, first[0].deployments);
  assert.deepEqual(
    [...first, ...middle, ...last].flatMap((group) => group.builds.map((build) => build.id)),
    ["new", "repeat", "other", "failed", "building"],
  );
  assert.deepEqual(buildGroupsOnPage(groups, 5, 6), []);
});
