import { UserPicker } from "./user-picker";
import { useState } from "react";
import { api, type List, type Decision } from "@/lib/api";
import { t, errorMessage } from "@/lib/i18n";
import { adminHref } from "@/lib/platform";
import { workspaceHref } from "@/lib/workspace-resources";
import { Button } from "./ui/button";
import { Input } from "./ui/input";
import { Dialog, DialogContent, DialogHeader, DialogTitle, DialogDescription } from "./ui/dialog";
import { PageHeader, Field, Loading, Empty } from "./common";
import { Confirm, DataTable, ErrorState, useData, usePermissionCatalog } from "./management";
import { labels, formatValue, type PlatformProps, type Row } from "@/lib/platform-fields";
import { useTranslation } from "react-i18next";

const base = "/api/v1/system";
type Transfer = {
  plan_digest: string;
  revision: number;
  blockers: string[];
  source_approver?: string;
  target_approver?: string;
  status: string;
};
export function PlatformDialog({
  row,
  section,
  orgs,
  reload,
  notify,
  close,
  refresh,
}: PlatformProps & { row: Row; close: () => void }) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const id = encodeURIComponent(row.id);
  const transferPath = "/api/v1/workspace-transfers";
  const plan = useData<Transfer>(section === "transfers" ? transferPath + "/" + id : "", refresh);
  async function save(path: string, method: string, input: unknown) {
    if (busy) return;
    setBusy(true);
    setError("");
    try {
      await api(path, method, input);
      close();
      notify(t("已保存。"));
      reload();
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setBusy(false);
    }
  }
  function approve(side: string) {
    const execute = side === "execute";
    return save(transferPath + "/" + id + (execute ? "/execute" : "/approvals"), "POST", {
      expected_revision: plan.data?.revision,
      plan_digest: plan.data?.plan_digest,
      side: execute ? undefined : side,
    });
  }
  const active = row.status === "active";
  return (
    <Dialog
      open
      onOpenChange={(v) => {
        if (!v && !busy) close();
      }}
    >
      <DialogContent className="max-h-[88dvh] overflow-auto sm:max-w-xl">
        <DialogHeader>
          <DialogTitle className="break-all pr-6">{String(row.name || row.id)}</DialogTitle>
          <DialogDescription className="break-all">{row.id}</DialogDescription>
        </DialogHeader>
        <dl className="grid min-w-0 grid-cols-[minmax(5rem,auto)_minmax(0,1fr)] gap-x-5 gap-y-2 text-sm">
          {Object.entries(row)
            .filter(([key]) => !["id", "name"].includes(key))
            .map(([key, value]) => (
              <div
                className="contents"
                key={key}
              >
                <dt className="text-muted-foreground">{t(labels[key] || key)}</dt>
                <dd className="break-all">{formatValue(key, value)}</dd>
              </div>
            ))}
        </dl>
        <div className="flex flex-wrap gap-2 border-t pt-3">
          <Button
            variant="outline"
            size="sm"
            asChild
          >
            <a
              href={adminHref(
                "audit",
                section === "users" ? { actor: row.id } : { resource: row.id },
              )}
            >
              {t("审计记录")}
            </a>
          </Button>
          {section === "users" && (
            <>
              <Button
                variant="outline"
                size="sm"
                asChild
              >
                <a href={adminHref("keys", { q: row.id })}>{t("API 密钥")}</a>
              </Button>
              <Button
                variant="outline"
                size="sm"
                asChild
              >
                <a href={adminHref("diagnose", { user_id: row.id })}>{t("权限诊断")}</a>
              </Button>
              <Confirm
                label={t(active ? "停用" : "启用")}
                disabled={busy}
                description={
                  String(row.name || row.id) +
                  " · " +
                  row.id +
                  " · " +
                  (active
                    ? t("停用后已有会话会失效，用户的密钥将无法访问资源。")
                    : t("确认恢复账号访问权限？"))
                }
                onConfirm={() =>
                  save(base + "/users/" + id, "PATCH", { status: active ? "disabled" : "active" })
                }
              />
            </>
          )}
          {section === "spaces" && (
            <Button
              size="sm"
              asChild
            >
              <a href={workspaceHref(String(row.organization_id), undefined, { account: row.id })}>
                {t("工作空间")}
              </a>
            </Button>
          )}
          {section === "orgs" && (
            <Button
              size="sm"
              asChild
            >
              <a href={adminHref("usage", { q: row.id })}>{t("设置配额")}</a>
            </Button>
          )}
        </div>
        {section === "usage" && (
          <form
            className="grid gap-3"
            onSubmit={(e) => {
              e.preventDefault();
              const data = new FormData(e.currentTarget);
              void save(base + "/limits/" + id, "PUT", {
                workers: Number(data.get("worker_limit")),
                buckets: Number(data.get("bucket_limit")),
                active_builds: Number(data.get("build_limit")),
                artifact_bytes: Number(data.get("byte_limit")),
                revision: row.revision,
              });
            }}
          >
            <p className="text-sm text-muted-foreground">
              {t("0 表示不限。降低配额仅限制新增，不删除现有资源。")}
            </p>
            {["worker_limit", "bucket_limit", "build_limit", "byte_limit"].map((key) => (
              <Field
                key={key}
                label={t(labels[key])}
              >
                <Input
                  type="number"
                  min={0}
                  max={key === "byte_limit" ? Number.MAX_SAFE_INTEGER : 1e9}
                  required
                  name={key}
                  defaultValue={Number(row[key])}
                />
              </Field>
            ))}
            <Button disabled={busy}>{t("保存配额")}</Button>
          </form>
        )}
        {section === "spaces" && (
          <form
            className="grid gap-3"
            onSubmit={(e) => {
              e.preventDefault();
              void save(transferPath, "POST", {
                workspace_id: row.id,
                source_organization_id: row.organization_id,
                target_organization_id: new FormData(e.currentTarget).get("target"),
              });
            }}
          >
            <select
              className="rounded-md border bg-background p-2"
              name="target"
              aria-label={t("目标组织")}
              required
              defaultValue=""
            >
              <option
                value=""
                disabled
              >
                {t("目标组织")}
              </option>
              {orgs
                .filter((o) => o.id !== row.organization_id)
                .map((o) => (
                  <option
                    key={o.id}
                    value={o.id}
                  >
                    {o.name} · {o.id}
                  </option>
                ))}
            </select>
            <Button
              variant="outline"
              disabled={busy}
            >
              {t("创建迁移计划")}
            </Button>
            <a
              className="text-sm text-primary"
              href={adminHref("transfers", { q: row.id })}
            >
              {t("工作空间迁移")} ↗
            </a>
          </form>
        )}
        {plan.error && <ErrorState error={plan.error} />}
        {plan.data?.status === "planned" && (
          <div className="flex flex-wrap gap-2">
            <p className="w-full break-all text-sm text-destructive">
              {plan.data.blockers?.join(" · ")}
            </p>
            {!plan.data.source_approver && (
              <Button
                disabled={busy}
                onClick={() => approve("source")}
              >
                {t("源组织批准")}
              </Button>
            )}
            {!plan.data.target_approver && (
              <Button
                disabled={busy}
                onClick={() => approve("target")}
              >
                {t("目标组织批准")}
              </Button>
            )}
            <Confirm
              disabled={
                busy ||
                !!plan.data.blockers?.length ||
                !plan.data.source_approver ||
                !plan.data.target_approver
              }
              label={t("执行迁移")}
              description={t("迁移会改变继承权限，并使工作空间机器密钥和待处理邀请失效。")}
              onConfirm={() => approve("execute")}
            />
          </div>
        )}
        {error && <ErrorState error={error} />}
      </DialogContent>
    </Dialog>
  );
}

