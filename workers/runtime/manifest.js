export const COMPATIBILITY_DATE_MIN = "2021-11-02";
export const COMPATIBILITY_DATE_MAX = "2026-09-28";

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
        new Set(manifest.compatibility_flags).size !== manifest.compatibility_flags.length)) ||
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
