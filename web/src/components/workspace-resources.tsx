import { type ReactNode, useEffect, useMemo, useState } from "react";
import { Plus } from "lucide-react";
import { useTranslation } from "react-i18next";
import { listHyperdrive } from "@/lib/cloudflare";
import { api, type List } from "@/lib/api";
import { errorMessage, locale, t } from "@/lib/i18n";
import {
  creationMicros,
  workspaceBase,
  workspaceHref,
  type Workspace,
  type WorkspaceResource,
} from "@/lib/workspace-resources";
import type { WorkerSummary } from "@/lib/workers";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Empty, Loading, PageHeader, SelectField } from "./common";
import { EmptyWorkspace, WorkspaceManagementNotice } from "./empty-workspace";
import { BucketsPage } from "./buckets";
import HyperdrivePage from "./hyperdrive";
import { DataTable, ErrorState, useData } from "./management";
import { WorkersPage } from "./workers";
import { ManagedHostnames } from "./workers/managed-hostnames";

type Actions = Record<string, boolean>;
type Item = Partial<
  Pick<
    WorkerSummary,
    "id" | "name" | "locator" | "created_at" | "repository_source" | "environments"
  >
> & {
  enabled?: boolean;
  host?: string;
  port?: number;
  database?: string;
};
type Listing = List<Item> & { can_manage?: boolean; suffixes?: unknown[] };
type WorkspaceListing = { workspace: Workspace; items: Item[]; canCreate: boolean };

function canCreateResource(resource: WorkspaceResource, actions: Actions, listing?: Listing) {
  switch (resource.id) {
    case "workers":
      return actions["worker.create"] === true;
    case "hyperdrive":
      return actions["hyperdrive.manage"] === true;
    case "buckets":
      return actions["storage.bucket.create"] === true;
    case "domains":
      return Boolean(listing?.can_manage && listing.suffixes?.length);
  }
}

function itemID(resource: WorkspaceResource, item: Item) {
  if (resource.id === "domains") return item.host || "";
  if (resource.id === "workers") return item.locator || item.id || "";
  return item.id || "";
}

async function listResources(
  workspace: Workspace,
  resource: WorkspaceResource,
  signal: AbortSignal,
): Promise<WorkspaceListing> {
  const base = workspaceBase(workspace);
  const { actions } = await api<{ actions: Actions }>(
    base + "/permissions",
    "GET",
    undefined,
    signal,
  );
  const items: Item[] = [];
  let listing: Listing | undefined;
  if (actions[resource.action]) {
    if (resource.id === "hyperdrive") {
      return {
        workspace,
        items: await listHyperdrive(base, signal),
        canCreate: canCreateResource(resource, actions),
      };
    }
    const endpoint = base + "/" + resource.id;
    const paginated = resource.id === "workers" || resource.id === "buckets";
    let after = "";
    do {
      const query = paginated ? "?" + new URLSearchParams({ limit: "200", after }) : "";
      listing = await api<Listing>(endpoint + query, "GET", undefined, signal);
      items.push(...listing.items);
      after = paginated ? listing.next_after || "" : "";
    } while (after);
  }
  return { workspace, items, canCreate: canCreateResource(resource, actions, listing) };
}

