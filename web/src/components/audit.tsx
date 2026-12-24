import { Input } from "./ui/input";
import { adminHref } from "@/lib/platform";
import { errorMessage, t, locale, credentialLabel } from "@/lib/i18n";
import { useTranslation } from "react-i18next";
import { useEffect, useState } from "react";
import { ChevronLeft, ChevronRight, ChevronsLeft, Download, RefreshCw } from "lucide-react";
import { api, downloadAuditCSV, type AuditPageResponse } from "@/lib/api";
import { Button } from "@/components/ui/button";
import { Badge } from "@/components/ui/badge";
import { Checkbox } from "@/components/ui/checkbox";
import { Empty, Loading, PageHeader, SelectField } from "./common";
import { DataTable, ErrorState, ID } from "./management";

export function AuditPage({ base, refresh }: { base: string; refresh: number }) {
  useTranslation();
  const [limit, setLimit] = useState("50");
  const [cursors, setCursors] = useState([""]);
  const [page, setPage] = useState(0);
  const [redact, setRedact] = useState(true);
  const [exporting, setExporting] = useState(false);
  const [exportError, setExportError] = useState("");
  const [reload, setReload] = useState(0);
  const [result, setResult] = useState<{
    key: string;
    data?: AuditPageResponse;
    error?: string;
  }>({ key: "" });
  const [resetKey, remount] = useState(0);
  const [filters, setFilters] = useState<Record<string, string>>(() => {
    const params = new URLSearchParams(location.search);
    return Object.fromEntries(
      ["actor", "resource", "decision", "from"]
        .filter((k) => params.has(k))
        .map((k) => [k, params.get(k)!]),
    );
  });
  const query = new URLSearchParams({
    ...filters,
    limit,
    ...(cursors[page] ? { cursor: cursors[page] } : {}),
  });
  const path = `${base}/audit?${query}`;
  const requestKey = `${path}@${refresh}:${reload}`;
  const loading = result.key !== requestKey;
  const data = result.data;
  useEffect(() => {
    let active = true;
    api<AuditPageResponse>(path)
      .then((data) => {
        if (active) setResult({ key: requestKey, data });
      })
      .catch((error) => {
        if (active)
          setResult({
            key: requestKey,
            error: errorMessage(error),
          });
      });
    return () => {
      active = false;
    };
  }, [path, requestKey]);
  function reset() {
    setExportError("");
    setCursors([""]);
    setPage(0);
    setReload((value) => value + 1);
  }
  function next() {
    if (!data?.next_cursor || loading) return;
    const history = cursors.slice(0, page + 1);
    // Save the canonical cursor for the first page, so returning to it uses
    // the same snapshot rather than including newly arrived audit records.
    history[page] = data.cursor;
    setCursors([...history, data.next_cursor]);
    setPage((value) => value + 1);
  }
  async function exportCSV() {
    if (!data?.items.length || loading || exporting) return;

    setExportError("");
    setExporting(true);
    try {
      const params = new URLSearchParams({
        ...filters,
        cursor: cursors[0] || data.cursor,
        redact: String(redact),
      });
      const file = await downloadAuditCSV(`${base}/audit/export?${params}`);
      const url = URL.createObjectURL(file);
      const link = document.createElement("a");
      link.href = url;
      link.download = "krun-audit.csv";
      link.click();
      setTimeout(() => URL.revokeObjectURL(url), 1000);
    } catch (error) {
      setExportError(errorMessage(error));
    } finally {
      setExporting(false);
    }
  }

  const start = data?.items.length ? page * Number(limit) + 1 : 0;
  const end = data?.items.length ? page * Number(limit) + data.items.length : 0;
  return (
    <>
      <PageHeader
        title={t("审计记录")}
        description={t("审计记录保留 7 天。")}
        action={
          <div className="flex flex-wrap items-center gap-2">
            <Button
              variant="outline"
              onClick={reset}
              disabled={loading}
            >
              <RefreshCw
                size={15}
                className={loading ? "animate-spin" : ""}
              />
              {t("刷新")}
            </Button>
            <Button
              variant="outline"
              onClick={exportCSV}
              disabled={loading || exporting || !data?.items.length}
            >
              <Download size={15} />
              {exporting ? t("正在导出…") : t("导出 CSV")}
            </Button>
          </div>
        }
      />
      <form
        key={resetKey}
        className="mb-5 grid gap-3 rounded-lg border bg-card p-4 sm:grid-cols-2 xl:grid-cols-4"
        onSubmit={(e) => {
          e.preventDefault();
          const next: Record<string, string> = {};
          for (const [key, value] of new FormData(e.currentTarget)) {
            const raw = String(value).trim();
            if (raw) next[key] = key === "from" || key === "to" ? new Date(raw).toISOString() : raw;
          }
          setFilters(next);
          reset();
        }}
        onReset={() => {
          setFilters({});
          remount((v) => v + 1);
          reset();
        }}
      >
        {Object.entries({
          actor: "主体",
          organization: "组织 ID",
          resource: "资源 ID",
          action: "动作",
          request_id: "请求 ID",
          from: "开始时间",
          to: "结束时间",
        })
          .filter(([k]) => k !== "organization" || base === "/api/v1/system")
          .map(([key, label]) => {
            const date = key === "from" || key === "to";
            const value = filters[key] || "";
            const local =
              date && value && !isNaN(Date.parse(value))
                ? new Date(Date.parse(value) - new Date(value).getTimezoneOffset() * 60000)
                    .toISOString()
                    .slice(0, 16)
                : value;
            return (
              <label
                className="grid gap-1 text-xs text-muted-foreground"
                key={key}
              >
                {t(label)}
                <Input
                  type={date ? "datetime-local" : "text"}
                  className="text-foreground"
                  name={key}
                  defaultValue={local}
                />
              </label>
            );
          })}
        <label className="grid gap-1 text-xs text-muted-foreground">
          {t("决策")}
          <select
            className="rounded-md border bg-background p-2 text-foreground"
            name="decision"
            defaultValue={filters.decision || ""}
          >
            <option value="">{t("全部")}</option>
            <option value="allow">{t("允许")}</option>
            <option value="deny">{t("拒绝")}</option>
          </select>
        </label>
        <label className="flex items-center gap-2 text-sm">
          <input
            type="checkbox"
            name="sensitive"
            value="true"
          />
          {t("仅敏感操作")}
        </label>
        <div className="flex gap-2">
          <Button type="submit">{t("筛选")}</Button>
          <Button
            type="reset"
            variant="outline"
          >
            {t("重置")}
          </Button>
        </div>
      </form>
      <div className="mb-4 flex flex-wrap items-center gap-x-3 gap-y-1">
        <label className="flex items-center gap-2 text-sm font-medium">
          <Checkbox
            checked={redact}
            disabled={exporting}
            aria-describedby="audit-export-description"
            onCheckedChange={(checked) => setRedact(checked === true)}
          />
          {t("脱敏导出")}
        </label>
        <p
          id="audit-export-description"
          className="text-xs text-muted-foreground"
        >
          {t("最多导出 5,000 条记录。开启脱敏后，导出的 ID 将被遮盖。")}
        </p>
      </div>
      {exportError && (
        <div className="mb-4">
          <ErrorState error={exportError} />
        </div>
      )}
      <div className="mb-5 flex flex-wrap items-center gap-3 border-b pb-4">
        <span className="text-xs text-muted-foreground">
          {!loading && data
            ? t("共 {{v0}} 条记录", { v0: data.total.toLocaleString(locale()) })
            : t("正在加载…")}
        </span>
        <div className="ml-auto flex items-center gap-2 text-xs text-muted-foreground">
          <span>{t("每页")}</span>
          <div className="w-24">
            <SelectField
              ariaLabel={t("审计每页条数")}
              value={limit}
              onChange={(value) => {
                setLimit(value);
                reset();
              }}
            >
              {[25, 50, 100, 200, 500].map((size) => (
                <option
                  key={size}
                  value={size}
                >
                  {t("{{count}} 条", { count: size })}
                </option>
              ))}
            </SelectField>
          </div>
        </div>
      </div>
      {loading ? (
        <Loading />
      ) : result.error ? (
        <div className="space-y-3">
          <ErrorState error={result.error} />
          <Button
            variant="outline"
            onClick={reset}
          >
            {t("重新加载首页")}
          </Button>
        </div>
      ) : !data?.items.length ? (
        <Empty
          title={t("没有更多审计记录")}
          description={t("可返回上一页，或刷新查看新记录。")}
        />
      ) : (
        <DataTable
          className="[&_[data-slot=table-container]]:max-h-[max(240px,min(680px,calc(100dvh_-_380px)))] [&_[data-slot=table-header]]:sticky [&_[data-slot=table-header]]:top-0 [&_[data-slot=table-header]]:z-10 [&_[data-slot=table-header]]:bg-card"
          rows={data.items}
          getKey={(entry) => entry.id}
          columns={[
            {
              title: t("时间"),
              render: (entry) => (
                <span className="whitespace-nowrap text-xs">
                  {new Date(entry.time).toLocaleString(locale())}
                </span>
              ),
            },
            {
              title: t("动作"),
              render: (entry) => <code className="text-xs">{entry.action}</code>,
            },
            {
              title: t("主体"),
              render: (entry) => (
                <div>
                  {base === "/api/v1/system" ? (
                    <a
                      className="text-primary"
                      href={adminHref("users", { q: entry.actor })}
                    >
                      {entry.actor}
                    </a>
                  ) : (
                    <ID value={entry.actor} />
                  )}
                  <p className="mt-1 text-[11px] text-muted-foreground">
                    {credentialLabel(entry.credential)}
                  </p>
                </div>
              ),
            },
            {
              title: t("资源"),
              render: (entry) =>
                base === "/api/v1/system" ? (
                  <a
                    className="text-primary"
                    href={adminHref("search", { q: entry.resource })}
                  >
                    {entry.resource}
                  </a>
                ) : (
                  <ID value={entry.resource} />
                ),
            },
            {
              title: t("决策"),
              render: (entry) => (
                <Badge
                  variant="outline"
                  className={
                    entry.allowed
                      ? "border-primary/25 bg-primary/5 font-normal text-primary"
                      : "border-destructive/25 bg-destructive/5 font-normal text-destructive"
                  }
                >
                  {entry.allowed ? t("允许") : t("拒绝")}
                </Badge>
              ),
            },
            {
              title: t("请求"),
              render: (entry) => <ID value={entry.request_id} />,
            },
          ]}
        />
      )}
      <div className="mt-4 flex flex-wrap items-center justify-between gap-3">
        <span className="text-xs text-muted-foreground">
          {!loading && data
            ? t("{{v0}}–{{v1}} / {{v2}} 条", {
                v0: start,
                v1: end,
                v2: data.total.toLocaleString(locale()),
              })
            : t("加载中…")}
        </span>
        <div className="flex items-center gap-2">
          <Button
            variant="outline"
            size="icon-sm"
            aria-label={t("审计首页")}
            disabled={loading || page === 0}
            onClick={() => setPage(0)}
          >
            <ChevronsLeft size={15} />
          </Button>
          <Button
            variant="outline"
            size="sm"
            disabled={loading || page === 0}
            onClick={() => setPage((value) => value - 1)}
          >
            <ChevronLeft size={15} />
            {t("上一页")}
          </Button>
          <span className="px-1 text-xs tabular-nums text-muted-foreground">
            {t("第 {{page}} 页", { page: page + 1 })}
            {data && !loading ? ` / ${Math.max(1, Math.ceil(data.total / Number(limit)))}` : ""}
          </span>
          <Button
            variant="outline"
            size="sm"
            disabled={loading || !data?.has_more || !!result.error}
            onClick={next}
          >
            {t("下一页")}
            <ChevronRight size={15} />
          </Button>
        </div>
      </div>
      {data && !loading && (
        <p className="mt-4 text-[11px] leading-5 text-muted-foreground">
          {t("记录截至 {{date}}。刷新可查看新记录。", {
            date: new Date(data.as_of).toLocaleString(locale()),
          })}
        </p>
      )}
    </>
  );
}
