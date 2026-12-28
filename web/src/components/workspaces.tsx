import { UserPicker } from "./user-picker";
import { type ReactNode, useEffect, useState } from "react";
import { ArrowRight, Boxes, Plus, Search } from "lucide-react";
import { useTranslation } from "react-i18next";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { OrganizationName, organizationTitle } from "./organization-name";
import { WorkspaceManagementNotice } from "./empty-workspace";
import { Field, Loading, PageHeader, SelectField } from "@/components/common";
import { Confirm, useData, usePermissionCatalog } from "./management";
import { api, type List, type Assignment, type Organization } from "@/lib/api";
import { errorMessage, roleLabel, t } from "@/lib/i18n";
import {
  workspaceBase,
  workspaceHref,
  workspaceResources,
  type Workspace,
} from "@/lib/workspace-resources";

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
  const [creating, setCreating] = useState(
    () => new URLSearchParams(location.search).get("create_workspace") === "1",
  );
  const [name, setName] = useState("");
  const [createError, setCreateError] = useState("");
  const [saving, setSaving] = useState(false);
  useEffect(() => {
    const url = new URL(location.href);
    if (url.searchParams.has("create_workspace")) {
      url.searchParams.delete("create_workspace");
      history.replaceState(history.state, "", url);
    }
  }, []);
  function closeCreate() {
    if (saving) return;
    setCreating(false);
    setName("");
    setCreateError("");
  }
  const [inviteRole, setInviteRole] = useState("viewer");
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
  const [query, setQuery] = useState("");
  const term = query.trim().toLocaleLowerCase();
  const matches = (entry: Workspace | DirectoryEntry) =>
    entry.name.toLocaleLowerCase().includes(term) ||
    ("workspace_id" in entry && entry.workspace_id.toLocaleLowerCase().includes(term));
  const available = currentOrganization.filter(matches);
  const names = directory.filter(matches);
  const shared = otherWorkspaces.filter(matches);
  const total = currentOrganization.length + directory.length + otherWorkspaces.length;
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

  const createButton = creationPath && (
    <Button
      onClick={() => setCreating(true)}
      aria-haspopup="dialog"
    >
      <Plus
        size={16}
        aria-hidden="true"
      />
      {t("创建工作空间")}
    </Button>
  );
  if (catalogLoaded && !error && !organizationID && !workspaces.length && !account && !invitation) {
    return noOrganization;
  }
  return (
    <>
      {!account && (
        <PageHeader
          title={t("工作空间")}
          description={t("选择工作空间，查看资源或管理协作者。")}
          action={catalogLoaded && (total > 0 || error) ? createButton : undefined}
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
            </div>
          }
        />
      )}
      {workspace && (
        <WorkspaceProducts
          key={root}
          workspace={workspace}
          organizationReference={organizationReference}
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
        <div className="min-w-0 space-y-5">
          {total > 1 && (
            <div className="relative max-w-md">
              <Search
                size={16}
                className="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-muted-foreground"
                aria-hidden="true"
              />
              <Input
                type="search"
                className="pl-9"
                aria-label={t("搜索工作空间名称或 ID")}
                placeholder={t("搜索工作空间名称或 ID")}
                value={query}
                onChange={(event) => setQuery(event.target.value)}
              />
            </div>
          )}
          {total === 0 && !error && (
            <section className="flex flex-col items-center gap-2 rounded-lg border border-dashed bg-card px-6 py-10 text-center">
              <Boxes
                className="mb-1 text-primary"
                size={28}
                aria-hidden="true"
              />
              <h2 className="text-base font-medium">{t("暂无可访问的工作空间")}</h2>
              <p className="max-w-sm text-sm text-muted-foreground">
                {creationPath
                  ? t("先创建一个工作空间，再添加 Worker、存储桶或数据库连接。")
                  : t("请联系组织管理员创建工作空间并授予访问权限。")}
              </p>
              {creationPath && <div className="mt-3">{createButton}</div>}
            </section>
          )}
          {total > 0 && !available.length && !names.length && !shared.length && (
            <p
              role="status"
              className="text-sm text-muted-foreground"
            >
              {t("没有匹配的工作空间")}
            </p>
          )}
          {!!available.length && (
            <section
              className="space-y-2"
              aria-label={t("可访问的工作空间")}
            >
              <h2 className="text-sm font-medium">
                {t("可访问的工作空间")}{" "}
                <span className="ml-1 text-muted-foreground">{available.length}</span>
              </h2>
              <WorkspaceList
                entries={available}
                organization={organization}
                onSelect={openWorkspace}
              />
            </section>
          )}
          {!!names.length && (
            <section
              className="space-y-2"
              aria-label={t("部门工作空间")}
            >
              <h2 className="text-sm font-medium">{t("部门工作空间")}</h2>
              <ul className="divide-y rounded-md border bg-card">
                {names.map((entry, index) => (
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
          {!!shared.length && (
            <section
              aria-label={t("其他可访问的工作空间")}
              className="space-y-2"
            >
              <h2 className="text-sm font-medium">{t("其他可访问的工作空间")}</h2>
              <WorkspaceList
                entries={shared}
                onSelect={openWorkspace}
              />
            </section>
          )}
        </div>
      )}
      {creationPath && (
        <Dialog
          open={creating}
          onOpenChange={(open) => {
            if (!open) closeCreate();
          }}
        >
          <DialogContent className="max-h-[90dvh] overflow-y-auto">
            <DialogHeader>
              <DialogTitle>{t("创建工作空间")}</DialogTitle>
              <DialogDescription
                className="break-words"
                title={organization && organizationTitle(organization)}
              >
                {t("在 {{organization}} 创建工作空间", {
                  organization: organization?.name || organizationID,
                })}
              </DialogDescription>
            </DialogHeader>
            <form
              className="grid gap-4"
              onSubmit={async (event) => {
                event.preventDefault();
                if (saving || !name.trim()) return;
                setCreateError("");
                setSaving(true);
                try {
                  const created = await api<Workspace>(creationPath, "POST", { name: name.trim() });
                  openWorkspace(created.workspace_id, canEnterManagement);
                } catch (cause) {
                  setCreateError(errorMessage(cause));
                  setSaving(false);
                }
              }}
            >
              <Field label={t("工作空间名称")}>
                <Input
                  value={name}
                  onChange={(event) => setName(event.target.value)}
                  disabled={saving}
                  required
                />
              </Field>
              {!canEnterManagement && (
                <p className="text-sm text-muted-foreground">
                  {t("创建后你可以管理这个工作空间，并为同事分配产品权限。")}
                </p>
              )}
              {createError && (
                <p
                  role="alert"
                  className="text-sm text-destructive"
                >
                  {createError}
                </p>
              )}
              <div className="flex flex-wrap justify-end gap-2">
                <Button
                  type="button"
                  variant="outline"
                  disabled={saving}
                  onClick={closeCreate}
                >
                  {t("取消")}
                </Button>
                <Button disabled={saving || !name.trim()}>
                  {canEnterManagement ? t("创建工作空间并在平台管理中打开") : t("创建工作空间")}
                </Button>
              </div>
            </form>
          </DialogContent>
        </Dialog>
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
                  { user_id: recipient, role: inviteRole },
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
            <SelectField
              label={t("角色")}
              value={inviteRole}
              onChange={setInviteRole}
            >
              <option value="viewer">{t("只读")}</option>
              <option value="developer">{t("Workers 开发与构建")}</option>
            </SelectField>
            <UserPicker
              base={root}
              invite
              value={recipient}
              onChange={setRecipient}
              label={t("用户 ID")}
            />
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
              <span className="block break-all font-mono text-xs text-muted-foreground">
                {entry.workspace_id}
              </span>
            </span>
            <Badge variant={entry.manage_members ? "secondary" : "outline"}>
              {entry.manage_members ? t("可管理协作者") : t("可访问")}
            </Badge>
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

type RouteZone = { id: string; name: string; can_edit: boolean };
function ZoneRoutes({ zone }: { zone: RouteZone }) {
  const [open, setOpen] = useState(false);
  const list = useData<{ result: { id: string; pattern: string; script: string }[] }>(
    open
      ? "/api/v1/cloudflare/client/v4/zones/" + encodeURIComponent(zone.id) + "/workers/routes"
      : "",
    0,
  );
  return (
    <details
      className="rounded-md border bg-card px-4 py-3 text-sm"
      onToggle={(e) => setOpen(e.currentTarget.open)}
    >
      <summary className="cursor-pointer break-all">
        {zone.name} · {zone.can_edit ? t("可编辑路由") : t("只读")}
      </summary>
      <p className="my-2 break-all font-mono text-xs text-muted-foreground">Zone ID · {zone.id}</p>
      {open &&
        (list.error ? (
          <p
            role="alert"
            className="text-destructive"
          >
            {list.error}
          </p>
        ) : list.loading ? (
          <Loading />
        ) : list.data?.result?.length ? (
          <ul className="divide-y">
            {list.data.result.map((route) => (
              <li
                key={route.id}
                className="break-all py-1"
              >
                {route.pattern} → {route.script}
              </li>
            ))}
          </ul>
        ) : (
          <p>{t("暂无 Workers 路由")}</p>
        ))}
    </details>
  );
}

function WorkspaceProducts({
  workspace,
  organizationReference,
}: {
  workspace: Workspace;
  organizationReference: string;
}) {
  const permissions = useData<{ actions: Record<string, boolean>; route_zones?: RouteZone[] }>(
    workspaceBase(workspace) + "/permissions",
    0,
  );
  const zones = permissions.data?.route_zones ?? [];
  const products = workspaceResources.filter(({ action }) => permissions.data?.actions[action]);
  return (
    <>
      <section
        className="mb-6 space-y-3"
        aria-label={t("工作空间资源")}
      >
        <h2 className="font-medium">{t("工作空间资源")}</h2>
        {permissions.loading ? (
          <Loading />
        ) : permissions.error ? (
          <p
            role="alert"
            className="text-sm text-destructive"
          >
            {permissions.error}
          </p>
        ) : products.length ? (
          <div className="grid gap-3 sm:grid-cols-2 xl:grid-cols-4">
            {products.map(({ id, label, icon: Icon }) => (
              <a
                key={id}
                href={workspaceHref(organizationReference, id, {
                  workspace_filter: workspace.workspace_id,
                })}
                className="flex items-center gap-3 rounded-lg border bg-card p-4 text-sm font-medium hover:border-primary/50 hover:bg-secondary/60"
              >
                <span className="grid size-9 shrink-0 place-items-center rounded-md bg-primary/10 text-primary">
                  <Icon
                    size={18}
                    aria-hidden="true"
                  />
                </span>
                {t(label)}
                <ArrowRight
                  size={16}
                  className="ml-auto text-muted-foreground"
                  aria-hidden="true"
                />
              </a>
            ))}
          </div>
        ) : zones.length ? null : (
          <p className="text-sm text-muted-foreground">
            {t("当前没有可在控制台查看的资源，请联系工作空间管理员确认权限。")}
          </p>
        )}
        {zones.length > 0 && (
          <details
            className="space-y-2"
            open={!permissions.data?.actions["worker.hostname.read"]}
          >
            <summary className="cursor-pointer text-sm font-medium">
              {t("Workers 路由区域")} · {zones.length}
            </summary>
            {zones.map((zone) => (
              <ZoneRoutes
                zone={zone}
                key={zone.id}
              />
            ))}
          </details>
        )}
      </section>
      {workspace.manage_members && (
        <WorkspacePolicies
          root={workspaceBase(workspace)}
          zones={zones}
        />
      )}
    </>
  );
}

function WorkspacePolicies({ root, zones }: { root: string; zones: RouteZone[] }) {
  useTranslation();
  const [open, setOpen] = useState(false);
  const [revision, setRevision] = useState(0);
  const [subject, setSubject] = useState("");
  const [kind, setKind] = useState("user");
  const [role, setRole] = useState("workers_read");
  const [zoneID, setZoneID] = useState("");
  const zoneRequired = role === "zone_routes_read" || role === "zone_routes_edit";
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const path = root + "/role-assignments";
  const grants = useData<List<Assignment>>(open ? path : "", revision);
  const catalog = usePermissionCatalog(open);
  const roles = catalog.data?.workspace_roles ?? {};
  const problem = error || grants.error || catalog.error;
  async function change(id?: string) {
    setBusy(true);
    setError("");
    try {
      if (id) await api(path + "/" + encodeURIComponent(id), "DELETE");
      else {
        await api(path, "POST", {
          subject_kind: kind,
          subject_id: subject.trim(),
          role_id: role,
          ...(zoneRequired ? { conditions: { zone_id: zoneID } } : {}),
        });
        setSubject("");
      }
      setRevision((value) => value + 1);
    } catch (cause) {
      setError(errorMessage(cause));
    } finally {
      setBusy(false);
    }
  }
  return (
    <details
      className="mb-4 rounded-md border bg-card px-4 py-3"
      onToggle={(e) => setOpen(e.currentTarget.open)}
    >
      <summary className="cursor-pointer text-sm font-medium">{t("工作空间角色授权")}</summary>
      <p className="mt-3 text-sm text-muted-foreground">
        {t("为本组织的用户或用户组授予产品权限。管理员角色由组织管理员分配。")}
      </p>
      {problem && (
        <p
          role="alert"
          className="mt-2 text-sm text-destructive"
        >
          {problem}
        </p>
      )}
      <form
        className={
          zoneRequired
            ? "my-4 grid items-end gap-3 lg:grid-cols-2"
            : "my-4 grid items-end gap-3 lg:grid-cols-[1fr_1.5fr_1.5fr_auto]"
        }
        onSubmit={(e) => {
          e.preventDefault();
          void change();
        }}
      >
        <SelectField
          label={t("授权主体")}
          value={kind}
          onChange={(value) => {
            setKind(value);
            setSubject("");
          }}
        >
          <option value="user">{t("用户")}</option>
          <option value="group">{t("用户组")}</option>
        </SelectField>
        {kind === "user" ? (
          <UserPicker
            base={root}
            value={subject}
            onChange={setSubject}
            label={t("用户 ID")}
          />
        ) : (
          <Field label={t("用户组 ID")}>
            <Input
              required
              value={subject}
              onChange={(e) => setSubject(e.target.value)}
            />
          </Field>
        )}
        <SelectField
          label={t("角色")}
          value={role}
          onChange={setRole}
        >
          {Object.keys(roles)
            .filter((r) => r !== "workspace_admin")
            .map((r) => (
              <option
                key={r}
                value={r}
              >
                {roleLabel(r)}
              </option>
            ))}
        </SelectField>
        {zoneRequired && (
          <SelectField
            label={t("Workers 路由区域")}
            value={zoneID}
            onChange={setZoneID}
          >
            <option value="">{t("选择 Zone")}</option>
            {zones.map((z) => (
              <option
                key={z.id}
                value={z.id}
              >
                {z.name}
              </option>
            ))}
          </SelectField>
        )}
        <Button
          disabled={
            busy ||
            !roles[role] ||
            !subject.trim() ||
            (zoneRequired && !zones.some((z) => z.id === zoneID))
          }
        >
          {t("授予角色")}
        </Button>
      </form>
      <p className="text-xs text-muted-foreground">
        {t("同一用户的直接授权、用户组和部门权限会叠加。")}
      </p>
      <ul className="mt-4 divide-y border-t">
        {grants.data?.items.map((a) => (
          <li
            key={a.assignment_id}
            className="flex flex-wrap items-center gap-3 py-3 text-sm"
          >
            <span className="min-w-0 flex-1 break-all">
              {a.subject_name || a.subject_id}
              {a.subject_name && (
                <span className="ml-2 text-xs text-muted-foreground">{a.subject_id}</span>
              )}
            </span>
            <span className="break-all">
              {roleLabel(a.role_id)}
              {a.conditions?.zone_id && (
                <span className="ml-2 font-mono text-xs">
                  {zones.find((z) => z.id === a.conditions.zone_id)?.name ?? a.conditions.zone_id}
                </span>
              )}
            </span>
            {!a.revoke_blocked && (
              <Confirm
                label={t("撤销角色")}
                description={t("确认撤销此项工作空间授权？")}
                disabled={busy}
                onConfirm={() => change(a.assignment_id)}
              />
            )}
          </li>
        ))}
      </ul>
    </details>
  );
}
