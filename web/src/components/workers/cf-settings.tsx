import { useEffect, useState } from "react";
import { api } from "@/lib/api";
import { cloudflare } from "@/lib/cloudflare";
import { errorMessage, t } from "@/lib/i18n";
import type { Environment } from "@/lib/workers";
import { Field } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";

type Settings = { tags: string[]; observability: { enabled: boolean; head_sampling_rate: number } };
function settingsDraft(settings: Settings) {
  return {
    tags: settings.tags.join("\n"),
    enabled: settings.observability.enabled,
    rate: String(settings.observability.head_sampling_rate),
  };
}

export function ScriptSettings({
  endpoint,
  notify,
}: {
  endpoint: string;
  notify: (msg: string) => void;
}) {
  const [open, setOpen] = useState(false);
  const [draft, setDraft] = useState<ReturnType<typeof settingsDraft>>();
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  useEffect(() => {
    if (!open) return;
    const controller = new AbortController();
    setError("");
    setDraft(undefined);
    void cloudflare<Settings>(endpoint, "GET", undefined, controller.signal)
      .then((value) => {
        if (!controller.signal.aborted) setDraft(settingsDraft(value));
      })
      .catch((e) => {
        if (!controller.signal.aborted) setError(errorMessage(e));
      });
    return () => controller.abort();
  }, [endpoint, open]);
  async function save() {
    if (!draft || busy) return;
    const tags = draft.tags
      .split("\n")
      .map((tag) => tag.trim())
      .filter(Boolean);
    const observability = {
      enabled: draft.enabled,
      head_sampling_rate: Number(draft.rate),
    };
    setBusy(true);
    setError("");
    try {
      const updated = await cloudflare<Settings>(endpoint, "PATCH", { tags, observability });
      setDraft(settingsDraft(updated));
      notify(t("已更新脚本设置。"));
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setBusy(false);
    }
  }
  return (
    <details
      className="rounded-lg border p-4"
      onToggle={(e) => setOpen(e.currentTarget.open)}
    >
      <summary className="cursor-pointer text-sm font-medium">{t("脚本标签与日志采样")}</summary>
      {error && (
        <p
          role="alert"
          className="mt-2 text-sm text-destructive"
        >
          {error}
        </p>
      )}
      {open && draft && (
        <form
          className="mt-4 grid max-w-lg gap-4"
          onSubmit={(e) => {
            e.preventDefault();
            void save();
          }}
        >
          <p className="text-sm text-muted-foreground">
            {t("立即应用到此 Worker 的所有环境，回滚版本不会恢复这些设置。")}
          </p>
          <Field label={t("脚本标签（每行一个）")}>
            <textarea
              name="tags"
              rows={3}
              disabled={busy}
              value={draft.tags}
              onChange={(e) => setDraft({ ...draft, tags: e.target.value })}
              className="w-full rounded-md border bg-background px-3 py-2 text-sm"
            />
          </Field>
          <label className="flex items-center gap-2 text-sm">
            <input
              type="checkbox"
              name="enabled"
              disabled={busy}
              checked={draft.enabled}
              onChange={(e) => setDraft({ ...draft, enabled: e.target.checked })}
            />
            {t("采集 Worker 日志")}
          </label>
          <Field label={t("日志采样率（0 到 1）")}>
            <Input
              name="rate"
              type="number"
              min={0}
              max={1}
              step="any"
              required
              disabled={busy}
              value={draft.rate}
              onChange={(e) => setDraft({ ...draft, rate: e.target.value })}
            />
          </Field>
          <div>
            <Button disabled={busy}>{t("保存脚本设置")}</Button>
          </div>
        </form>
      )}
    </details>
  );
}

