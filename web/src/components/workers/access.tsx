import { useEffect, useState } from "react";
import { Copy, Download, RefreshCw, ShieldCheck } from "lucide-react";
import { api, APIError } from "@/lib/api";
import { t, errorMessage } from "@/lib/i18n";
import { nextWorkerPollDelay } from "@/lib/worker-polling";
import {
  accessDraft,
  accessDraftValid,
  accessPayload,
  type AccessView,
  type AccessPolicy,
  type ServiceToken,
} from "@/lib/worker-access";
import { Field, SelectField } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { Badge } from "@/components/ui/badge";
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
  DialogDescription,
} from "@/components/ui/dialog";
import { AccessRules } from "./access-rules";

type Props = { path: string; environment: string; notify: (message: string) => void };
type Confirmation = { title: string; description: string; submit: () => Promise<void> };

function CopyValue({
  name,
  value,
  notify,
}: {
  name: string;
  value: string;
  notify: Props["notify"];
}) {
  return (
    <div className="flex min-w-0 items-center gap-2">
      <div className="min-w-0 flex-1">
        <div className="mb-1 text-xs text-muted-foreground">{name}</div>
        <code className="block break-all text-xs">{value}</code>
      </div>
      <Button
        variant="outline"
        size="icon-sm"
        aria-label={t("复制 {{name}}", { name })}
        onClick={async () => {
          try {
            await navigator.clipboard.writeText(value);
            notify(t("已复制"));
          } catch {
            notify(t("复制失败，请手动复制。"));
          }
        }}
      >
        <Copy />
      </Button>
    </div>
  );
}

function AccessStatus({ view }: { view: AccessView }) {
  const p = view.propagation;
  if (!p) return null;
  if (p.state === "unknown" || !p.total)
    return <Badge variant="outline">{t("同步状态未知")}</Badge>;
  if (p.rejected) return <Badge variant="destructive">{t("有节点拒绝策略")}</Badge>;
  return (
    <Badge variant={p.state === "current" ? "secondary" : "outline"}>
      {p.state === "current"
        ? t("已生效")
        : t("生效中 · 已同步 {{applied}} / {{total}}", { applied: p.applied, total: p.total })}
    </Badge>
  );
}

