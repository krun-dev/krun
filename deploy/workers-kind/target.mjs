import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";

const { KUBECONFIG, KIND_CLUSTER_NAME, KRUN_E2E_CONTEXT } = process.env;
assert(KUBECONFIG, "Set an explicit E2E kubeconfig");
assert(
  Boolean(KIND_CLUSTER_NAME) !== Boolean(KRUN_E2E_CONTEXT),
  "Set exactly one of KIND_CLUSTER_NAME or KRUN_E2E_CONTEXT",
);

export function kubectl(...args) {
  return execFileSync("kubectl", ["--kubeconfig", KUBECONFIG, ...args], {
    encoding: "utf8",
    timeout: 180000,
  });
}

const expected = KRUN_E2E_CONTEXT || "kind-" + KIND_CLUSTER_NAME;
assert.equal(kubectl("config", "current-context").trim(), expected, "Unexpected E2E cluster");
if (KRUN_E2E_CONTEXT) {
  // Created by the platform. The job cannot create or edit ServiceAccounts.
  assert.equal(
    kubectl(
      "-n",
      "workers-mvp",
      "get",
      "sa",
      "krun-e2e-target",
      "-o",
      "jsonpath={.metadata.labels.lab}",
    ),
    "krun-workers-mvp",
    "Missing E2E marker",
  );
}