type Row = {
  name: string;
  service: string;
  environment: string;
  entrypoint: string;
  version_id: string;
  worker_id?: string;
};
export function serviceRows(env: Environment): Row[] {
  return Object.entries(env.service_bindings ?? {}).map(([name, b]) => ({
    name,
    service: b.service ?? "",
    worker_id: b.worker_id,
    environment: b.environment,
    entrypoint: b.entrypoint ?? "",
    version_id: b.version_id ?? "",
  }));
}
export function servicePayload(rows: Row[]) {
  const names = new Set<string>();
  for (const row of rows) {
    if (!row.name || (!row.service && !row.worker_id) || names.has(row.name))
      throw new Error(t("请填写唯一的绑定名称和目标 Worker。"));
    names.add(row.name);
  }
  return Object.fromEntries(rows.map(({ name, ...row }) => [name, row]));
}
export function ServiceEditor({
  rows,
  change,
  save,
  disabled,
}: {
  rows: Row[];
  change: (rows: Row[]) => void;
  save: () => void;
  disabled: boolean;
}) {
  const fields = [
    ["name", t("绑定名称")],
    ["service", t("目标 Worker")],
    ["environment", t("目标环境")],
    ["entrypoint", t("HTTP 入口")],
    ["version_id", t("固定版本 ID（可选）")],
  ] as const;
  return (
    <section
      aria-label={t("服务绑定")}
      className="grid gap-3 border-t pt-4"
    >
      <h3 className="text-sm font-medium">{t("服务绑定")}</h3>
      <p className="text-xs text-muted-foreground">
        {t("入口留空时调用默认 fetch。保存会替换此环境的服务绑定，发布后生效。")}
      </p>
      {rows.map((row, i) => (
        <div
          key={i}
          className="grid gap-3 rounded-lg border p-3 sm:grid-cols-2 xl:grid-cols-3"
        >
          {fields.map(([key, label]) => (
            <Field
              key={key}
              label={label}
            >
              <Input
                disabled={disabled}
                placeholder={key === "entrypoint" ? "default" : undefined}
                value={row[key]}
                onChange={(e) =>
                  change(
                    rows.map((v, j) =>
                      j === i
                        ? {
                            ...v,
                            [key]: e.target.value.trim(),
                            worker_id: key === "service" ? undefined : v.worker_id,
                          }
                        : v,
                    ),
                  )
                }
              />
            </Field>
          ))}
          <div className="self-end">
            <Button
              variant="outline"
              disabled={disabled}
              onClick={() => change(rows.filter((_, j) => j !== i))}
            >
              {t("移除")}
            </Button>
          </div>
        </div>
      ))}
      <div className="flex flex-wrap gap-2">
        <Button
          variant="outline"
          disabled={disabled || rows.length >= 16}
          onClick={() =>
            change([
              ...rows,
              { name: "", service: "", environment: "production", entrypoint: "", version_id: "" },
            ])
          }
        >
          {t("添加服务绑定")}
        </Button>
        <Button
          disabled={disabled}
          onClick={save}
        >
          {t("保存服务绑定")}
        </Button>
      </div>
    </section>
  );
}

type Report = {
  ready: boolean;
  checks: {
    kind: string;
    name: string;
    entrypoint?: string;
    status: "matched" | "mismatch" | "manual" | "missing" | "unsupported";
  }[];
};
export function BuildPreflight({
  base,
  build,
  environment,
  busy,
  disabled,
  submit,
}: {
  base: string;
  build: string;
  environment: string;
  busy: boolean;
  disabled: boolean;
  submit: () => void;
}) {
  const [report, setReport] = useState<Report>();
  const [error, setError] = useState("");
  const [attempt, retry] = useState(0);
  useEffect(() => {
    const controller = new AbortController();
    setError("");
    void api<Report>(
      base +
        "/builds/" +
        encodeURIComponent(build) +
        "/preflight?environment=" +
        encodeURIComponent(environment),
      "GET",
      undefined,
      controller.signal,
    )
      .then((r) => {
        if (!controller.signal.aborted) setReport(r);
      })
      .catch((e) => {
        if (!controller.signal.aborted) setError(errorMessage(e));
      });
    return () => controller.abort();
  }, [attempt, base, build, environment]);
  const labels = {
    matched: t("已匹配"),
    manual: t("请核对环境映射"),
    missing: t("缺少绑定"),
    mismatch: t("服务入口不匹配"),
    unsupported: t("暂不支持"),
  };
  return (
    <>
      <section
        className="grid gap-2 rounded-md border p-3 text-sm"
        aria-live="polite"
      >
        <h4 className="font-medium">{t("Wrangler 配置预检")}</h4>
        {error ? (
          <div
            role="alert"
            className="text-destructive"
          >
            {error}{" "}
            <Button
              variant="outline"
              onClick={() => retry((n) => n + 1)}
            >
              {t("重试")}
            </Button>
          </div>
        ) : !report ? (
          <p>{t("检查中…")}</p>
        ) : report.checks.length === 0 ? (
          <p className="text-muted-foreground">{t("此构建未声明绑定要求。")}</p>
        ) : (
          <ul className="max-h-44 overflow-auto">
            {report.checks.map((check, i) => (
              <li
                className="flex justify-between gap-2 py-1"
                key={i}
              >
                <code className="break-all">
                  {check.kind}.{check.name}
                  {check.entrypoint && ` → ${check.entrypoint}`}
                </code>
                <span
                  className={
                    check.status !== "matched" && check.status !== "manual"
                      ? "shrink-0 text-destructive"
                      : "shrink-0 text-muted-foreground"
                  }
                >
                  {labels[check.status]}
                </span>
              </li>
            ))}
          </ul>
        )}
      </section>
      <Button
        disabled={busy || disabled || !report?.ready}
        onClick={submit}
      >
        {busy ? t("提交中…") : t("确认发布")}
      </Button>
    </>
  );
}