export default function WorkspaceResourcesPage({
  canEnterManagement,
  workspaceCatalog,
  noOrganization,
  resource,
  filter,
  onFilterChange,
  organizationID,
  organizationReference,
  canCreateWorkspace,
  notify,
  refresh,
}: {
  canEnterManagement: boolean;
  workspaceCatalog: string;
  noOrganization: ReactNode;
  resource: WorkspaceResource;
  filter: string;
  onFilterChange: (workspaceID: string) => void;
  organizationID?: string;
  organizationReference: string;
  canCreateWorkspace: boolean;
  notify: (message: string) => void;
  refresh: number;
}) {
  useTranslation();
  const catalog = useData<List<Workspace>>(workspaceCatalog, refresh);
  const params = new URLSearchParams(location.search);
  const account = params.get("account") || "";
  const id =
    params.get("resource") ||
    (resource.id === "workers" ? params.get("worker") : null) ||
    (resource.id === "buckets" ? params.get("bucket") : null) ||
    "";
  const creating = params.get("create_resource") === "1";
  const selected = catalog.data?.items.find(
    (entry) => entry.workspace_id === (id || creating ? account : filter),
  );
  const listHref =
    id &&
    params.get("return_inventory") === resource.id &&
    ["workers", "buckets"].includes(resource.id)
      ? "/?" +
        new URLSearchParams({
          view: "system",
          page: resource.id,
          workspace: params.get("return_workspace") ?? organizationReference,
          q: params.get("return_q") || "",
          report_size: params.get("return_size") || "20",
          report_after: params.get("return_after") || "",
        })
      : workspaceHref(
          organizationReference,
          resource.id,
          filter ? { workspace_filter: filter } : {},
        );

  const externalWorkspaceID =
    organizationID && selected && selected.organization_id !== organizationID
      ? selected.workspace_id
      : "";
  const workspaces = useMemo(
    () =>
      (catalog.data?.items || []).filter((entry) =>
        externalWorkspaceID
          ? entry.workspace_id === externalWorkspaceID
          : !organizationID || entry.organization_id === organizationID,
      ),
    [catalog.data, externalWorkspaceID, organizationID],
  );

  if (catalog.error) return <ErrorState error={catalog.error} />;
  if (!catalog.data) return <Loading />;
  if (!organizationID && !workspaces.length && !id && !creating && !filter) return noOrganization;
  if (filter && !selected && !id && !creating) {
    return (
      <Empty
        title={t("工作空间不存在或无权访问。")}
        action={
          <Button
            variant="outline"
            asChild
          >
            <a href={workspaceHref(organizationReference, resource.id)}>{t("清除筛选")}</a>
          </Button>
        }
      />
    );
  }
  if (id || creating) {
    if (!selected) return <Empty title={t("工作空间不存在或无权访问。")} />;
    return (
      <ResourceDetail
        key={selected.workspace_id + "/" + id}
        workspace={selected}
        resource={resource}
        id={id}
        creating={creating}
        listHref={listHref}
        refresh={refresh}
        notify={notify}
        onCreated={(newID) => {
          location.replace(
            workspaceHref(organizationReference, resource.id, {
              account: selected.workspace_id,
              resource: newID,
              ...(filter ? { workspace_filter: filter } : {}),
            }),
          );
        }}
        domainCatalogHref={workspaceHref(organizationReference, "domains", {
          workspace_filter: filter || selected.workspace_id,
        })}
      />
    );
  }

  if (!workspaces.length && canEnterManagement) {
    return (
      <>
        <PageHeader title={t(resource.label)} />
        <WorkspaceManagementNotice organizationReference={organizationReference} />
      </>
    );
  }
  return (
    <ResourceList
      resource={resource}
      workspaces={workspaces}
      organizationReference={organizationReference}
      filter={filter}
      onFilterChange={onFilterChange}
      canCreateWorkspace={canCreateWorkspace}
      refresh={refresh}
    />
  );
}

function workspaceLabel(workspace: Workspace) {
  return `${workspace.name} · ${workspace.organization_name || workspace.organization_id}`;
}

