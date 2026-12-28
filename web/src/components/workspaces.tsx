import { type ReactNode, useEffect, useState } from "react";
import { ArrowRight, Boxes } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { OrganizationName, organizationTitle } from "./organization-name";
import { WorkspaceManagementNotice } from "./empty-workspace";
import { Field, Loading, PageHeader } from "@/components/common";
import { api, type List, type Organization } from "@/lib/api";
import { errorMessage, t } from "@/lib/i18n";
import { workspaceBase, workspaceHref, type Workspace } from "@/lib/workspace-resources";

type DirectoryEntry = { name: string; management_id?: string };
type WorkspaceCatalog = List<Workspace> & { directory?: DirectoryEntry[] };

export default function WorkspacesPage({
  canEnterManagement,
  workspaceCatalog,
  noOrganization,
  organization,
  organizationReference,
  organizations,
  account,
  canCreate,
}: {
  canEnterManagement: boolean;
  workspaceCatalog: string;
  noOrganization: ReactNode;
  organization?: Organization;
  organizationReference: string;
  organizations: Organization[];
  account: string;
  canCreate: boolean;
}) {
  useTranslation();
  const [catalog, setCatalog] = useState<WorkspaceCatalog>({ items: [] });
  const { items: workspaces, directory = [] } = catalog;
  const [catalogLoaded, setCatalogLoaded] = useState(false);
  const [name, setName] = useState("");
  const [recipient, setRecipient] = useState("");
  const [inviteLink, setInviteLink] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const organizationID = organization?.id;
  const workspace = workspaces.find((entry) => entry.workspace_id === account);
  const creationPath =
    !account && canCreate && organizationID
      ? `/api/v1/orgs/${encodeURIComponent(organizationID)}/workspaces`
      : "";
  const root = workspace ? workspaceBase(workspace) : "";
  const openWorkspace = (id: string, manage = false) => {
    location.assign(
      workspaceHref(organizationReference, undefined, {
        account: id,
        ...(manage ? { view: "manage" } : {}),
      }),
    );
  };
  const currentOrganization = organizationID
    ? workspaces.filter((entry) => entry.organization_id === organizationID)
    : workspaces;
  const otherWorkspaces = organizationID
    ? workspaces.filter((entry) => !organizations.some(({ id }) => id === entry.organization_id))
    : [];
  const invitationParams = new URLSearchParams(location.search);
  const invitation = invitationParams.get("invitation");
  const inviteOrg = invitationParams.get("invite_org");
  const inviteWorkspace = invitationParams.get("invite_workspace");

  useEffect(() => {
    const controller = new AbortController();
    void api<WorkspaceCatalog>(workspaceCatalog, "GET", undefined, controller.signal)
      .then((result) => {
        if (!controller.signal.aborted) setCatalog(result);
      })
      .catch((cause: unknown) => {
        if (!controller.signal.aborted) setError(errorMessage(cause));
      })
      .finally(() => {
        if (!controller.signal.aborted) setCatalogLoaded(true);
      });
    return () => controller.abort();
  }, [workspaceCatalog]);

  async function run(operation: () => Promise<void>) {
    setBusy(true);
    setError("");
    try {
      await operation();
    } catch (cause) {
      setError(errorMessage(cause));
    } finally {
      setBusy(false);
    }
  }

  if (catalogLoaded && !error && !organizationID && !workspaces.length && !account && !invitation) {
    return noOrganization;
  }
  return (
    <>
      {!account && (
        <PageHeader
          title={t("工作空间")}
          description={t(
            "工作空间是组织内的资源容器。Worker、存储桶、Hyperdrive 配置和应用域名归属各自的工作空间，访问权限可以按工作空间授予。",
          )}
        />
      )}
      {workspace && (
        <PageHeader
          title={workspace.name}
          description={`${workspace.organization_name || workspace.organization_id} · ${t("工作空间 ID")} ${workspace.workspace_id}`}
          action={
            <div className="flex flex-wrap gap-2">
              <Button
                asChild
                variant="outline"
              >
                <a href={workspaceHref(organizationReference)}>{t("返回工作空间列表")}</a>
              </Button>
              <Button asChild>
                <a
                  href={workspaceHref(organizationReference, "workers", {
                    workspace_filter: workspace.workspace_id,
                  })}
                >
                  {t("查看工作空间资源")}
                </a>
              </Button>
            </div>
          }
        />
      )}
      {catalogLoaded && !workspace && !error && !invitation && canEnterManagement && (
        <WorkspaceManagementNotice organizationReference={organizationReference} />
      )}
      {error && (
        <p
          role="alert"
          className="mb-4 text-sm text-destructive"
        >
          {error}
        </p>
      )}
      {!catalogLoaded && <Loading />}
      {catalogLoaded && account && !workspace && !error && (
        <p
          role="alert"
          className="text-sm text-muted-foreground"
        >
          {t("工作空间不存在或无权访问。")}
        </p>
      )}
      {invitation && inviteOrg && inviteWorkspace && (
        <Button
          className="mb-4"
          disabled={busy}
          onClick={() =>
            void run(async () => {
              await api(
                `/api/v1/orgs/${encodeURIComponent(inviteOrg)}/workspaces/${encodeURIComponent(inviteWorkspace)}/invitations/${encodeURIComponent(invitation)}/accept`,
                "POST",
              );
              location.replace("/?page=workspaces&account=" + encodeURIComponent(inviteWorkspace));
            })
          }
        >
          {t("接受工作空间邀请")}
        </Button>
      )}
      {!account && catalogLoaded && (
        <div
          className={
            creationPath
              ? "grid gap-5 lg:grid-cols-[minmax(0,1fr)_minmax(260px,320px)]"
              : "grid gap-5"
          }
        >
          <div className="min-w-0 space-y-5">
            {(currentOrganization.length > 0 || !directory.length) && (
              <WorkspaceList
                entries={currentOrganization}
                organization={organization}
                onSelect={openWorkspace}
              />
            )}
            {!!directory.length && (
              <section
                className="space-y-2"
                aria-label={t("部门工作空间")}
              >
                <h2 className="text-sm font-medium">{t("部门工作空间")}</h2>
                <ul className="divide-y rounded-md border bg-card">
                  {directory.map((entry, index) => (
                    <li
                      key={index}
                      className="flex flex-wrap items-center justify-between gap-2 px-4 py-3 text-sm"
                    >
                      <span className="min-w-0 break-words font-medium">{entry.name}</span>
                      {entry.management_id && canEnterManagement ? (
                        <Button
                          variant="outline"
                          size="sm"
                          asChild
                        >
                          <a
                            href={workspaceHref(organizationReference, undefined, {
                              view: "manage",
                              account: entry.management_id,
                            })}
                          >
                            {t("在平台管理中打开")}
                          </a>
                        </Button>
                      ) : (
                        <span className="text-xs text-muted-foreground">
                          {t("仅名称可见，请联系工作空间管理员邀请你加入。")}
                        </span>
                      )}
                    </li>
                  ))}
                </ul>
              </section>
            )}
            {!!otherWorkspaces.length && (
              <section
                aria-label={t("其他可访问的工作空间")}
                className="space-y-2"
              >
                <h2 className="text-sm font-medium">{t("其他可访问的工作空间")}</h2>
                <WorkspaceList
                  entries={otherWorkspaces}
                  onSelect={openWorkspace}
                />
              </section>
            )}
          </div>
          {creationPath && (
            <form
              className="space-y-3 rounded-lg border bg-card p-4"
              onSubmit={(event) => {
                event.preventDefault();
                void run(async () => {
                  const created = await api<Workspace>(creationPath, "POST", { name });
                  openWorkspace(created.workspace_id, canEnterManagement);
                });
              }}
            >
              <p
                className="text-sm font-medium"
                title={organization && organizationTitle(organization)}
              >
                {t("在 {{organization}} 创建工作空间", {
                  organization: organization?.name || organizationID,
                })}
              </p>
              <Field label={t("工作空间名称")}>
                <Input
                  value={name}
                  onChange={(event) => setName(event.target.value)}
                  required
                />
              </Field>
              <Button disabled={busy}>
                {canEnterManagement ? t("创建工作空间并在平台管理中打开") : t("创建工作空间")}
              </Button>
            </form>
          )}
        </div>
      )}
      {workspace?.manage_members && (
        <details className="mb-4 rounded-md border bg-card px-3 py-2.5">
          <summary className="cursor-pointer text-sm font-medium">{t("工作空间协作者")}</summary>
          <form
            className="mt-3 max-w-md space-y-3 pb-2"
            onSubmit={(event) => {
              event.preventDefault();
              void run(async () => {
                const created = await api<{ invitation_id: string }>(
                  root + "/invitations",
                  "POST",
                  { user_id: recipient, role: "viewer" },
                );
                const params = new URLSearchParams({
                  page: "workspaces",
                  invitation: created.invitation_id,
                  invite_org: workspace.organization_id,
                  invite_workspace: workspace.workspace_id,
                });
                setInviteLink(location.origin + "/?" + params);
              });
            }}
          >
            <p className="text-sm font-medium">
              {t("邀请协作者加入 {{workspace}}", { workspace: workspace.name })}
            </p>
            <p className="text-xs text-muted-foreground">{t("邀请仅授予此工作空间的访问权限。")}</p>
            <Field label={t("用户 ID")}>
              <Input
                value={recipient}
                onChange={(event) => setRecipient(event.target.value)}
                required
              />
            </Field>
            <Button
              disabled={busy}
              variant="outline"
            >
              {t("邀请协作者")}
            </Button>
            {inviteLink && (
              <Input
                aria-label={t("邀请链接")}
                value={inviteLink}
                readOnly
                onFocus={(event) => event.target.select()}
              />
            )}
          </form>
        </details>
      )}
    </>
  );
}

