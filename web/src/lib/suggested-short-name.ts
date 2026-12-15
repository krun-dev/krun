import { useEffect, useState } from "react";

export function useSuggestedShortName(name: string, maxLength: number) {
  const [edited, setEdited] = useState<string | null>(null);
  const [slugify, setSlugify] = useState<typeof import("transliteration").slugify>();
  const normalized = name.normalize("NFKC");
  const needsTransliteration = /[^\x00-\x7f]/.test(normalized);
  const loadTransliteration = edited === null && needsTransliteration && !slugify;

  useEffect(() => {
    if (!loadTransliteration) return;

    let active = true;
    void import("transliteration")
      .then((module) => {
        if (active) setSlugify(() => module.slugify);
      })
      .catch(() => {
        // An empty field still lets the server generate the name on submit.
      });
    return () => {
      active = false;
    };
  }, [loadTransliteration]);

  // Slugifying a mixed string splits ASCII identifiers like "12ab" into "12-ab".
  // Transliterate only the non-ASCII runs, keeping existing resource suffixes intact.
  const ascii =
    needsTransliteration && !slugify
      ? ""
      : normalized.replace(
          /[^\x00-\x7f]+/g,
          (part) => " " + slugify?.(part, { allowedChars: "a-zA-Z0-9" }) + " ",
        );
  const suggestion = ascii.toLowerCase().replace(/[^a-z0-9]+/g, "-");
  const value = edited ?? suggestion.replace(/^-+/, "").slice(0, maxLength).replace(/-+$/, "");

  return { value, edit: setEdited, reset: () => setEdited(null) };
}
