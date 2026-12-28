import { useState } from "react";
import { useTranslation } from "react-i18next";
import { ArrowUpRight, RefreshCw } from "lucide-react";
import { api } from "@/lib/api";
import { adminHref, adminNavigation, type AdminSection } from "@/lib/platform";
import { workspaceHref } from "@/lib/workspace-resources";
import { t, errorMessage } from "@/lib/i18n";
import { useCollectionPage } from "@/lib/collection-page";
import { OrganizationName } from "./organization-name";
import { CollectionPagination, CollectionToolbar } from "./collection-controls";
import { PageHeader, Loading, Empty } from "./common";
import { DataTable, ErrorState } from "./management";
import { Button } from "./ui/button";
import { Input } from "./ui/input";
import { Badge } from "./ui/badge";
import { PlatformOverview } from "./platform-overview";
import { PlatformDialog, Directory, Diagnose, SystemInfo } from "./platform-actions";

import { labels, formatValue, type PlatformProps, type Row } from "@/lib/platform-fields";
const pages: Partial<Record<AdminSection, [string, string, string?]>> = {
  search: [
    "search",
    "kind name organization_id workspace_id",
    "按资源名称、域名、用户邮箱或 ID 搜索。",
  ],
  orgs: ["usage", "name short_name members workspaces workers buckets"],
  users: [
    "people",
    "name email source status organizations keys",
    "查看用户详情、授权与有效密钥。",
  ],
  spaces: [
    "spaces",
    "name organization_name admins members workers buckets",
    "成员数仅统计直接协作者。",
  ],
  domains: [
    "domains",
    "id path match_type worker pool_id organization_name workspace_name enabled",
    "查看已登记域名及路由配置。",
  ],
  hyperdrive: [
    "hyperdrive",
    "name endpoint organization_name workspace_name bindings",
    "隐藏数据库主机与凭据。",
  ],
  transfers: [
    "transfers",
    "workspace_id source_org_id target_org_id status expires_at",
    "在工作空间详情中创建迁移计划。",
  ],
  instances: [
    "instances",
    "id pool state applied lagging updated_at",
    "显示控制面记录的连接和部署确认。实际可用副本请查看资源池看板。",
  ],
  activity: [
    "activity",
    "kind worker env_name state created_at wait_seconds seconds organization_name",
    "从 Worker 详情查看构建日志和发布进度。",
  ],
  cleanup: ["cleanup", "id account state attempts next_attempt_at completed_at"],
  risks: [
    "risks",
    "name owner_user_id organization_id risk expires_at",
    "核查长期有效、七天内到期或含通配授权的密钥。",
  ],
  usage: [
    "usage",
    "name workers buckets active_builds artifact_bytes builds seconds",
    "构建数据按 UTC 月份统计当前保留的记录，其他列为当前用量。",
  ],
};
const statuses: Partial<Record<AdminSection, string>> = {
  users: "active disabled",
  activity: "queued building validating deploying succeeded available failed",
  instances: "connected rejected unknown",
  cleanup: "pending retry completed",
  transfers: "planned succeeded",
};
const searchTargets: Record<string, AdminSection> = {
  organization: "orgs",
  user: "users",
  workspace: "spaces",
  domain: "domains",
  key: "keys",
  worker: "workers",
  bucket: "buckets",
  hyperdrive: "hyperdrive",
};
export function resourceLink(section: AdminSection, row: Row) {
  if (section === "search" && searchTargets[String(row.kind)])
    return adminHref(searchTargets[String(row.kind)], { q: row.id });
  if (section === "risks") return adminHref("keys", { q: row.id });
  if (!row.workspace_id || !row.organization_id) return "";
  const org = String(row.organization_id);
  const account = String(row.workspace_id);
  if (section === "hyperdrive")
    return workspaceHref(org, "hyperdrive", { account, resource: row.id });
  if (row.worker_id)
    return workspaceHref(org, "workers", {
      account,
      resource: String(row.worker_id),
      environment: String(row.env_name || "production"),
    });
  if (section === "domains") return workspaceHref(org, "domains", { account, resource: row.id });
  return "";
}
export default function PlatformPage(props: PlatformProps) {
  const { section, refresh, reload } = props;
  useTranslation();
  const title = t(adminNavigation.find((n) => n.id === section)!.name);
  if (section === "dashboard")
    return (
      <PlatformOverview
        refresh={refresh}
        reload={reload}
        mode="dashboard"
      />
    );
  if (section === "info") return <SystemInfo {...props} />;
  if (section === "diagnose") return <Diagnose />;
  if (section === "directory") return <Directory {...props} />;
  return (
    <Report
      {...props}
      title={title}
    />
  );
}
function Report(props: PlatformProps & { title: string }) {
  const { section, refresh, reload, title, notify } = props;
  const [report, fields, hint] = pages[section]!;
  const params = new URLSearchParams(location.search);
  const [status, setStatus] = useState(params.get("status") || "");
  const [month, setMonth] = useState(params.get("month") || new Date().toISOString().slice(0, 7));
  const [selection, select] = useState<Row | null>(null);
  const [exporting, setExporting] = useState(false);
  const filters = new URLSearchParams({ status, month });
  if (section === "activity" && params.get("from")) filters.set("from", params.get("from")!);
  if (section === "activity" && params.has("category"))
    filters.set("category", params.get("category")!);
  const endpoint = "/api/v1/system/reports/" + report;
  const page = useCollectionPage<Row>(endpoint, true, refresh, filters.toString());
  async function download() {
    setExporting(true);
    try {
      const lines = [fields.split(" ").map((x) => t(labels[x]))];
      let after = "";
      do {
        const query = new URLSearchParams({ month, q: page.search, after, limit: "200" });
        const data = await api<{ items: Row[]; next_after?: string }>(endpoint + "?" + query);
        for (const item of data.items)
          lines.push(fields.split(" ").map((k) => String(item[k] ?? "")));
        after = data.next_after || "";
      } while (after);
      const csv = lines
        .map((line) =>
          line
            .map(
              (raw) =>
                '"' +
                (/^[\s]*[=+@\-＝＋＠－]/u.test(raw) ? "'" : "") +
                raw.replaceAll('"', '""') +
                '"',
            )
            .join(","),
        )
        .join("\r\n");
      const url = URL.createObjectURL(
        new Blob(["\uFEFF", csv], { type: "text/csv;charset=utf-8" }),
      );
      const a = document.createElement("a");
      a.href = url;
      a.download = "krun-usage-" + month + ".csv";
      a.click();
      setTimeout(() => URL.revokeObjectURL(url), 1000);
    } catch (e) {
      notify(errorMessage(e));
    } finally {
      setExporting(false);
    }
  }
  return (
    <>
      <PageHeader
        title={title}
        description={hint ? t(hint) : undefined}
        action={
          <div className="flex flex-wrap gap-2">
            {section === "orgs" && (
              <Button onClick={props.onCreateOrganization}>{t("创建组织")}</Button>
            )}
            {statuses[section] && (
              <select
                className="rounded-md border bg-background px-3 text-sm"
                value={status}
                aria-label={t("状态")}
                onChange={(e) => {
                  setStatus(e.target.value);
                  page.searchFor(page.search);
                }}
              >
                <option value="">{t("全部状态")}</option>
                {statuses[section]!.split(" ").map((s) => (
                  <option key={s}>{s}</option>
                ))}
              </select>
            )}
            {section === "usage" && (
              <>
                <Input
                  type="month"
                  aria-label={t("月份")}
                  className="w-44"
                  value={month}
                  onChange={(e) => {
                    setMonth(e.target.value);
                    page.searchFor(page.search);
                  }}
                />
                <Button
                  onClick={download}
                  disabled={exporting || !month}
                >
                  {t("导出 CSV")}
                </Button>
              </>
            )}
            {section === "activity" && (filters.has("from") || filters.has("category")) && (
              <Button
                variant="outline"
                asChild
              >
                <a href={adminHref(section)}>{t("清除时间范围")}</a>
              </Button>
            )}
            <Button
              variant="outline"
              onClick={reload}
            >
              <RefreshCw size={14} />
              {t("刷新")}
            </Button>
          </div>
        }
      />
      <CollectionToolbar
        page={page}
        label={section === "orgs" ? t("搜索组织名称、短名或 ID") : t("搜索名称、ID 或组织")}
      />
      {page.error ? (
        <ErrorState error={page.error} />
      ) : !page.items ? (
        <Loading />
      ) : !page.items.length ? (
        <Empty title={t("暂无匹配记录")} />
      ) : (
        <DataTable
          rows={page.items}
          getKey={(row) =>
            JSON.stringify([row.id, row.kind, row.path, row.match_type, row.pool_id])
          }
          columns={[
            ...fields.split(" ").map((k, i) => ({
              title: t(labels[k]),
              render: (row: Row) => {
                const value = formatValue(k, row[k]);
                if (i === 0)
                  return (
                    <button
                      className="grid max-w-64 gap-1 text-left font-medium text-primary hover:underline"
                      onClick={() => select(row)}
                    >
                      {section === "orgs" ? (
                        <OrganizationName
                          organization={{ name: value, full_name: String(row.full_name || "") }}
                        />
                      ) : (
                        <span className="truncate">{value}</span>
                      )}
                      {k !== "id" && (
                        <span className="truncate font-mono text-xs text-muted-foreground">
                          {row.id}
                        </span>
                      )}
                    </button>
                  );
                if (k === "state" || k === "status" || k === "risk")
                  return (
                    <Badge
                      variant="outline"
                      className={
                        ["failed", "unknown", "rejected", "retry"].includes(value)
                          ? "text-destructive"
                          : ""
                      }
                    >
                      {value}
                    </Badge>
                  );
                return (
                  <span
                    className="block max-w-56 truncate"
                    title={value}
                  >
                    {value}
                  </span>
                );
              },
            })),
            {
              title: t("操作"),
              render: (row: Row) => (
                <div className="flex items-center gap-2">
                  {section === "orgs" && props.orgs.some((o) => o.id === row.id) && (
                    <Button
                      variant="outline"
                      size="sm"
                      onClick={() => props.onSelect(row.id)}
                    >
                      {t("进入组织")}
                    </Button>
                  )}
                  {resourceLink(section, row) && (
                    <Button
                      variant="outline"
                      size="sm"
                      asChild
                    >
                      <a href={resourceLink(section, row)}>
                        {t("打开")}
                        <ArrowUpRight size={13} />
                      </a>
                    </Button>
                  )}
                  <Button
                    variant="ghost"
                    size="sm"
                    onClick={() => select(row)}
                  >
                    {t(section === "usage" ? "设置配额" : "详情")}
                  </Button>
                </div>
              ),
            },
          ]}
        />
      )}
      <CollectionPagination page={page} />
      {selection && (
        <PlatformDialog
          {...props}
          row={selection}
          close={() => select(null)}
        />
      )}
      {(section === "instances" || section === "usage") && (
        <div className="mt-6">
          <PlatformOverview
            mode={section}
            refresh={refresh}
            reload={reload}
          />
        </div>
      )}
    </>
  );
}
