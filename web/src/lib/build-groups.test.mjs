import test from "node:test";
import assert from "node:assert/strict";
import { groupBuilds, isActivating } from "./build-groups.ts";

const env = { name: "production", enabled: true, version_id: "v1", confirmed_version_id: "v1" };
const data = {
  artifact_counts: { a: 2, b: 1 },
  items: [
    { id: "new", state: "succeeded", artifact_id: "a" },
    { id: "other", state: "succeeded", artifact_id: "b" },
    { id: "repeat", state: "succeeded", artifact_id: "a" },
    { id: "failed", state: "failed" },
    { id: "building", state: "building" },
  ],
  version_ids: { a: ["v1", "v1"], b: ["v2"] },
};

test("groups non-adjacent successes, deduplicates history, and never groups missing outputs", () => {
  const groups = groupBuilds(data, env, false);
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
    const groups = groupBuilds(
      { ...data, version_ids: { a: ["sameCode", "v1"] } },
      {
        ...env,
        candidate_version: "sameCode",
        candidate_weight: weight,
      },
      false,
    );
    assert.deepEqual(groups[0].deployments, [
      { id: "v1", status: "当前版本", percentage: (100000 - weight) / 1000 },
      { id: "sameCode", status: "灰度版本", percentage: weight / 1000 },
    ]);
  }
});

test("pending, disabled, and unconfigured environments do not claim confirmed traffic", () => {
  const pending = groupBuilds(data, { ...env, version_id: "v2" }, true);
  assert.deepEqual(
    pending.flatMap((g) => g.deployments),
    [
      { id: "v1", status: "上次已确认", percentage: undefined },
      { id: "v2", status: "生效中", percentage: undefined },
    ],
  );
  assert.ok(
    groupBuilds(data, { ...env, enabled: false }, false).every((g) => !g.deployments.length),
  );
  assert.ok(
    groupBuilds({ ...data, version_ids: undefined }, env, false).every(
      (g) => !g.deployments.length,
    ),
  );
});

test("a committed split change is pending even when the stable ID does not change", () => {
  const operations = [{ environment: "production", state: "committed" }];
  const groups = groupBuilds(
    data,
    { ...env, candidate_version: "v2", candidate_weight: 20000 },
    isActivating({ operations }, env),
  );
  assert.equal(groups[0].deployments[0].status, "生效中");
  assert.ok(groups.every((group) => group.deployments.every((d) => d.percentage === undefined)));
});

test("each server page retains deployment labels and the full group count", () => {
  const [first] = groupBuilds({ ...data, items: [data.items[0]] }, env, false);
  const [second] = groupBuilds({ ...data, items: [data.items[2]] }, env, false);
  assert.equal(second.count, 2);
  assert.equal(second.builds.length, 1);
  assert.equal(second.builds[0].id, "repeat");
  assert.deepEqual(second.deployments, first.deployments);
});
