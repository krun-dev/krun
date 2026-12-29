import test from "node:test";
import assert from "node:assert/strict";
import { evaluate, failure } from "./report.mjs";

const revision = "fixture";
const difference = { line: 10, type: "TypeError", message: "bad range" };
const baseline = { revision, differences: { known: difference } };
function check(results) {
  return evaluate(
    revision,
    results.map((r) => ({ suite: "r2", ...r })),
    baseline,
  );
}

test("a different failure cannot hide behind an existing case ID", () => {
  const data = check([
    { id: "known", difference: { ...difference, line: 11 } },
    { id: "new", difference },
  ]);
  assert.equal(data.summary.r2.changed, 2);
  assert.deepEqual(data.results[0].previous, difference);
});

test("count exclusions, matches, known differences and fixes separately", () => {
  const data = check([
    { id: "known", difference },
    { id: "skip", excluded: "private API" },
    { id: "ok" },
  ]);
  assert.deepEqual(data.summary.r2, { known: 1, excluded: 1, pass: 1, fixed: 0, changed: 0 });
  assert.equal(check([{ id: "known" }]).summary.r2.fixed, 1);
});

test("missing, excluded, duplicated and wrong-revision baseline cases fail closed", () => {
  assert.throws(() => check([]), /Missing/);
  assert.throws(() => check([{ id: "known", excluded: "unsupported" }]), /Missing/);
  assert.throws(() => check([{ id: "known" }, { id: "known" }]), /Duplicate/);
  assert.throws(() => evaluate("new", [], baseline), /revision/);
});

test("preserve actual assertion and failure line without dynamic UUIDs or source excerpts", () => {
  const error = new Error(
    'Received string: "11111111-3333-4444-8888-999999999999"\n\n    42 | example',
  );
  error.stack = error.name + ": " + error.message + "\n    at test (r2.spec.ts:140:3)";
  assert.deepEqual(failure(error), {
    type: "Error",
    message: 'Received string: "<UUID>"',
    line: 140,
  });
});

test("only normalize identical seconds truncated to Last-Modified precision", () => {
  function observed(start, received) {
    const error = new Error(
      "expect(received).toBeGreaterThanOrEqual(expected)\n\nExpected: >= " +
        start +
        "\nReceived:    " +
        received,
    );
    return failure(error).message;
  }
  const known = observed(1798528118625, 1798528118000);
  assert.equal(known, observed(1798528123999, 1798528123000));
  assert.notEqual(known, observed(1798528118625, 1798528117000));
  assert.notEqual(known, observed(1798528118625, 1798528118001));
});