function ResourceList({
  resource,
  workspaces,
  organizationReference,
  filter,
  onFilterChange,
  canCreateWorkspace,
  refresh,
}: {
  resource: WorkspaceResource;
  workspaces: Workspace[];
  organizationReference: string;
  filter: string;
  onFilterChange: (workspaceID: string) => void;
  canCreateWorkspace: boolean;
  refresh: number;
}) {
  const [search, setSearch] = useState("");
  const [page, setPage] = useState(1);
  const [listings, setListings] = useState<WorkspaceListing[] | null>(null);
  const [errors, setErrors] = useState<string[]>([]);
  const [choose, setChoose] = useState(false);
  const [createIn, setCreateIn] = useState("");
  const href = (query: Record<string, string> = {}) =>
    workspaceHref(organizationReference, resource.id, {
      ...(filter ? { workspace_filter: filter } : {}),
      ...query,
    });

  useEffect(() => {
    const controller = new AbortController();
    setListings(null);
    setErrors([]);
    async function load() {
      const collected: WorkspaceListing[] = [];
      const failures: string[] = [];
      for (let start = 0; start < workspaces.length && !controller.signal.aborted; start += 8) {
        const batch = workspaces.slice(start, start + 8);
        const results = await Promise.allSettled(
          batch.map((workspace) => listResources(workspace, resource, controller.signal)),
        );
        results.forEach((result, index) => {
          if (result.status === "fulfilled") collected.push(result.value);
          else failures.push(workspaceLabel(batch[index]) + " · " + errorMessage(result.reason));
        });
      }
      if (!controller.signal.aborted) {
        setListings(collected);
        setErrors(failures);
      }
    }
    void load();
    return () => controller.abort();
  }, [resource, workspaces, refresh]);

  const createOptions = listings?.filter(({ canCreate }) => canCreate) || [];
  const optionLabel = (workspace: Workspace) => {
    const label = workspaceLabel(workspace);
    return workspaces.some(
      (entry) => entry.workspace_id !== workspace.workspace_id && workspaceLabel(entry) === label,
    )
      ? `${label} (${workspace.workspace_id})`
      : label;
  };
  const query = search.trim().toLowerCase();
  const rows = (listings || [])
    .filter(({ workspace }) => !filter || workspace.workspace_id === filter)
    .flatMap(({ workspace, items }) =>
      items.map((item) => ({
        workspace,
        item,
        id: itemID(resource, item),
        created: creationMicros(item.created_at),
        name: item.name || item.host || item.id || "",
      })),
    )
    .filter(
      ({ id, name }) => id.toLowerCase().includes(query) || name.toLowerCase().includes(query),
    )
    .sort((a, b) => {
      if (a.created !== b.created) return b.created - a.created;
      if (Number.isFinite(a.created) && a.item.id !== b.item.id) {
        return (a.item.id || "") < (b.item.id || "") ? -1 : 1;
      }
      return a.name.localeCompare(b.name) || a.workspace.name.localeCompare(b.workspace.name);
    });
  const pageSize = 30;
  const pages = Math.max(1, Math.ceil(rows.length / pageSize));
  const currentPage = Math.min(page, pages);

  type Row = (typeof rows)[number];
  const metadata =
    resource.id === "workers"
      ? [
          {
            title: t("代码仓库"),
            render: ({ item }: Row) => item.repository_source?.repository || t("未关联仓库"),
          },
          {
            title: t("环境状态"),
            render: ({ item }: Row) => (
              <div className="flex flex-wrap gap-1">
                {item.environments?.length
                  ? item.environments.map((environment) => (
                      <Badge
                        key={environment.name}
                        variant="outline"
                      >
                        {environment.name} ·{" "}
                        {t(
                          !environment.enabled
                            ? "未启用"
                            : !environment.version_id
                              ? "未发布"
                              : environment.version_id === environment.confirmed_version_id
                                ? "已发布"
                                : "生效中",
                        )}
                      </Badge>
                    ))
                  : t("尚未构建")}
              </div>
            ),
          },
        ]
      : resource.id === "buckets"
        ? [
            {
              title: t("状态"),
              render: ({ item }: Row) => (
                <Badge variant="outline">{t(item.enabled ? "已启用" : "已停用")}</Badge>
              ),
            },
          ]
        : resource.id === "hyperdrive"
          ? [
              {
                title: t("源数据库"),
                render: ({ item }: Row) => `${item.host}:${item.port}/${item.database}`,
              },
            ]
          : [];

  return (
    <>
      <PageHeader
        title={t(resource.label)}
        action={
          createOptions.length ? (
            <Button
              onClick={() => {
                setCreateIn(
                  createOptions.some(({ workspace }) => workspace.workspace_id === filter)
                    ? filter
                    : "",
                );
                setChoose(true);
              }}
            >
              <Plus size={16} />
              {t(resource.create)}
            </Button>
          ) : undefined
        }
      />
      {!workspaces.length ? (
        <EmptyWorkspace
          organizationReference={organizationReference}
          canCreateWorkspace={canCreateWorkspace}
        />
      ) : (
        <>
          <div className="mb-4 flex flex-wrap items-end gap-3">
            <SelectField
              label={t("按工作空间筛选")}
              value={filter}
              onChange={(value) => {
                setPage(1);
                onFilterChange(value);
              }}
            >
              <option value="">{t("所有工作空间")}</option>
              {workspaces.map((workspace) => (
                <option
                  key={workspace.workspace_id}
                  value={workspace.workspace_id}
                >
                  {optionLabel(workspace)}
                </option>
              ))}
            </SelectField>
            <Input
              className="w-64"
              aria-label={t("搜索名称或 ID")}
              placeholder={t("搜索名称或 ID")}
              value={search}
              onChange={(event) => {
                setSearch(event.target.value);
                setPage(1);
              }}
            />
          </div>
          {!!errors.length && <ErrorState error={errors.join("；")} />}
          {!listings ? (
            <Loading />
          ) : rows.length ? (
            <DataTable
              rows={rows.slice((currentPage - 1) * pageSize, currentPage * pageSize)}
              getKey={({ workspace, id }) => workspace.workspace_id + "/" + id}
              columns={[
                {
                  title: t("名称"),
                  render: ({ workspace, name, id }) => (
                    <a
                      className="font-medium text-primary underline-offset-4 hover:underline"
                      href={href({ account: workspace.workspace_id, resource: id })}
                    >
                      {name}
                    </a>
                  ),
                },
                {
                  title: t("工作空间"),
                  render: ({ workspace }) => (
                    <span title={workspace.workspace_id}>{workspaceLabel(workspace)}</span>
                  ),
                },
                ...metadata,
                {
                  title: t("创建时间"),
                  render: ({ item }) =>
                    item.created_at ? new Date(item.created_at).toLocaleString(locale()) : "—",
                },
              ]}
            />
          ) : (
            <Empty title={t(query ? "没有匹配结果" : "暂无资源")} />
          )}
          {pages > 1 && (
            <div className="mt-4 flex justify-end gap-2">
              <Button
                variant="outline"
                disabled={currentPage === 1}
                onClick={() => setPage(currentPage - 1)}
              >
                {t("上一页")}
              </Button>
              <Button
                variant="outline"
                disabled={currentPage === pages}
                onClick={() => setPage(currentPage + 1)}
              >
                {t("下一页")}
              </Button>
            </div>
          )}
        </>
      )}
      <Dialog
        open={choose}
        onOpenChange={setChoose}
      >
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{t(resource.create)}</DialogTitle>
            <DialogDescription>{t("请选择新资源所属的工作空间。")}</DialogDescription>
          </DialogHeader>
          <form
            className="grid gap-4"
            onSubmit={(event) => {
              event.preventDefault();
              if (createOptions.some(({ workspace }) => workspace.workspace_id === createIn)) {
                location.assign(href({ account: createIn, create_resource: "1" }));
              }
            }}
          >
            <SelectField
              label={t("所属工作空间")}
              value={createIn}
              onChange={setCreateIn}
            >
              <option value="">{t("请选择工作空间")}</option>
              {createOptions.map(({ workspace }) => (
                <option
                  key={workspace.workspace_id}
                  value={workspace.workspace_id}
                >
                  {optionLabel(workspace)}
                </option>
              ))}
            </SelectField>
            <Button
              type="submit"
              disabled={!createIn}
            >
              {t("继续")}
            </Button>
          </form>
        </DialogContent>
      </Dialog>
    </>
  );
}