export function Diagnose() {
  const [user, setUser] = useState(() => new URLSearchParams(location.search).get("user_id") || "");
  useTranslation();
  const [kind, setKind] = useState("organization");
  const [busy, setBusy] = useState(false);
  const [result, setResult] = useState<Decision>();
  const [error, setError] = useState("");
  const catalog = usePermissionCatalog();
  return (
    <>
      <PageHeader
        title={t("权限诊断")}
        description={t("模拟指定用户的会话授权，不包含 API 密钥的额外限制。")}
      />
      <form
        className="grid max-w-xl gap-4 rounded-xl border bg-card p-5"
        onChange={() => {
          setResult(undefined);
          setError("");
        }}
        onSubmit={async (e) => {
          e.preventDefault();
          const input = Object.fromEntries(new FormData(e.currentTarget));
          setBusy(true);
          setError("");
          setResult(undefined);
          try {
            setResult(await api<Decision>(base + "/diagnose", "POST", input));
          } catch (err) {
            setError(errorMessage(err));
          } finally {
            setBusy(false);
          }
        }}
      >
        <fieldset
          className="grid gap-4"
          disabled={busy}
        >
          <UserPicker
            base={base}
            label={t("用户 ID")}
            name="user_id"
            value={user}
            onChange={(id) => {
              setUser(id);
              setResult(undefined);
            }}
          />
          <Field label={t("资源类型")}>
            <select
              className="rounded-md border bg-background p-2"
              name="resource_kind"
              value={kind}
              onChange={(e) => setKind(e.target.value)}
            >
              {["organization", "workspace", "system", "worker", "api_key", "model"].map((k) => (
                <option key={k}>{k}</option>
              ))}
            </select>
          </Field>
          <Field label={t("资源 ID")}>
            <Input
              key={kind}
              defaultValue={kind === "system" ? "system" : ""}
              name="resource_id"
              required
            />
          </Field>
          <Field label={t("动作")}>
            <select
              className="rounded-md border bg-background p-2"
              name="action"
              required
            >
              {Object.entries(catalog.data?.actions || {})
                .filter(([, kinds]) => kinds.includes(kind))
                .map(([key]) => (
                  <option key={key}>{key}</option>
                ))}
            </select>
          </Field>
          <Field label={t("环境")}>
            <Input
              name="environment"
              defaultValue="global"
              required
            />
          </Field>
          <Button disabled={!catalog.data}>{t("检查权限")}</Button>
        </fieldset>
        {(error || catalog.error) && <ErrorState error={error || catalog.error} />}
        {result && (
          <p
            role="status"
            className="rounded-lg bg-muted p-4"
          >
            {t(result.allowed ? "允许" : "拒绝")} · {result.reason}
          </p>
        )}
      </form>
    </>
  );
}

