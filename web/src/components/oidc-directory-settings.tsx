import { useId, useState, type FormEvent } from "react";
import { useTranslation } from "react-i18next";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { api, type List } from "@/lib/api";
import { errorMessage, t } from "@/lib/i18n";
import { Field, Loading } from "./common";
import { ErrorState, useData } from "./management";

type DirectoryEntity = {
  id_claim: string;
  name_claim: string;
  fixed_id: string;
  auto_create: boolean;
  auto_membership: boolean;
  default_role: string;
};

type DirectorySync = {
  user_id_claim: string;
  revision: number;
  enabled: boolean;
  settings: {
    directory_namespace: string;
    claims_source: string;
    required: boolean;
    membership_ttl_seconds: number;
    organization: DirectoryEntity;
    workspace: DirectoryEntity;
  };
};

type Provider = {
  id: string;
  name: string;
  source_id: string;
  sign_in_enabled: boolean;
  directory_sync: DirectorySync;
};

const providerPath = "/api/v1/system/oidc-providers";

function Toggle({
  label,
  checked,
  onChange,
  disabled,
}: {
  label: string;
  checked: boolean;
  onChange: (value: boolean) => void;
  disabled?: boolean;
}) {
  return (
    <label className="flex w-fit items-center gap-2.5 text-sm has-disabled:opacity-60">
      <input
        type="checkbox"
        className="size-4 shrink-0 rounded border-input accent-primary"
        checked={checked}
        disabled={disabled}
        onChange={(event) => onChange(event.target.checked)}
      />
      {label}
    </label>
  );
}

function DirectoryEntityFields({
  label,
  entity,
  enabled,
  onChange,
}: {
  label: string;
  entity: DirectoryEntity;
  enabled: boolean;
  onChange: (entity: DirectoryEntity) => void;
}) {
  const fixed = entity.fixed_id !== "";
  return (
    <fieldset
      disabled={!enabled || fixed}
      className="min-w-0 space-y-3 rounded-md border px-3 pb-3"
    >
      <legend className="px-1 text-sm font-medium">{label}</legend>
      <Field label={t("稳定 ID 字段")}>
        <Input
          value={entity.id_claim}
          disabled={fixed}
          maxLength={128}
          onChange={(event) => onChange({ ...entity, id_claim: event.target.value })}
        />
      </Field>
      <Field label={t("显示名称字段")}>
        <Input
          value={entity.name_claim}
          disabled={fixed}
          maxLength={128}
          onChange={(event) => onChange({ ...entity, name_claim: event.target.value })}
        />
      </Field>
      <Toggle
        label={t("自动创建组织")}
        checked={entity.auto_create}
        disabled={fixed}
        onChange={(auto_create) => onChange({ ...entity, auto_create })}
      />
      <Toggle
        label={t("自动加入组织")}
        checked={entity.auto_membership}
        disabled={fixed}
        onChange={(auto_membership) => onChange({ ...entity, auto_membership })}
      />
      {fixed && (
        <p className="text-sm text-muted-foreground">
          {t("固定组织")} · {entity.fixed_id}
        </p>
      )}
    </fieldset>
  );
}

function ProviderSettings({ provider }: { provider: Provider }) {
  const title = useId();
  const [draft, setDraft] = useState(provider.directory_sync);
  const [busy, setBusy] = useState(false);
  const [saved, setSaved] = useState(false);
  const [error, setError] = useState("");
  const settings = draft.settings;

  function edit(values: Partial<DirectorySync["settings"]>) {
    setDraft((current) => ({ ...current, settings: { ...current.settings, ...values } }));
    setSaved(false);
  }

  async function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setBusy(true);
    setSaved(false);
    setError("");
    try {
      const path = providerPath + "/" + encodeURIComponent(provider.id) + "/directory-sync";
      setDraft(await api<DirectorySync>(path, "PUT", draft));
      setSaved(true);
    } catch (cause) {
      setError(errorMessage(cause));
    } finally {
      setBusy(false);
    }
  }

  return (
    <Card className="shadow-none">
      <CardHeader>
        <div className="flex flex-wrap items-center gap-2">
          <CardTitle
            id={title}
            className="text-base"
          >
            {provider.name || provider.id}
          </CardTitle>
          {!provider.sign_in_enabled && <Badge variant="secondary">{t("登录已停用")}</Badge>}
        </div>
        <p className="break-all text-sm text-muted-foreground">
          {provider.id} · {provider.source_id}
        </p>
      </CardHeader>
      <CardContent>
        <form
          aria-labelledby={title}
          onSubmit={(event) => void save(event)}
        >
          <fieldset
            disabled={busy}
            className="min-w-0 space-y-4"
          >
            <Field
              label={t("唯一用户标识字段")}
              hint={t("填写 ID Token 中的字段名。留空时使用 sub。")}
            >
              <Input
                value={draft.user_id_claim ?? ""}
                placeholder="preferred_username"
                maxLength={128}
                onChange={(event) => {
                  const user_id_claim = event.target.value.trim();
                  setDraft((current) => ({ ...current, user_id_claim }));
                  setSaved(false);
                }}
              />
            </Field>
            <Toggle
              label={t("登录时同步组织")}
              checked={draft.enabled}
              onChange={(enabled) => {
                setDraft((current) => ({ ...current, enabled }));
                setSaved(false);
              }}
            />
            <p className="text-sm text-muted-foreground">
              {draft.enabled
                ? t(
                    "SSO 登录时读取组织字段，按组织 ID 匹配。可选择自动创建组织和授予组织成员资格。",
                  )
                : t("组织同步已关闭。用户仍可通过 SSO 登录，继续使用已有权限。")}
            </p>
            <DirectoryEntityFields
              label={t("组织字段映射")}
              entity={settings.organization}
              enabled={draft.enabled}
              onChange={(organization) => edit({ organization })}
            />
            <div className="flex flex-wrap items-center gap-3">
              <Button type="submit">{t("保存目录配置")}</Button>
              {saved && (
                <p
                  role="status"
                  className="text-sm text-muted-foreground"
                >
                  {t("已保存，下次使用此身份来源登录时生效。")}
                </p>
              )}
              {error && <ErrorState error={error} />}
            </div>
          </fieldset>
        </form>
      </CardContent>
    </Card>
  );
}

export function OIDCDirectorySettings({ refresh }: { refresh: number }) {
  useTranslation();
  const { data, error, loading } = useData<List<Provider>>(providerPath, refresh);
  return (
    <section
      className="mb-8 space-y-4"
      aria-labelledby="oidc-directory-heading"
    >
      <div className="space-y-1">
        <h2
          id="oidc-directory-heading"
          className="text-base font-medium"
        >
          {t("OIDC 目录同步")}
        </h2>
        <p className="text-sm text-muted-foreground">
          {t("配置各身份来源使用的组织字段，以及用户登录时是否自动建组织和加入。")}
        </p>
      </div>
      {loading && <Loading />}
      {error && <ErrorState error={error} />}
      {data?.items.map((provider) => (
        <ProviderSettings
          key={provider.id + ":" + provider.directory_sync.revision}
          provider={provider}
        />
      ))}
      {data?.items.length === 0 && (
        <p className="text-sm text-muted-foreground">{t("尚未配置 OIDC Provider")}</p>
      )}
    </section>
  );
}
