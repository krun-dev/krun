import { Database, Globe, HardDrive, Layers3 } from "lucide-react";

export type Workspace = {
  workspace_id: string;
  organization_id: string;
  organization_name: string;
  name: string;
  manage_members: boolean;
};

export const workspaceResourceGroups = [
  {
    label: "计算",
    resources: [
      {
        id: "workers",
        label: "Workers",
        action: "worker.list",
        create: "创建 Worker",
        icon: Layers3,
      },
    ],
  },
  {
    label: "存储",
    resources: [
      {
        id: "buckets",
        label: "对象存储",
        action: "storage.object.read",
        create: "创建桶",
        icon: HardDrive,
      },
    ],
  },
  {
    label: "数据库",
    resources: [
      {
        id: "hyperdrive",
        label: "Hyperdrive",
        action: "hyperdrive.read",
        create: "创建 Hyperdrive 配置",
        icon: Database,
      },
    ],
  },
  {
    label: "网络",
    resources: [
      {
        id: "domains",
        label: "应用域名",
        action: "worker.hostname.read",
        create: "申请域名",
        icon: Globe,
      },
    ],
  },
] as const;

export type WorkspaceResource = (typeof workspaceResourceGroups)[number]["resources"][number];
export const workspaceResources = workspaceResourceGroups.flatMap<WorkspaceResource>(
  ({ resources }) => resources,
);

// PostgreSQL timestamps can differ within the same JavaScript millisecond.
export function creationMicros(value?: string) {
  if (!value) return -Infinity;
  const millis = Date.parse(value);
  if (!Number.isFinite(millis)) return -Infinity;
  const fraction = value.match(/\.(\d+)/)?.[1] || "";
  return millis * 1000 + Number(fraction.padEnd(6, "0").slice(3, 6));
}

export function workspaceBase(workspace: Workspace) {
  return `/api/v1/orgs/${encodeURIComponent(workspace.organization_id)}/workspaces/${encodeURIComponent(workspace.workspace_id)}`;
}

export function workspacePermissionsPath(base: string) {
  const view = new URLSearchParams(location.search).get("view");
  return (
    base + (view === "manage" || view === "system" ? "/permissions" : "/permissions?view=mine")
  );
}

export function readWorkspaceFilter(params: URLSearchParams) {
  const filter = params.get("workspace_filter");
  if (filter !== null) return filter;
  const resource = params.get("workspace_resource");
  const detail =
    params.get("resource") ||
    params.get("create_resource") === "1" ||
    (resource === "workers" && params.get("worker")) ||
    (resource === "buckets" && params.get("bucket"));
  return resource && !detail ? (params.get("account") ?? "") : "";
}

export function workspaceHref(
  organization: string,
  resource?: WorkspaceResource["id"],
  query: Record<string, string> = {},
) {
  const params = new URLSearchParams({ page: "workspaces", ...query });
  if (organization) {
    params.set("workspace", organization);
    const view = new URLSearchParams(location.search).get("view");
    if (view === "manage" || view === "system") params.set("view", "manage");
  }
  if (resource) params.set("workspace_resource", resource);
  return `/?${params}`;
}

// Upgrade bookmarks before the router or login form reads the destination.
// A Worker or bucket without an account can still belong directly to an organization.
export function normalizeResourceLocation() {
  const url = new URL(location.href);
  const params = url.searchParams;
  if (params.get("view") === "system") return;
  const page = params.get("page");
  let resource = workspaceResources.find(({ id }) => id === page)?.id;
  if (
    resource === "workers" &&
    params.get("workers_tab") === "hostnames" &&
    !params.get("worker")
  ) {
    resource = "domains";
  }
  if (!resource) return;
  const detail =
    resource === "workers"
      ? params.get("worker")
      : resource === "buckets"
        ? params.get("bucket")
        : null;
  if (detail && !params.get("account")) return;
  params.set("page", "workspaces");
  params.set("workspace_resource", resource);
  params.delete("workers_tab");
  history.replaceState(null, "", url);
}