function AccessSettings({
  view,
  draft,
  change,
  disabled,
}: {
  view: AccessView;
  draft: AccessPolicy;
  change: (draft: AccessPolicy) => void;
  disabled: boolean;
}) {
  const mode = draft.mode;
  const modes = [
    ["public", t("公开"), t("允许任何访客访问")],
    ["authenticated", t("登录可访问"), t("允许通过所选身份源登录的访客")],
    ["restricted", t("指定规则"), t("仅允许符合规则的访客")],
  ] as const;
  const count = (mode === "restricted" ? draft.allow.length : 0) + draft.exclude.length;
  const full = count >= view.max_rules_per_policy;
  const providers = draft.providers;
  function toggle(field: "providers" | "identity_fields", value: string) {
    const list = draft[field];
    change({
      ...draft,
      [field]: list.includes(value) ? list.filter((v) => v !== value) : [...list, value],
    });
  }
  return (
    <fieldset
      disabled={disabled}
      className="grid min-w-0 gap-5"
    >
      <legend className="mb-3 font-medium">{t("访问模式")}</legend>
      <div className="grid gap-2 md:grid-cols-3">
        {modes.map(([value, title, description]) => (
          <label
            key={value}
            className="flex items-start gap-2 rounded-lg border p-3 has-checked:border-primary has-checked:bg-primary/5"
          >
            <input
              className="mt-1 accent-primary"
              type="radio"
              name="access-mode"
              value={value}
              checked={mode === value}
              onChange={() =>
                change({
                  ...draft,
                  mode: value,
                  providers:
                    !providers.length && view.available_providers.length === 1
                      ? [...view.available_providers]
                      : providers,
                  identity_delivery:
                    mode === "public" && draft.identity_delivery === "none"
                      ? "headers"
                      : draft.identity_delivery,
                })
              }
            />
            <span>
              <span className="block font-medium">{title}</span>
              <span className="mt-1 block text-xs text-muted-foreground">{description}</span>
            </span>
          </label>
        ))}
      </div>
      {mode !== "public" && (
        <>
          <div className="flex flex-wrap items-start justify-between gap-4">
            <fieldset className="grid gap-2">
              <legend className="mb-2 font-medium">{t("身份源")}</legend>
              <div className="flex flex-wrap gap-4">
                {[...new Set([...view.available_providers, ...providers])].map((id) => (
                  <label
                    key={id}
                    className="flex items-center gap-2"
                  >
                    <input
                      type="checkbox"
                      className="accent-primary"
                      checked={providers.includes(id)}
                      onChange={() => toggle("providers", id)}
                    />
                    {id}{" "}
                    {!view.available_providers.includes(id) &&
                      t("当前身份源已失效，请移除或重新选择。")}
                  </label>
                ))}
              </div>
            </fieldset>
            <SelectField
              label={t("会话有效期")}
              value={draft.session_duration}
              onChange={(session_duration) => change({ ...draft, session_duration })}
            >
              {[...new Set(["15m", "1h", "8h", "24h", "72h", "168h", draft.session_duration])].map(
                (d) => (
                  <option key={d}>{d}</option>
                ),
              )}
            </SelectField>
          </div>
          <div className="flex flex-wrap items-center justify-between gap-2 border-t pt-4">
            <h3 className="font-medium">{t("访客规则")}</h3>
            <span className="text-xs text-muted-foreground">
              {count} / {view.max_rules_per_policy}
            </span>
          </div>
          {mode === "restricted" && (
            <AccessRules
              title={t("允许规则")}
              description={t("满足任意一条即可进入。列表为空时，所有访客都将被拒绝。")}
              view={view}
              providers={providers}
              full={full}
              rules={draft.allow}
              change={(allow) => change({ ...draft, allow })}
            />
          )}
          <AccessRules
            title={t("排除规则")}
            description={t("优先于允许规则。满足任意一条的访客都将被拒绝。")}
            view={view}
            providers={providers}
            full={full}
            rules={draft.exclude}
            change={(exclude) => change({ ...draft, exclude })}
          />
          <Field
            label={t("放行路径")}
            hint={t("每行一条。放行路径跳过登录，不传递身份，业务必须自行校验令牌或签名。")}
          >
            <Textarea
              aria-label={t("放行路径")}
              className="font-mono text-xs"
              placeholder={"/healthz\n/webhook/*"}
              value={draft.bypass_paths.join("\n")}
              onChange={(e) => change({ ...draft, bypass_paths: e.target.value.split("\n") })}
            />
          </Field>
          <details className="min-w-0 rounded-lg border p-4">
            <summary className="cursor-pointer font-medium">{t("开发者集成")}</summary>
            <div className="mt-4 grid min-w-0 gap-3">
              <SelectField
                label={t("身份传递方式")}
                value={draft.identity_delivery}
                onChange={(identity_delivery) => change({ ...draft, identity_delivery })}
              >
                <option value="none">{t("仅门禁")}</option>
                <option value="headers">{t("身份请求头")}</option>
                <option value="signed_jwt">{t("身份请求头和签名 JWT")}</option>
              </SelectField>
              {draft.identity_delivery !== "none" && (
                <>
                  <p className="text-xs text-muted-foreground">
                    {t("默认传递稳定标识。组信息仅可通过 get-identity 获取。")}
                  </p>
                  <div className="flex flex-wrap gap-4">
                    {["user_id", "email", "groups"].map((id) => (
                      <label
                        key={id}
                        className="flex items-center gap-2"
                      >
                        <input
                          type="checkbox"
                          className="accent-primary"
                          checked={draft.identity_fields.includes(id)}
                          onChange={() => toggle("identity_fields", id)}
                        />
                        {id}
                      </label>
                    ))}
                  </div>
                </>
              )}
            </div>
          </details>
        </>
      )}
    </fieldset>
  );
}

