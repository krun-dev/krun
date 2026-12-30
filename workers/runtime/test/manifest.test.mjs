import assert from "node:assert/strict";
import { test } from "node:test";
import {
  COMPATIBILITY_DATE_MAX,
  COMPATIBILITY_DATE_MIN,
  validateArtifactManifest,
} from "../manifest.js";

const helpers = {
  exactKeys: (value, allowed) => {
    if (!value || typeof value !== "object" || Array.isArray(value)) return false;
    const set = new Set(allowed);
    return Object.keys(value).every((key) => set.has(key));
  },
  safeModuleName: (name) => typeof name === "string" && name.length > 0 && !name.startsWith("/"),
  sameStrings: (a, b) => a.length === b.length && a.every((item, index) => item === b[index]),
};

function validManifest(overrides = {}) {
  return {
    schema_version: 2,
    profile: "workerd-bundle-v2",
    compatibility_date: COMPATIBILITY_DATE_MAX,
    compatibility_flags: ["nodejs_compat"],
    main_module: "index.js",
    modules: [{ name: "index.js", type: "esm" }],
    ...overrides,
  };
}

test("validateArtifactManifest accepts valid bundle manifests at boundary dates", () => {
  for (const date of [COMPATIBILITY_DATE_MIN, "2026-09-28", "2026-12-22", COMPATIBILITY_DATE_MAX]) {
    const manifest = validManifest({ compatibility_date: date });
    validateArtifactManifest(
      manifest,
      {
        profile: "workerd-bundle-v2",
        compatibility_date: date,
        compatibility_flags: ["nodejs_compat"],
      },
      helpers,
    );
  }
});

test("validateArtifactManifest rejects out-of-range dates, duplicate flags, and mismatches", () => {
  assert.throws(
    () =>
      validateArtifactManifest(
        validManifest({ compatibility_date: "2021-11-01" }),
        {
          profile: "workerd-bundle-v2",
          compatibility_date: "2021-11-01",
          compatibility_flags: ["nodejs_compat"],
        },
        helpers,
      ),
    /artifact manifest unsupported/,
  );
  assert.throws(
    () =>
      validateArtifactManifest(
        validManifest({ compatibility_date: "2026-12-26" }),
        {
          profile: "workerd-bundle-v2",
          compatibility_date: "2026-12-26",
          compatibility_flags: ["nodejs_compat"],
        },
        helpers,
      ),
    /artifact manifest unsupported/,
  );
  assert.throws(
    () =>
      validateArtifactManifest(
        validManifest({ compatibility_flags: ["nodejs_compat", "nodejs_compat"] }),
        {
          profile: "workerd-bundle-v2",
          compatibility_date: COMPATIBILITY_DATE_MAX,
          compatibility_flags: ["nodejs_compat", "nodejs_compat"],
        },
        helpers,
      ),
    /artifact manifest unsupported/,
  );
  assert.throws(
    () =>
      validateArtifactManifest(
        validManifest(),
        {
          profile: "workerd-bundle-v2",
          compatibility_date: COMPATIBILITY_DATE_MIN,
          compatibility_flags: ["nodejs_compat"],
        },
        helpers,
      ),
    /artifact compatibility mismatch/,
  );
});

test("manifest accepts binding names, kinds, service entrypoints and unambiguous navigation flags", () => {
  const row = { kind: "vars", name: "MODE" };
  const good = validManifest({
    binding_requirements: [row, { kind: "services", name: "PAY", entrypoint: "Billing" }],
  });
  validateArtifactManifest(good, good, helpers);
  for (const extra of [
    { binding_requirements: [{ ...row, value: "not allowed" }] },
    { binding_requirements: [null] },
    { binding_requirements: [{ ...row, entrypoint: "Billing" }] },
    { binding_requirements: [{ kind: "services", name: "PAY", entrypoint: "KrunValidation" }] },
    { compatibility_date: "2026-02-30" },
    {
      compatibility_flags: [
        "assets_navigation_has_no_effect",
        "assets_navigation_prefers_asset_serving",
      ],
    },
  ]) {
    const invalid = validManifest(extra);
    assert.throws(
      () => validateArtifactManifest(invalid, invalid, helpers),
      /manifest unsupported/,
    );
  }
});