function WorkspaceList({
  entries,
  organization,
  onSelect,
}: {
  entries: Workspace[];
  organization?: Organization;
  onSelect: (account: string) => void;
}) {
  if (!entries.length) {
    return (
      <p className="rounded-md border bg-card p-4 text-sm text-muted-foreground">
        {t("暂无可访问的工作空间")}
      </p>
    );
  }
  return (
    <ul className="divide-y rounded-md border bg-card">
      {entries.map((entry) => (
        <li key={entry.workspace_id}>
          <button
            type="button"
            className="flex w-full items-center gap-3 rounded-md px-4 py-3 text-left hover:bg-secondary/60"
            onClick={() => onSelect(entry.workspace_id)}
          >
            <span className="grid size-9 shrink-0 place-items-center rounded border bg-background">
              <Boxes
                size={17}
                aria-hidden="true"
              />
            </span>
            <span className="min-w-0 flex-1">
              <span className="block break-words text-sm font-medium">{entry.name}</span>
              <OrganizationName
                className="block text-xs text-muted-foreground"
                organization={
                  organization ?? { name: entry.organization_name || entry.organization_id }
                }
              />
            </span>
            <ArrowRight
              size={16}
              className="shrink-0 text-muted-foreground"
              aria-hidden="true"
            />
          </button>
        </li>
      ))}
    </ul>
  );
}
