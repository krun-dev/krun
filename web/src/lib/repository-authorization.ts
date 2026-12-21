import { api } from "./api";

const returnKey = "krun.repository-return";

type RepositoryReturn = {
  key: string;
  organizationID: string;
  workspace: string;
  page: "workers" | "workspaces" | "git-authorizations";
  account?: string;
  filter?: string;
  inventoryOrg?: string;
  worker: string;
  environment: string;
};

export function repositoryEndpoint(organizationBase: string, provider: string) {
  return organizationBase + "/worker-repositories/" + encodeURIComponent(provider);
}

export async function connectRepository(organizationBase: string, provider: string) {
  const params = new URLSearchParams(location.search);
  const result = await api<{
    authorization_url: string;
    resume_key: string;
    organization_id: string;
  }>(repositoryEndpoint(organizationBase, provider) + "/connect", "POST");
  const page = params.get("page");
  const inventoryOrg =
    params.get("view") === "system" && page === "workers"
      ? params.get("inventory_org") || undefined
      : undefined;
  const target: RepositoryReturn = {
    key: result.resume_key,
    // The console URL may use a short name, or show another organization's shared workspace.
    organizationID: result.organization_id,
    workspace: params.get("workspace") || "",
    page: page === "git-authorizations" || page === "workspaces" ? page : "workers",
    account: params.get("account") || undefined,
    filter: params.get("workspace_filter") || undefined,
    inventoryOrg,
    worker: inventoryOrg
      ? params.get("inventory_resource") || ""
      : params.get("resource") || params.get("worker") || "",
    environment: params.get("environment") || "",
  };
  try {
    sessionStorage.setItem(returnKey, JSON.stringify(target));
  } catch {
    // The callback has a workspace-aware fallback without session storage.
  }
  location.assign(result.authorization_url);
}

function restoreTarget(params: URLSearchParams, target: RepositoryReturn) {
  const organization = params.get("workspace");
  if (organization && organization !== target.organizationID) return;
  if (target.page !== "git-authorizations" && !target.worker) return;
  if (target.page === "workspaces" && !target.account) return;

  params.set("page", target.page);
  params.delete("workspace_resource");
  if (target.workspace) params.set("workspace", target.workspace);
  else params.delete("workspace");
  if (target.page === "git-authorizations") return;

  if (target.page === "workspaces" && target.account) {
    params.set("workspace_resource", "workers");
    params.set("account", target.account);
    params.set("resource", target.worker);
    if (target.filter) params.set("workspace_filter", target.filter);
  } else if (target.inventoryOrg) {
    params.set("view", "system");
    params.set("inventory_org", target.inventoryOrg);
    params.set("inventory_resource", target.worker);
  } else {
    params.set("worker", target.worker);
  }
  params.set("worker_tab", "source");
  if (target.environment) params.set("environment", target.environment);
  const provider = params.get("repository_provider");
  if (provider && params.get("repository_status") === "connected") {
    params.set("repository_pick", provider);
  }
}

export function restoreRepositoryReturn() {
  const url = new URL(location.href);
  const key = url.searchParams.get("repository_resume");
  if (!key) return;
  url.searchParams.delete("repository_resume");
  try {
    const target: RepositoryReturn | null = JSON.parse(sessionStorage.getItem(returnKey) || "null");
    if (target?.key === key) {
      sessionStorage.removeItem(returnKey);
      restoreTarget(url.searchParams, target);
    }
  } catch {
    // Ignore unavailable storage or an interrupted authorization flow.
  }
  history.replaceState(null, "", url);
}