function ResourceDetail({
  workspace,
  resource,
  id,
  creating,
  listHref,
  refresh,
  notify,
  onCreated,
  domainCatalogHref,
}: {
  workspace: Workspace;
  resource: WorkspaceResource;
  id: string;
  creating: boolean;
  listHref: string;
  refresh: number;
  notify: (message: string) => void;
  onCreated: (id: string) => void;
  domainCatalogHref: string;
}) {
  const base = workspaceBase(workspace);
  const permissions = useData<{ actions: Actions }>(base + "/permissions", refresh);
  const domainCatalog = useData<Listing>(
    creating && resource.id === "domains" && permissions.data?.actions[resource.action]
      ? base + "/domains"
      : "",
    refresh,
  );
  const actions = permissions.data?.actions;
  const close = () => location.replace(listHref);
  const creation = { workspaceName: workspace.name, close };
  const detail = { id, back: close };
  const error = permissions.error || domainCatalog.error;
  return (
    <>
      <div className="mb-5 flex flex-wrap items-center justify-between gap-2 border-b pb-3">
        <span className="text-sm">
          {t("所属工作空间：{{workspace}}", { workspace: workspaceLabel(workspace) })}
        </span>
        <Button
          asChild
          variant="outline"
          size="sm"
        >
          <a href={listHref}>{t("返回资源列表")}</a>
        </Button>
      </div>
      {error ? (
        <ErrorState error={error} />
      ) : !actions ||
        (creating &&
          resource.id === "domains" &&
          !domainCatalog.data &&
          actions[resource.action]) ? (
        <Loading />
      ) : creating ? (
        !canCreateResource(resource, actions, domainCatalog.data || undefined) ? (
          <Empty title={t("此工作空间无法创建该资源。")} />
        ) : resource.id === "workers" ? (
          <WorkersPage
            base={base}
            creation={{ ...creation, openWorker: onCreated }}
            canCreate
            domainCatalogHref={domainCatalogHref}
            notify={notify}
          />
        ) : resource.id === "buckets" ? (
          <BucketsPage
            base={base}
            creation={creation}
            canUpdate={false}
            canWrite={false}
            canDelete={false}
            notify={notify}
          />
        ) : resource.id === "hyperdrive" ? (
          <HyperdrivePage
            base={base}
            creation={creation}
            canManage
            notify={notify}
          />
        ) : (
          <ManagedHostnames
            base={base}
            creation={creation}
          />
        )
      ) : !actions[resource.action] ? (
        <Empty title={t("资源不存在或无权访问。")} />
      ) : resource.id === "workers" ? (
        <WorkersPage
          base={base}
          detail={detail}
          canCreate={actions["worker.create"] === true}
          domainCatalogHref={domainCatalogHref}
          notify={notify}
        />
      ) : resource.id === "buckets" ? (
        <BucketsPage
          base={base}
          detail={detail}
          canUpdate={actions["storage.bucket.update"] === true}
          canWrite={actions["storage.object.write"] === true}
          canDelete={actions["storage.object.delete"] === true}
          notify={notify}
        />
      ) : resource.id === "hyperdrive" ? (
        <HyperdrivePage
          base={base}
          resourceID={id}
          canManage={actions["hyperdrive.manage"] === true}
          notify={notify}
        />
      ) : (
        <ManagedHostnames
          base={base}
          resourceID={id}
        />
      )}
    </>
  );
}