export function AccessPanel({ path, environment, notify }: Props) {
  const [view, setView] = useState<AccessView>();
  const [draft, setDraft] = useState<AccessPolicy>();
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [confirmation, setConfirmation] = useState<Confirmation>();
  const [secret, setSecret] = useState<ServiceToken & { client_secret: string }>();
  const [name, setName] = useState("");
  const [lifetime, setLifetime] = useState("24");
  const [refresh, setRefresh] = useState(0);

  useEffect(() => {
    const controller = new AbortController();
    setError("");
    api<AccessView>(path, "GET", undefined, controller.signal)
      .then((result) => {
        if (controller.signal.aborted) return;
        setView(result);
        setDraft(accessDraft(result));
      })
      .catch((e) => {
        if (!controller.signal.aborted)
          setError(
            e instanceof APIError && e.code === "ACCESS_ENVIRONMENT_NOT_READY"
              ? t("请先在路由与域名中选择 Worker 网络，或运行 krun workers network set。")
              : errorMessage(e),
          );
      });
    return () => controller.abort();
  }, [path, refresh]);

  useEffect(() => {
    if (!view?.enabled || !view.propagation || view.propagation.state === "current" || busy) return;
    const controller = new AbortController();
    let failures = 0;
    let timer: ReturnType<typeof setTimeout>;
    async function poll() {
      try {
        const result = await api<AccessView>(path, "GET", undefined, controller.signal);
        if (controller.signal.aborted) return;
        setView(result);
        failures = 0;
        if (result.propagation?.state === "current") return;
      } catch (e) {
        if (controller.signal.aborted) return;
        if (e instanceof APIError && [401, 403, 404].includes(e.status)) {
          setView(undefined);
          setError(errorMessage(e));
          return;
        }
        failures++;
      }
      timer = setTimeout(
        poll,
        nextWorkerPollDelay(view?.propagation?.state === "pending", failures),
      );
    }
    timer = setTimeout(poll, nextWorkerPollDelay(view.propagation.state === "pending", 0));
    return () => {
      controller.abort();
      clearTimeout(timer);
    };
  }, [path, busy, view?.enabled, view?.propagation?.state]);

  function reload() {
    setView(undefined);
    setDraft(undefined);
    setRefresh((v) => v + 1);
  }

  async function run(task: () => Promise<void>) {
    setBusy(true);
    setError("");
    setConfirmation(undefined);
    try {
      await task();
    } catch (e) {
      setError(
        e instanceof APIError && e.code === "ACCESS_VERSION_CONFLICT"
          ? t("策略已变化。请先记录草稿，再加载最新配置。")
          : errorMessage(e),
      );
    } finally {
      setBusy(false);
    }
  }

  async function write(suffix: string, method: string, input?: unknown) {
    const result = await api<AccessView>(path + suffix, method, input);
    setView(result);
    setDraft(accessDraft(result));
    notify(t("操作成功"));
  }
  async function createToken() {
    const created = await api<ServiceToken & { client_secret: string }>(
      path + "/service-tokens",
      "POST",
      {
        name: name.trim(),
        expires_at: new Date(Date.now() + Number(lifetime) * 3600000).toISOString(),
      },
    );
    setName("");
    setSecret(created);
    reload();
  }
  async function exportAudit() {
    const events = await api(path + "/audit");
    const url = URL.createObjectURL(
      new Blob([JSON.stringify(events, null, 2)], { type: "application/json" }),
    );
    const link = document.createElement("a");
    link.href = url;
    link.download = "krun-access-audit.json";
    link.click();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
  }
  const secretDialog = (
    <Dialog
      open={!!secret}
      onOpenChange={(open) => {
        if (!open) setSecret(undefined);
      }}
    >
      <DialogContent className="max-h-[85dvh] min-w-0 overflow-y-auto">
        <DialogHeader>
          <DialogTitle>{t("服务令牌已创建")}</DialogTitle>
          <DialogDescription>{t("密钥仅展示一次。请立即保存到密钥管理工具。")}</DialogDescription>
        </DialogHeader>
        {secret && (
          <>
            <CopyValue
              name="CF-Access-Client-Id"
              value={secret.client_id}
              notify={notify}
            />
            <CopyValue
              name="CF-Access-Client-Secret"
              value={secret.client_secret}
              notify={notify}
            />
          </>
        )}
      </DialogContent>
    </Dialog>
  );
  if (!view || !draft)
    return (
      <div className="grid justify-items-start gap-3 text-sm">
        {secretDialog}
        {error ? (
          <>
            <p role="alert">{error}</p>
            <Button
              variant="outline"
              onClick={reload}
            >
              {t("重试")}
            </Button>
          </>
        ) : (
          t("加载中…")
        )}
      </div>
    );
  if (!view.enabled)
    return (
      <p className="text-sm text-muted-foreground">
        {t("平台尚未启用 Krun Access，请联系管理员。")}
      </p>
    );
  const stale = draft.policy_version !== view.policy_version;
  const dirty = stale || JSON.stringify(draft) !== JSON.stringify(accessDraft(view));
  const blocked = busy || dirty;
  function save() {
    if (!draft || !view) return;
    const policy = accessPayload(draft);
    const submit = () => write("", "PUT", policy);
    if (policy.mode === "public" && view.mode !== "public") {
      setConfirmation({
        title: t("将环境设为公开？"),
        description: t("任何人都能访问此环境。保存后将清除访客规则和放行路径。"),
        submit,
      });
    } else if (policy.mode === "authenticated" && view.mode === "restricted") {
      setConfirmation({
        title: t("允许所有已登录访客？"),
        description: t("切换后将清除允许规则，所选身份源中未被排除的访客都能访问。"),
        submit,
      });
    } else {
      void run(submit);
    }
  }
  return (
    <div className="grid min-w-0 gap-5 text-sm">
      {secretDialog}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex flex-wrap items-center gap-2">
          <ShieldCheck size={18} />
          <h3 className="font-semibold">
            {t("访问控制")} · {environment}
          </h3>
          <Badge variant="outline">v{view.policy_version}</Badge>
          <AccessStatus view={view} />
        </div>
        <div className="flex flex-wrap gap-2">
          <Button
            variant="outline"
            size="sm"
            disabled={busy}
            onClick={reload}
          >
            <RefreshCw />
            {t("加载最新配置")}
          </Button>
          <Button
            variant="outline"
            size="sm"
            disabled={busy}
            onClick={() => void run(exportAudit)}
          >
            <Download />
            {t("导出访问审计")}
          </Button>
        </div>
      </div>
      <div className="flex flex-wrap items-center gap-2 text-xs">
        <span className="text-muted-foreground">{t("受影响域名")}</span>
        {view.domains?.length
          ? view.domains.map((host) => (
              <code
                key={host}
                className="break-all rounded bg-muted px-2 py-1"
              >
                {host}
              </code>
            ))
          : t("未绑定域名")}
      </div>
      {!view.can_manage && (
        <p className="text-muted-foreground">{t("你只能查看此环境的访问控制配置。")}</p>
      )}
      <AccessSettings
        view={view}
        draft={draft}
        change={setDraft}
        disabled={busy || !view.can_manage}
      />
      {draft.mode !== "public" && view.aud && (
        <details className="min-w-0">
          <summary className="cursor-pointer font-medium">{t("验签配置")}</summary>
          <div className="mt-3 grid min-w-0 gap-3 rounded-md bg-muted p-4">
            <CopyValue
              name="ACCESS_ISSUER"
              value={view.issuer}
              notify={notify}
            />
            <CopyValue
              name="ACCESS_AUD"
              value={view.aud}
              notify={notify}
            />
            <CopyValue
              name="ACCESS_JWKS_URL"
              value={view.jwks_url}
              notify={notify}
            />
          </div>
        </details>
      )}
      {(error || stale) && (
        <p
          role="alert"
          className="text-destructive"
        >
          {error || t("策略已变化。请先记录草稿，再加载最新配置。")}
        </p>
      )}
      {view.can_manage && (
        <div className="flex flex-wrap items-center gap-3">
          <Button
            disabled={busy || !dirty || !accessDraftValid(view, draft)}
            onClick={save}
          >
            {t("保存访问策略")}
          </Button>
          {dirty && (
            <p className="text-xs text-muted-foreground">
              {accessDraftValid(view, draft)
                ? t("保存或重新加载策略后，才能管理会话和服务令牌。")
                : t("保存前请检查身份源与访客规则。")}
            </p>
          )}
        </div>
      )}
      {view.mode !== "public" && view.can_manage && (
        <>
          <div className="flex flex-wrap items-center justify-between gap-3 border-t pt-4">
            <h4 className="font-medium">{t("当前环境的访客会话")}</h4>
            <div className="flex flex-wrap gap-2">
              {["revoke", "reauthenticate"].map((mode) => {
                const title = mode === "revoke" ? t("刷新访问凭据") : t("强制重新认证");
                const description =
                  mode === "revoke"
                    ? t("访客下次访问时将重新检查权限，可复用已有登录。")
                    : t("此环境的访客需要在身份源重新登录。");
                return (
                  <Button
                    variant="outline"
                    key={mode}
                    disabled={blocked}
                    onClick={() =>
                      setConfirmation({
                        title,
                        description,
                        submit: () => write("/revoke", "POST", { mode }),
                      })
                    }
                  >
                    {title}
                  </Button>
                );
              })}
            </div>
          </div>
        </>
      )}
      {view.can_manage && (view.mode !== "public" || !!view.service_tokens?.length) && (
        <>
          <section
            aria-label={t("服务令牌")}
            className="grid min-w-0 gap-3 border-t pt-4"
          >
            <h4 className="font-medium">{t("服务令牌")}</h4>
            {view.mode === "public" ? (
              <p className="text-xs text-muted-foreground">
                {t("再次启用保护时，未过期的服务令牌仍可使用。")}
              </p>
            ) : (
              <>
                <p className="text-xs text-muted-foreground">
                  {t("用于机器和 CI，无需交互登录。令牌持有者可直接访问此环境。")}
                </p>
                <div className="grid min-w-0 items-end gap-3 sm:grid-cols-[1fr_10rem_auto]">
                  <Field label={t("令牌名称")}>
                    <Input
                      value={name}
                      disabled={blocked}
                      onChange={(e) => setName(e.target.value)}
                      placeholder="deploy-ci"
                    />
                  </Field>
                  <SelectField
                    label={t("有效期")}
                    value={lifetime}
                    disabled={blocked}
                    onChange={setLifetime}
                  >
                    {["1", "24", "168", "720"].map((h) => (
                      <option
                        key={h}
                        value={h}
                      >
                        {h}h
                      </option>
                    ))}
                  </SelectField>
                  <Button
                    variant="outline"
                    disabled={blocked || !name.trim()}
                    onClick={() => void run(createToken)}
                  >
                    {t("创建服务令牌")}
                  </Button>
                </div>
              </>
            )}
            {(view.service_tokens ?? []).map((token) => {
              const expired = !!token.revoked_at || Date.parse(token.expires_at) <= Date.now();
              return (
                <div
                  key={token.client_id}
                  className="flex min-w-0 flex-wrap items-center justify-between gap-2 rounded-md border p-3"
                >
                  <div className="min-w-0 break-all">
                    {token.name} · <code>{token.client_id}</code>
                    <p className="mt-1 text-xs text-muted-foreground">
                      {token.revoked_at ? t("已撤销") : t("到期时间")} ·{" "}
                      {new Date(token.revoked_at || token.expires_at).toLocaleString()}
                    </p>
                  </div>
                  {!expired && (
                    <Button
                      variant="outline"
                      size="sm"
                      disabled={blocked}
                      onClick={() =>
                        setConfirmation({
                          title: t("撤销服务令牌"),
                          description: t("撤销后，使用 {{name}} 的客户端将无法访问此环境。", {
                            name: token.name,
                          }),
                          submit: () =>
                            write(
                              "/service-tokens/" + encodeURIComponent(token.client_id),
                              "DELETE",
                            ),
                        })
                      }
                    >
                      {t("撤销服务令牌")}
                    </Button>
                  )}
                </div>
              );
            })}
          </section>
        </>
      )}
      <Dialog
        open={!!confirmation}
        onOpenChange={(open) => {
          if (!open) setConfirmation(undefined);
        }}
      >
        <DialogContent className="max-h-[85dvh] overflow-y-auto">
          <DialogHeader>
            <DialogTitle>{confirmation?.title}</DialogTitle>
            <DialogDescription>{confirmation?.description}</DialogDescription>
          </DialogHeader>
          <div className="flex flex-wrap justify-end gap-2">
            <Button
              variant="outline"
              onClick={() => setConfirmation(undefined)}
            >
              {t("取消")}
            </Button>
            <Button
              variant="destructive"
              onClick={() => confirmation && void run(confirmation.submit)}
            >
              {t("确认")}
            </Button>
          </div>
        </DialogContent>
      </Dialog>
    </div>
  );
}
