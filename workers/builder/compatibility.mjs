export const COMPATIBILITY_DATE_MIN = "2021-11-02";
export const COMPATIBILITY_DATE_DEFAULT = "2026-09-28";
export const COMPATIBILITY_DATE_MAX = "2026-12-25";

export function isSupportedCompatibilityDate(value) {
  if (typeof value !== "string" || !/^\d{4}-\d{2}-\d{2}$/.test(value)) {
    return false;
  }
  const date = new Date(value + "T00:00:00Z");
  return (
    !Number.isNaN(date.valueOf()) &&
    date.toISOString().slice(0, 10) === value &&
    value >= COMPATIBILITY_DATE_MIN &&
    value <= COMPATIBILITY_DATE_MAX
  );
}
