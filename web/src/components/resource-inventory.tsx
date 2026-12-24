import { useState } from "react";
import { api, type Organization } from "@/lib/api";
import { errorMessage, locale, t } from "@/lib/i18n";
import { Button } from "./ui/button";
import { useTranslation } from "react-i18next";

import { useCollectionPage } from "@/lib/collection-page";

import { Badge } from "@/components/ui/badge";
import { CollectionPagination, CollectionToolbar } from "./collection-controls";
import { Empty, Loading, PageHeader } from "./common";
import { DataTable, ErrorState } from "./management";

type InventoryResource = {
  id: string;
  name: string;
  created_at?: string;
  organization_id: string;
  organization_name: string;
  workspace_id?: string;
  workspace_name?: string;
  enabled?: boolean;
  pool?: string;
  version?: string;
  bindings?: string;
};

export default function ResourceInventoryPage({
  section,
  organizations,
  workspace,
  refresh,
}: {
  section: "workers" | "buckets";
  organizations: Organization[];
  workspace: string;
  refresh: number;
}) {
  useTranslation();
  const page = useCollectionPage<InventoryResource>(
    "/api/v1/system/inventory/" + section,
    true,
    refresh,
  );
  const workers = section === "workers";
  return (
    <>
      <PageHeader
        title={t(workers ? "全平台 Workers" : "全平台 Bucket")}
        description={t(workers ? "查看所有组织的 Worker。" : "查看所有组织的对象存储桶。")}
      />
      <CollectionToolbar
        page={page}
        label={t("搜索名称、ID 或组织")}
      />
      {page.error ? (
        <ErrorState error={page.error} />
      ) : !page.items ? (
        <Loading />
      ) : !page.items.length ? (
        <Empty
          title={t(workers ? "没有匹配的 Worker" : "没有匹配的桶")}
          description={t("请调整搜索条件或返回上一页。")}
        />
      ) : (
        <DataTable
          rows={page.items}
          getKey={(row) => row.id}
          columns={[
            {
              title: t("名称"),
              render: (row) => {
                const org = organizations.find((org) => org.id === row.organization_id);
                const params = row.workspace_id
                  ? new URLSearchParams({
                      view: "manage",
                      page: "workspaces",
                      account: row.workspace_id,
                      return_inventory: section,
                      return_workspace: workspace,
                      return_q: page.search,
                      return_size: String(page.pageSize),
                      return_after: page.after,
                      workspace_resource: section,
                      resource: row.id,
                    })
                  : new URLSearchParams({
                      view: "system",
                      page: section,
                      inventory_org: row.organization_id,
                      inventory_resource: row.id,
                    });
                if (row.workspace_id) params.set("workspace", row.organization_id);
                else if (workspace) params.set("workspace", workspace);
                return (
                  <div className="min-w-36">
                    {org || row.workspace_id ? (
                      <a
                        className="font-medium text-primary underline-offset-4 hover:underline"
                        href={`/?${params}`}
                      >
                        {row.name}
                      </a>
                    ) : (
                      <span className="font-medium">{row.name}</span>
                    )}
                    <div className="break-all font-mono text-xs text-muted-foreground">
                      {row.id}
                    </div>
                  </div>
                );
              },
            },
            {
              title: t("所属组织"),
              render: (row) => <span title={row.organization_id}>{row.organization_name}</span>,
            },
            {
              title: t("工作空间"),
              render: (row) => (
                <span title={row.workspace_id}>
                  {row.workspace_name || row.workspace_id || "—"}
                </span>
              ),
            },
            {
              title: t(workers ? "应用域名" : "绑定 Worker"),
              render: (row) => (
                <span
                  className="block max-w-48 truncate"
                  title={row.bindings}
                >
                  {row.bindings || "—"}
                </span>
              ),
            },
            ...(workers
              ? [
                  { title: t("资源池"), render: (row: InventoryResource) => row.pool || "—" },
                  { title: t("生产版本"), render: (row: InventoryResource) => row.version || "—" },
                ]
              : []),
            ...(!workers
              ? [
                  {
                    title: t("对象用量"),
                    render: (row: InventoryResource) => <BucketUsage row={row} />,
                  },
                ]
              : []),
            {
              title: t("创建时间"),
              render: (row) =>
                row.created_at ? (
                  <time dateTime={row.created_at}>
                    {new Date(row.created_at).toLocaleString(locale())}
                  </time>
                ) : (
                  "—"
                ),
            },
            {
              title: t("状态"),
              render: (row: InventoryResource) => (
                <Badge variant="outline">
                  {row.enabled == null ? "—" : t(row.enabled ? "已启用" : "已停用")}
                </Badge>
              ),
            },
          ]}
        />
      )}
      <CollectionPagination page={page} />
    </>
  );
}

function BucketUsage({ row }: { row: InventoryResource }) {
  const [usage, setUsage] = useState<{
    objects: number;
    bytes: number;
    cursor: string;
    truncated: boolean;
  }>();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const account = row.workspace_id ? "/workspaces/" + encodeURIComponent(row.workspace_id) : "";
  const path =
    "/api/v1/orgs/" +
    encodeURIComponent(row.organization_id) +
    account +
    "/buckets/" +
    encodeURIComponent(row.id) +
    "/objects";
  async function scan() {
    setBusy(true);
    setError("");
    const prev = usage?.truncated ? usage : undefined;
    try {
      const next = await api<NonNullable<typeof usage>>(
        path +
          "?" +
          new URLSearchParams({ summary: "true", limit: "200", cursor: prev?.cursor || "" }),
      );
      setUsage({
        ...next,
        objects: next.objects + (prev?.objects || 0),
        bytes: next.bytes + (prev?.bytes || 0),
      });
    } catch (e) {
      setError(errorMessage(e));
      setUsage(undefined);
    } finally {
      setBusy(false);
    }
  }
  return (
    <div className="grid gap-1 text-xs">
      {usage && (
        <span>
          {usage.objects.toLocaleString(locale())} {t("对象")} ·{" "}
          {usage.bytes.toLocaleString(locale())} B{usage.truncated ? " +" : ""}
        </span>
      )}
      {error && <span className="max-w-48 whitespace-normal text-destructive">{error}</span>}
      <Button
        variant="outline"
        size="sm"
        disabled={busy || row.enabled === false}
        onClick={scan}
      >
        {t(usage?.truncated ? "继续统计" : "统计用量")}
      </Button>
    </div>
  );
}