export function Directory({ reload, refresh, notify }: PlatformProps) {
  useTranslation();
  const providers = useData<List<Row>>(base + "/reports/providers", refresh);
  const mappings = useData<List<Row>>(base + "/directory-mappings", refresh);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  async function save(input: object) {
    setBusy(true);
    setError("");
    try {
      await api(base + "/directory-mappings", "PUT", input);
      reload();
      notify(t("已保存。"));
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setBusy(false);
    }
  }
  return (
    <div className="space-y-5">
      <PageHeader
        title={t("身份目录")}
        description={t("登录来源由 YAML 配置。目录映射决定外部身份对应的本地组织或工作空间。")}
      />
      {[providers, mappings].map((data, i) => (
        <section
          key={i}
          className="space-y-3"
        >
          <h2 className="font-semibold">{t(i ? "目录映射" : "登录来源")}</h2>
          {data.loading ? (
            <Loading />
          ) : data.error ? (
            <ErrorState error={data.error} />
          ) : !data.data?.items.length ? (
            <Empty title={t("暂无匹配记录")} />
          ) : (
            <DataTable
              rows={data.data.items}
              getKey={(r) => JSON.stringify([r.id, r.namespace, r.kind, r.external_id])}
              columns={[
                ...(i
                  ? ["namespace", "kind", "external_id", "target_id", "active", "revision"]
                  : ["name", "source", "type", "claim", "namespace", "enabled"]
                ).map((key) => ({
                  title: t(labels[key]),
                  render: (r: Row) => formatValue(key, r[key]),
                })),
                ...(i
                  ? [
                      {
                        title: t("操作"),
                        render: (r: Row) => (
                          <Confirm
                            label={t(r.active ? "停用" : "启用")}
                            description={t("变更目录映射会影响对应的成员权限。")}
                            disabled={busy}
                            onConfirm={() => save({ ...r, active: !r.active })}
                          />
                        ),
                      },
                    ]
                  : []),
              ]}
            />
          )}
        </section>
      ))}
      <form
        className="grid items-end gap-3 rounded-xl border bg-card p-4 sm:grid-cols-2 xl:grid-cols-5"
        onSubmit={(e) => {
          e.preventDefault();
          void save({
            ...Object.fromEntries(new FormData(e.currentTarget)),
            active: true,
            revision: 0,
          });
        }}
      >
        {["namespace", "external_id", "target_id"].map((key) => (
          <Field
            key={key}
            label={t(labels[key])}
          >
            <Input
              name={key}
              required
            />
          </Field>
        ))}
        <select
          name="kind"
          aria-label={t("资源类型")}
          className="rounded-md border bg-background p-2"
        >
          <option>organization</option>
          <option>workspace</option>
        </select>
        <Button disabled={busy}>{t("绑定目录")}</Button>
      </form>
      {error && <ErrorState error={error} />}
    </div>
  );
}

const infoLabels: Record<string, string> = {
  ready: "控制面接收请求",
  uptime_seconds: "运行时间（秒）",
  database_connections: "数据库连接",
  database_in_use: "使用中连接",
  database_max: "连接池上限",
  workers_configured: "已配置 Workers",
  object_storage_configured: "已配置对象存储",
  metrics_configured: "已配置指标看板",
  logs_configured: "已配置日志看板",
};
export function SystemInfo({ refresh, reload }: PlatformProps) {
  const { data, loading, error } = useData<Record<string, number | boolean>>(
    base + "/reports/info",
    refresh,
  );
  return (
    <>
      <PageHeader
        title={t("系统信息")}
        description={t("当前控制面副本的状态。配置状态不代表外部服务可用。")}
        action={<Button onClick={reload}>{t("刷新")}</Button>}
      />
      {loading ? (
        <Loading />
      ) : error ? (
        <ErrorState error={error} />
      ) : (
        data && (
          <dl className="grid gap-4 sm:grid-cols-2 xl:grid-cols-3">
            {Object.entries(infoLabels).map(([key, title]) => (
              <div
                className="grid gap-2 rounded-lg border bg-card p-5"
                key={key}
              >
                <dt className="text-sm text-muted-foreground">{t(title)}</dt>
                <dd className="font-mono text-lg font-semibold">{formatValue(key, data[key])}</dd>
              </div>
            ))}
          </dl>
        )
      )}
    </>
  );
}
