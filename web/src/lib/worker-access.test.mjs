import test from "node:test";
import assert from "node:assert/strict";
import {
  accessDraft,
  accessDraftValid,
  accessPayload,
  splitAccessDomains,
} from "./worker-access.ts";

const initial = {
  enabled: true,
  can_manage: true,
  mode: "restricted",
  providers: ["corp"],
  available_providers: ["corp", "other"],
  available_rule_types: ["user", "group"],
  max_rules_per_policy: 2,
  policy_version: 5,
  session_duration: "24h",
  identity_delivery: "headers",
  identity_fields: ["email"],
  allow: [{ type: "group", provider: "corp", value: "infra" }],
  exclude: [{ type: "user", provider: "corp", value: "guest" }],
  bypass_paths: [" /healthz ", "", "/webhook/*"],
  service_tokens: [{ client_id: "ci" }],
  aud: "aud",
};

test("access writes contain only the selected policy and current CAS version", () => {
  const draft = accessDraft(initial);
  assert.ok(accessDraftValid(initial, draft));
  const payload = accessPayload(draft);
  assert.equal(payload.policy_version, initial.policy_version);
  for (const key of ["available_providers", "can_manage", "service_tokens", "aud"]) {
    assert.equal(Object.hasOwn(payload, key), false);
  }
  assert.deepEqual(payload.bypass_paths, ["/healthz", "/webhook/*"]);
  assert.equal(draft.bypass_paths.length, 3);
});

test("service token changes leave the policy draft and its version intact", () => {
  const draft = accessDraft(initial);
  const changed = { ...initial, service_tokens: [{ client_id: "deploy" }] };
  assert.deepEqual(accessDraft(changed), draft);
  assert.ok(accessDraftValid(changed, draft));
});

test("read-only, stale and ambiguous policies cannot be submitted", () => {
  const draft = accessDraft(initial);
  assert.ok(!accessDraftValid({ ...initial, can_manage: false }, draft));
  assert.ok(!accessDraftValid({ ...initial, policy_version: 6 }, draft));
  assert.ok(!accessDraftValid({ ...initial, max_rules_per_policy: 1 }, draft));
  assert.ok(!accessDraftValid({ ...initial, available_rule_types: ["user"] }, draft));
  for (const providers of [[], ["other"], ["corp", "removed"]]) {
    assert.ok(!accessDraftValid(initial, { ...draft, providers }));
  }
  assert.ok(
    !accessDraftValid(initial, {
      ...draft,
      exclude: [{ type: "user", provider: "corp", value: " " }],
    }),
  );
});

test("changing mode removes only inapplicable grants and disclosure settings", () => {
  const draft = accessDraft(initial);
  const authenticated = accessPayload({ ...draft, mode: "authenticated" });
  assert.deepEqual(authenticated.allow, []);
  assert.deepEqual(authenticated.exclude, initial.exclude);
  const none = accessPayload({ ...draft, identity_delivery: "none" });
  assert.deepEqual(none.identity_fields, []);
  assert.deepEqual(none.allow, initial.allow);
  const open = accessPayload({ ...draft, mode: "public" });
  for (const key of ["allow", "exclude", "bypass_paths", "identity_fields", "providers"]) {
    assert.deepEqual(open[key], []);
  }
  assert.equal(open.identity_delivery, "none");
});

test("splitAccessDomains prefers structured primary and fixed domain arrays", () => {
  const split = splitAccessDomains({
    domains: [
      "app.workers.example.test",
      "d-0123456789abcdef0123-app.workers.example.test",
      "v-12345678-app.workers.example.test",
    ],
    primary_domains: ["app.workers.example.test"],
    fixed_domains: [
      "d-0123456789abcdef0123-app.workers.example.test",
      "v-12345678-app.workers.example.test",
    ],
  });
  assert.deepEqual(split.primary, ["app.workers.example.test"]);
  assert.deepEqual(split.fixed, [
    "d-0123456789abcdef0123-app.workers.example.test",
    "v-12345678-app.workers.example.test",
  ]);
});

test("splitAccessDomains falls back to host pattern when legacy response omits grouped domains", () => {
  const split = splitAccessDomains({
    domains: [
      "d-0123456789abcdef0123-app.workers-office.example.test",
      "app.workers-office.example.test",
    ],
  });
  assert.deepEqual(split.primary, ["app.workers-office.example.test"]);
  assert.deepEqual(split.fixed, ["d-0123456789abcdef0123-app.workers-office.example.test"]);
});
