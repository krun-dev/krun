export const COMPATIBILITY_DATE_MIN = "2021-11-02";
export const COMPATIBILITY_DATE_MAX = "2026-12-25";

export function validateArtifactManifest(manifest, descriptor, helpers) {
  const { exactKeys, safeModuleName, sameStrings } = helpers;
  if (
    !exactKeys(manifest, [
      "schema_version",
      "profile",
      "compatibility_date",
      "compatibility_flags",
      "main_module",
      "modules",
      "binding_requirements",
      "assets",
    ]) ||
    manifest.schema_version !== 2 ||
    manifest.profile !== "workerd-bundle-v2" ||
    typeof manifest.compatibility_date !== "string" ||
    !/^\d{4}-\d{2}-\d{2}$/.test(manifest.compatibility_date) ||
    manifest.compatibility_date < COMPATIBILITY_DATE_MIN ||
    manifest.compatibility_date > COMPATIBILITY_DATE_MAX ||
    (manifest.compatibility_flags !== undefined &&
      (!Array.isArray(manifest.compatibility_flags) ||
        manifest.compatibility_flags.length > 32 ||
        manifest.compatibility_flags.some(
          (flag) => typeof flag !== "string" || !/^[a-z][a-z0-9_]{0,63}$/.test(flag),
        ) ||
        new Set(manifest.compatibility_flags).size !== manifest.compatibility_flags.length ||
        (manifest.compatibility_flags.includes("assets_navigation_has_no_effect") &&
          manifest.compatibility_flags.includes("assets_navigation_prefers_asset_serving")))) ||
    (manifest.binding_requirements !== undefined &&
      (!Array.isArray(manifest.binding_requirements) ||
        manifest.binding_requirements.length > 512 ||
        manifest.binding_requirements.some(
          (item) =>
            !exactKeys(item, ["kind", "name"]) ||
            typeof item.kind !== "string" ||
            !/^[a-z][a-z0-9_]{0,63}$/.test(item.kind) ||
            typeof item.name !== "string" ||
            !/^[A-Za-z_][A-Za-z0-9_]{0,127}$/.test(item.name),
        ))) ||
    !safeModuleName(manifest.main_module) ||
    !Array.isArray(manifest.modules) ||
    manifest.modules.length === 0 ||
    manifest.modules.length > 512
  ) {
    throw new Error("artifact manifest unsupported");
  }

  manifest.compatibility_flags = manifest.compatibility_flags || [];

  if (
    descriptor.profile !== manifest.profile ||
    descriptor.compatibility_date !== manifest.compatibility_date ||
    !sameStrings(descriptor.compatibility_flags || [], manifest.compatibility_flags)
  ) {
    throw new Error("artifact compatibility mismatch");
  }
}
