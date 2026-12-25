export type AccessRule = { type: string; provider: string; value: string };
export type AccessPolicy = {
  mode: "public" | "authenticated" | "restricted";
  providers: string[];
  session_duration: string;
  allow: AccessRule[];
  exclude: AccessRule[];
  bypass_paths: string[];
  identity_delivery: string;
  identity_fields: string[];
  policy_version: number;
};
export type ServiceToken = {
  client_id: string;
  name: string;
  expires_at: string;
  revoked_at?: string;
};
export type AccessView = AccessPolicy & {
  enabled: boolean;
  can_manage: boolean;
  available_providers: string[];
  available_rule_types: string[];
  rule_types?: { type: string; label?: string; placeholder?: string }[];
  max_rules_per_policy: number;
  domains: string[];
  primary_domains?: string[];
  fixed_domains?: string[];
  aud: string;
  issuer: string;
  jwks_url: string;
  service_tokens?: ServiceToken[];
};

// Only mutable settings travel back to the server. Never echo service tokens or server metadata.
export function accessDraft(view: AccessView): AccessPolicy {
  return {
    mode: view.mode,
    providers: view.providers ?? [],
    session_duration: view.session_duration,
    allow: view.allow ?? [],
    exclude: view.exclude ?? [],
    bypass_paths: view.bypass_paths ?? [],
    identity_delivery: view.identity_delivery,
    identity_fields: view.identity_fields ?? [],
    policy_version: view.policy_version,
  };
}

export function accessPayload(draft: AccessPolicy): AccessPolicy {
  const protect = draft.mode !== "public";
  const normalize = (rules: AccessRule[]) =>
    rules.map((rule) => ({ ...rule, value: rule.value.trim() }));
  return {
    ...draft,
    providers: protect ? draft.providers : [],
    allow: draft.mode === "restricted" ? normalize(draft.allow) : [],
    exclude: protect ? normalize(draft.exclude) : [],
    bypass_paths: protect ? draft.bypass_paths.map((path) => path.trim()).filter(Boolean) : [],
    identity_fields: protect && draft.identity_delivery !== "none" ? draft.identity_fields : [],
    identity_delivery: protect ? draft.identity_delivery : "none",
  };
}

export function splitAccessDomains(
  view: Pick<AccessView, "domains" | "primary_domains" | "fixed_domains">,
): { primary: string[]; fixed: string[] } {
  if (Array.isArray(view.primary_domains) || Array.isArray(view.fixed_domains)) {
    return {
      primary: view.primary_domains ?? [],
      fixed: view.fixed_domains ?? [],
    };
  }
  const primary: string[] = [];
  const fixed: string[] = [];
  for (const host of view.domains ?? []) {
    if (/^d-[0-9a-f]{20}-/i.test(host)) {
      fixed.push(host);
    } else {
      primary.push(host);
    }
  }
  return { primary, fixed };
}

export function accessDraftValid(view: AccessView, draft: AccessPolicy) {
  if (draft.policy_version !== view.policy_version || !view.can_manage) return false;
  if (draft.mode === "public") return true;
  const policy = accessPayload(draft);
  const rules = [...policy.allow, ...policy.exclude];
  return (
    policy.providers.length > 0 &&
    policy.providers.every((id) => view.available_providers.includes(id)) &&
    rules.length <= view.max_rules_per_policy &&
    rules.every(
      (rule) =>
        policy.providers.includes(rule.provider) &&
        view.available_rule_types.includes(rule.type) &&
        !!rule.value,
    )
  );
}
