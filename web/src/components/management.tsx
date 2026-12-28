import { UserPicker } from "./user-picker";
import { errorMessage, t, environmentLabel, roleLabel, resourceLabel } from "@/lib/i18n";
import { useTranslation } from "react-i18next";
import { useEffect, useState, type ReactNode } from "react";
import {
  ArrowRight,
  Copy,
  LoaderCircle,
  Plus,
  ShieldAlert,
  ShieldCheck,
  Trash2,
  UsersRound,
} from "lucide-react";
import { Button } from "@/components/ui/button";
import {
  OrganizationInvitationDialog,
  OrganizationInvitationList,
} from "./organization-invitations";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Checkbox } from "@/components/ui/checkbox";
import { Badge } from "@/components/ui/badge";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { Tabs, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { api, type Assignment, type Decision, type Group, type List, type User } from "@/lib/api";
import { Empty, Field, Loading, PageHeader, SelectField, StatusBadge } from "./common";

export type Props = {
  canInvite?: boolean;
  base: string;
  scope: string;
  system: boolean;
  notify: (message: string) => void;
  refresh: number;
  reload: () => void;
};
export function useData<T>(path: string, refresh: number) {
  const [data, setData] = useState<T | null>(null),
    [error, setError] = useState(""),
    [loading, setLoading] = useState(true);
  useEffect(() => {
    if (!path) {
      setData(null);
      setError("");
      setLoading(false);
      return;
    }
    let active = true;
    setLoading(true);
    setError("");
    api<T>(path)
      .then((d) => {
        if (active) setData(d);
      })
      .catch((e) => {
        if (active) setError(errorMessage(e));
      })
      .finally(() => {
        if (active) setLoading(false);
      });
    return () => {
      active = false;
    };
  }, [path, refresh]);
  return { data, error, loading };
}
export function usePermissionCatalog(enabled = true) {
  return useData<{
    actions: Record<string, string[]>;
    environments: string[];
    roles?: string[];
    organization_roles?: Record<string, string[]>;
    workspace_roles?: Record<string, string[]>;
  }>(enabled ? "/api/v1/roles" : "", 0);
}

export function EnvironmentConditions({
  environments,
  selected,
  onChange,
}: {
  environments: string[];
  selected: string[];
  onChange: (environments: string[]) => void;
}) {
  useTranslation();
  return (
    <fieldset className="space-y-3">
      <legend className="text-sm font-medium">
        {t("环境条件")}{" "}
        <span className="ml-2 text-xs font-normal text-muted-foreground">
          {t("不选则允许全部环境")}
        </span>
      </legend>
      <div className="flex flex-wrap gap-5">
        {environments.map((env) => (
          <label
            key={env}
            className="flex items-center gap-2 text-xs"
          >
            <Checkbox
              checked={selected.includes(env)}
              onCheckedChange={(value) =>
                onChange(value === true ? [...selected, env] : selected.filter((e) => e !== env))
              }
            />
            {environmentLabel(env)}
          </label>
        ))}
      </div>
    </fieldset>
  );
}

export function ErrorState({ error }: { error: string }) {
  useTranslation();
  return (
    <div
      role="alert"
      className="rounded-lg border border-destructive/25 bg-destructive/10 p-4 text-sm text-destructive"
    >
      {t(error)}
    </div>
  );
}
export function DataTable<T>({
  rows,
  columns,
  getKey,
  className = "",
}: {
  rows: T[];
  columns: { title: string; render: (row: T) => ReactNode }[];
  getKey: (row: T) => string;
  className?: string;
}) {
  useTranslation();
  return (
    <div className={`overflow-hidden rounded-lg border bg-card ${className}`}>
      <Table>
        <TableHeader>
          <TableRow>
            {columns.map((c) => (
              <TableHead
                key={c.title}
                className="h-11 bg-secondary/30 text-xs"
              >
                {c.title}
              </TableHead>
            ))}
          </TableRow>
        </TableHeader>
        <TableBody>
          {rows.map((row) => (
            <TableRow key={getKey(row)}>
              {columns.map((c) => (
                <TableCell
                  key={c.title}
                  className="py-4"
                >
                  {c.render(row)}
                </TableCell>
              ))}
            </TableRow>
          ))}
        </TableBody>
      </Table>
    </div>
  );
}
export function ID({ value }: { value: string }) {
  useTranslation();
  return <code className="break-all text-[11px] text-muted-foreground">{value}</code>;
}
function ambiguousNames(entries: Iterable<readonly [string, string]>) {
  const idsByName = new Map<string, string>();
  const ambiguous = new Set<string>();
  for (const [id, name] of entries) {
    const other = idsByName.get(name);
    if (other && other !== id) ambiguous.add(name);
    idsByName.set(name, id);
  }
  return ambiguous;
}

function CopyID({
  value,
  label,
  notify,
}: {
  value: string;
  label: string;
  notify: Props["notify"];
}) {
  return (
    <Button
      type="button"
      variant="ghost"
      size="icon-sm"
      title={value}
      aria-label={label}
      onClick={async () => {
        try {
          await navigator.clipboard.writeText(value);
          notify(t("已复制"));
        } catch {
          notify(t("复制失败，请手动复制。") + " " + value);
        }
      }}
    >
      <Copy size={14} />
    </Button>
  );
}

export function Confirm({
  label,
  description,
  onConfirm,
  disabled,
}: {
  label: string;
  description: string;
  onConfirm: () => Promise<void>;
  disabled?: boolean;
}) {
  useTranslation();
  const [open, setOpen] = useState(false),
    [busy, setBusy] = useState(false);
  return (
    <>
      <Button
        variant="ghost"
        size="sm"
        disabled={disabled}
        onClick={() => setOpen(true)}
        className="text-muted-foreground"
      >
        <Trash2 size={14} />
        {label}
      </Button>
      <Dialog
        open={open}
        onOpenChange={setOpen}
      >
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{label}</DialogTitle>
            <DialogDescription>{description}</DialogDescription>
          </DialogHeader>
          <div className="mt-3 flex justify-end gap-2">
            <Button
              variant="outline"
              onClick={() => setOpen(false)}
            >
              {t("取消")}
            </Button>
            <Button
              variant="destructive"
              disabled={busy}
              onClick={async () => {
                setBusy(true);
                try {
                  await onConfirm();
                  setOpen(false);
                } finally {
                  setBusy(false);
                }
              }}
            >
              {t("确认")}
              {label}
            </Button>
          </div>
        </DialogContent>
      </Dialog>
    </>
  );
}

export function IAMPage({ section, ...p }: Props & { section: "members" | "groups" | "roles" }) {
  useTranslation();
  const { data, error, loading } = useData<List<User | Group | Assignment>>(
    p.base + "/" + (section === "roles" ? "role-assignments" : section),
    p.refresh,
  );
  const groups = section === "groups" ? ((data?.items as Group[] | undefined) ?? []) : [];
  const ambiguousGroups = ambiguousNames(groups.map((group) => [group.id, group.name]));
  const ambiguousMembers = new Map(
    groups.map((group) => [group.id, ambiguousNames(Object.entries(group.member_names ?? {}))]),
  );
  const assignments = section === "roles" ? ((data?.items as Assignment[] | undefined) ?? []) : [];
  const ambiguousSubjects = ambiguousNames(
    assignments.flatMap((item) =>
      item.subject_name ? [[item.subject_id, item.subject_name] as const] : [],
    ),
  );
  const ambiguousScopes = ambiguousNames(
    assignments.flatMap((item) =>
      item.scope_name ? [[item.scope_id, item.scope_name] as const] : [],
    ),
  );
  const [open, setOpen] = useState(false),
    [busy, setBusy] = useState(false),
    [name, setName] = useState(""),
    [user, setUser] = useState(""),
    [group, setGroup] = useState(""),
    [subjectKind, setSubjectKind] = useState("user"),
    [zoneID, setZoneID] = useState(""),
    [role, setRole] = useState(p.system ? "system_admin" : "viewer"),
    [scopeKind, setScopeKind] = useState(p.system ? "system" : "organization"),
    [scopeID, setScopeID] = useState(""),
    [envs, setEnvs] = useState<string[]>([]);
  const zoneRequired =
    scopeKind === "workspace" && (role === "zone_routes_read" || role === "zone_routes_edit");
  const canLimitEnvironments =
    section === "roles" &&
    !p.system &&
    scopeKind !== "workspace" &&
    (role === "resource_editor" || role === "viewer");
  const catalog = usePermissionCatalog(section === "roles" && !p.system);
  const productRoles = catalog.data?.workspace_roles ?? {};
  const availableRoles = p.system
    ? ["system_admin"]
    : scopeKind === "workspace"
      ? Object.keys(productRoles)
      : scopeKind === "organization"
        ? (catalog.data?.roles ?? ["viewer"]).filter((r) => r !== "system_admin")
        : ["viewer", "resource_editor"];
  const environments = catalog.data?.environments ?? [];
  const environmentConditionsReady = !catalog.loading && !catalog.error && environments.length > 0;
  const [membersView, setMembersView] = useState("members");
  const labels = {
    members: {
      title: t("组织成员"),
      description: t("成员资格与角色分别管理，加入组织后按需授予权限。"),
      action: t("添加成员"),
    },
    groups: {
      title: p.system ? t("系统用户组") : t("用户组"),
      description: t("把共同协作的成员放进用户组，通过角色统一授予权限。"),
      action: t("创建用户组"),
    },
    roles: {
      title: p.system ? t("管理员授权") : t("角色授权"),
      description: p.system
        ? t("授予系统管理员后，用户可以管理整个平台。")
        : t("为用户或用户组分配固定角色，并明确组织、资源与环境范围。"),
      action: t("授予角色"),
    },
  };
  const l = labels[section];
  async function run(fn: () => Promise<unknown>, message: string) {
    setBusy(true);
    try {
      await fn();
      p.notify(message);
      p.reload();
    } catch (e) {
      p.notify(errorMessage(e));
    } finally {
      setBusy(false);
    }
  }
  async function submit() {
    if (canLimitEnvironments && !environmentConditionsReady) return;
    await run(async () => {
      if (section === "members") await api(p.base + "/members", "POST", { user_id: user });
      if (section === "groups") await api(p.base + "/groups", "POST", { name });
      if (section === "roles")
        await api(p.base + "/role-assignments", "POST", {
          subject_kind: subjectKind,
          subject_id: user,
          role_id: role,
          scope_kind: scopeKind,
          scope_id: scopeKind === "organization" || scopeKind === "system" ? p.scope : scopeID,
          conditions: {
            environments: canLimitEnvironments ? envs : [],
            ...(zoneRequired ? { zone_id: zoneID.trim() } : {}),
          },
        });
      setOpen(false);
      setName("");
      setUser("");
    }, t("已保存。"));
  }
  if (p.system && section === "members")
    return (
      <Empty
        title={t("系统空间没有组织成员")}
        description={t("在系统用户中管理账号，在系统用户组和角色授权中管理系统管理员。")}
      />
    );
  return (
    <>
      <PageHeader
        title={l.title}
        description={l.description}
        action={
          <div className="flex flex-wrap gap-2">
            {section === "members" && p.canInvite ? (
              <OrganizationInvitationDialog
                base={p.base}
                notify={p.notify}
                reload={p.reload}
              />
            ) : null}
            <Button
              variant={section === "members" ? "outline" : "default"}
              onClick={() => {
                setEnvs([]);
                setOpen(true);
              }}
            >
              <Plus size={16} />
              {l.action}
            </Button>
          </div>
        }
      />
      {section === "members" ? (
        <Tabs
          value={membersView}
          onValueChange={setMembersView}
          className="mb-5"
        >
          <TabsList>
            <TabsTrigger value="members">{t("成员")}</TabsTrigger>
            <TabsTrigger value="invitations">{t("邀请链接")}</TabsTrigger>
          </TabsList>
        </Tabs>
      ) : null}
      {section === "members" && membersView === "invitations" ? (
        <OrganizationInvitationList
          base={p.base}
          notify={p.notify}
          reload={p.reload}
          refresh={p.refresh}
          canManage={Boolean(p.canInvite)}
        />
      ) : loading ? (
        <Loading />
      ) : error ? (
        <ErrorState error={t(error)} />
      ) : !data?.items.length ? (
        <Empty
          title={t("暂无{{v0}}", { v0: l.title })}
          action={
            <Button
              variant="outline"
              onClick={() => setOpen(true)}
            >
              {l.action}
            </Button>
          }
        />
      ) : section === "members" ? (
        <DataTable
          rows={data.items as User[]}
          getKey={(u) => u.user_id}
          columns={[
            {
              title: t("成员"),
              render: (u) => (
                <div>
                  <p className="font-medium">{u.name || u.user_id}</p>
                  <p className="mt-1 text-xs text-muted-foreground">{u.email || t("未提供邮箱")}</p>
                </div>
              ),
            },
            {
              title: t("本地用户 ID"),
              render: (u) => <ID value={u.user_id} />,
            },
            {
              title: t("身份来源"),
              render: (u) => (
                <div className="flex flex-wrap gap-2">
                  <Badge variant="outline">{u.source_id}</Badge>
                  {u.membership && <Badge variant="outline">{roleLabel(u.membership)}</Badge>}
                  {u.directory_synced && !u.directory_only && (
                    <Badge variant="outline">{t("由部门同步")}</Badge>
                  )}
                </div>
              ),
            },
            {
              title: t("状态"),
              render: (u) => <StatusBadge active={u.status === "active"} />,
            },
            {
              title: t("操作"),
              render: (u) =>
                u.directory_only ? (
                  t("由部门同步")
                ) : (
                  <Confirm
                    label={t("移除")}
                    description={t(
                      "移除成员会同时清理本组织用户组成员关系和直接角色授权。已有 Key 将失去对应权限。",
                    )}
                    onConfirm={() =>
                      run(() => api(p.base + "/members/" + u.user_id, "DELETE"), t("成员已移除。"))
                    }
                  />
                ),
            },
          ]}
        />
      ) : section === "groups" ? (
        <div className="grid gap-5 md:grid-cols-2">
          {groups.map((g) => (
            <Card
              key={g.id}
              className="gap-0 shadow-none"
            >
              <CardHeader className="pb-4">
                <div className="flex items-center justify-between">
                  <div className="flex items-center gap-3">
                    <div className="rounded-lg bg-primary/5 p-2.5 text-primary">
                      <UsersRound size={20} />
                    </div>
                    <div>
                      <div className="flex items-center gap-1">
                        <CardTitle className="break-all text-base">{g.name}</CardTitle>
                        <CopyID
                          value={g.id}
                          label={t("复制用户组 ID")}
                          notify={p.notify}
                        />
                      </div>
                      <CardDescription className="mt-1">
                        {t("{{count}} 位成员", { count: g.members.length })}
                      </CardDescription>
                      {ambiguousGroups.has(g.name) && <ID value={g.id} />}
                    </div>
                  </div>
                  <Confirm
                    label={t("删除")}
                    description={t("此组关联的角色授权也将删除。")}
                    onConfirm={() =>
                      run(() => api(p.base + "/groups/" + g.id, "DELETE"), t("用户组已删除。"))
                    }
                  />
                </div>
              </CardHeader>
              <CardContent className="grid gap-3 border-t pt-4">
                {g.members.length ? (
                  g.members.map((u) => {
                    const name = g.member_names?.[u];
                    return (
                      <div
                        key={u}
                        className="flex items-center justify-between gap-2 rounded-md bg-secondary/60 px-3 py-1"
                      >
                        <div className="flex min-w-0 items-center gap-1">
                          <div className="grid">
                            {name && <span className="break-all text-sm">{name}</span>}
                            {(!name || ambiguousMembers.get(g.id)?.has(name)) && <ID value={u} />}
                          </div>
                          <CopyID
                            value={u}
                            label={t("复制用户 ID")}
                            notify={p.notify}
                          />
                        </div>
                        <Confirm
                          label={t("移出")}
                          description={t("用户将失去通过此组取得的权限，其他直接角色授权保留。")}
                          onConfirm={() =>
                            run(
                              () => api(`${p.base}/groups/${g.id}/members/${u}`, "DELETE"),
                              t("成员已移出。"),
                            )
                          }
                        />
                      </div>
                    );
                  })
                ) : (
                  <p className="py-3 text-xs text-muted-foreground">
                    {t("还没有成员。添加成员后，再为此组分配角色。")}
                  </p>
                )}
                <div className="flex gap-2">
                  <UserPicker
                    base={p.base}
                    hideLabel
                    label={t("加入 {{v0}} 的用户 ID", { v0: g.name })}
                    value={group === g.id ? user : ""}
                    onChange={(id) => {
                      setGroup(g.id);
                      setUser(id);
                    }}
                  />
                  <Button
                    variant="outline"
                    disabled={busy || group !== g.id || !user}
                    onClick={() =>
                      run(async () => {
                        await api(
                          `${p.base}/groups/${g.id}/members/${encodeURIComponent(user)}`,
                          "PUT",
                          {},
                        );
                        setUser("");
                      }, t("成员已加入用户组。"))
                    }
                  >
                    {t("添加")}
                  </Button>
                </div>
              </CardContent>
            </Card>
          ))}
        </div>
      ) : (
        <DataTable
          rows={assignments}
          getKey={(a) => a.assignment_id}
          columns={[
            {
              title: t("主体"),
              render: (a) => (
                <div>
                  <Badge
                    variant="outline"
                    className="mb-1"
                  >
                    {a.subject_kind === "group" ? t("用户组") : t("用户")}
                  </Badge>
                  <div>
                    <div className="flex items-center gap-1">
                      <div className="grid">
                        {a.subject_name && (
                          <span className="break-all text-sm">{a.subject_name}</span>
                        )}
                        {(!a.subject_name || ambiguousSubjects.has(a.subject_name)) && (
                          <ID value={a.subject_id} />
                        )}
                      </div>
                      <CopyID
                        value={a.subject_id}
                        label={t("复制授权对象 ID")}
                        notify={p.notify}
                      />
                    </div>
                  </div>
                </div>
              ),
            },
            {
              title: t("角色"),
              render: (a) => (
                <Badge
                  className="bg-primary/5 text-primary"
                  variant="secondary"
                >
                  {roleLabel(a.role_id)}
                </Badge>
              ),
            },
            {
              title: t("范围"),
              render: (a) => (
                <div>
                  <p className="text-xs">{resourceLabel(a.scope_kind)}</p>
                  {a.conditions?.zone_id && (
                    <p className="break-all font-mono text-xs">Zone ID · {a.conditions.zone_id}</p>
                  )}
                  {a.scope_kind !== "system" && (
                    <div className="flex items-center gap-1">
                      <div className="grid">
                        {a.scope_name && <span className="break-all text-sm">{a.scope_name}</span>}
                        {(!a.scope_name || ambiguousScopes.has(a.scope_name)) && (
                          <ID value={a.scope_id} />
                        )}
                      </div>
                      <CopyID
                        value={a.scope_id}
                        label={t("复制授权范围 ID")}
                        notify={p.notify}
                      />
                    </div>
                  )}
                </div>
              ),
            },
            {
              title: t("环境"),
              render: (a) => (
                <span className="text-xs">
                  {a.conditions.environments?.map(environmentLabel).join(", ") || t("全部环境")}
                </span>
              ),
            },
            {
              title: t("操作"),
              render: (a) => (
                <div className="grid justify-items-start gap-1">
                  <Confirm
                    label={t("撤销")}
                    description={t("该用户或用户组将失去此项授权。")}
                    disabled={a.revoke_blocked}
                    onConfirm={() =>
                      run(
                        () => api(p.base + "/role-assignments/" + a.assignment_id, "DELETE"),
                        t("角色授权已撤销。"),
                      )
                    }
                  />
                  {a.revoke_blocked && (
                    <p className="max-w-56 text-xs text-muted-foreground">
                      {t("请先将组织管理员角色授予另一名有效成员。")}
                    </p>
                  )}
                </div>
              ),
            },
          ]}
        />
      )}
      <Dialog
        open={open}
        onOpenChange={(value) => {
          setOpen(value);
          if (!value) setUser("");
        }}
      >
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{l.action}</DialogTitle>
            <DialogDescription>{l.description}</DialogDescription>
          </DialogHeader>
          <form
            className="grid gap-5"
            onSubmit={(e) => {
              e.preventDefault();
              void submit();
            }}
          >
            {section === "groups" ? (
              <Field label={t("用户组名称")}>
                <Input
                  required
                  value={name}
                  onChange={(e) => setName(e.target.value)}
                  placeholder={t("例如：Platform Developers")}
                  maxLength={128}
                />
              </Field>
            ) : (
              <>
                {section === "roles" && (
                  <Field label={t("授权主体")}>
                    <SelectField
                      value={subjectKind}
                      onChange={(value) => {
                        setUser("");
                        setSubjectKind(value);
                      }}
                    >
                      <option value="user">{t("用户")}</option>
                      <option value="group">{t("用户组")}</option>
                    </SelectField>
                  </Field>
                )}
                {section === "roles" && subjectKind === "group" ? (
                  <Field
                    label={t("用户组 ID")}
                    hint={t("在用户组页面点击复制用户组 ID。")}
                  >
                    <Input
                      required
                      value={user}
                      onChange={(e) => setUser(e.target.value)}
                      placeholder="grp-…"
                    />
                  </Field>
                ) : (
                  <UserPicker
                    base={p.base}
                    invite={section === "members"}
                    label={t("本地用户 ID")}
                    value={user}
                    onChange={setUser}
                  />
                )}
                {section === "roles" && (
                  <>
                    {!p.system && (
                      <Field label={t("资源范围")}>
                        <SelectField
                          value={scopeKind}
                          onChange={(value) => {
                            setZoneID("");
                            setScopeKind(value);
                            setScopeID("");
                            setEnvs([]);
                            setRole(value === "workspace" ? "workers_read" : "viewer");
                          }}
                        >
                          <option value="organization">{t("整个组织")}</option>
                          {productRoles.workers_read && (
                            <option value="workspace">{t("指定工作空间")}</option>
                          )}
                          <option value="worker">{t("指定Worker")}</option>
                          <option value="model">{t("指定模型目录条目")}</option>
                        </SelectField>
                      </Field>
                    )}
                    {!p.system && scopeKind !== "organization" && (
                      <Field label={scopeKind === "workspace" ? t("工作空间 ID") : t("资源 ID")}>
                        <Input
                          required
                          value={scopeID}
                          onChange={(e) => {
                            setZoneID("");
                            setScopeID(e.target.value);
                          }}
                        />
                      </Field>
                    )}
                    <Field
                      label={t("角色")}
                      hint={
                        scopeKind === "workspace"
                          ? t("同一用户的直接授权、用户组和部门权限会叠加。")
                          : role === "organization_super_admin"
                            ? t("管理组织、成员和授权。访问工作空间需要另行授权。")
                            : role === "all_workspaces_admin"
                              ? t("管理本组织现有和未来的全部工作空间，不授予组织管理权限。")
                              : role === "organization_admin"
                                ? t("仅管理组织设置，不授予工作空间权限。")
                                : scopeKind === "organization" &&
                                    (role === "resource_editor" || role === "viewer")
                                  ? t("组织直属资源可用，工作空间需单独授权。")
                                  : undefined
                      }
                    >
                      <SelectField
                        ariaLabel={t("角色")}
                        value={role}
                        onChange={setRole}
                      >
                        {availableRoles.map((r) => (
                          <option
                            key={r}
                            value={r}
                          >
                            {roleLabel(r)}
                          </option>
                        ))}
                      </SelectField>
                    </Field>
                    {zoneRequired && (
                      <Field
                        label={t("Zone ID")}
                        hint={t(
                          "从该工作空间的路由区域列表复制 Zone ID。绑定 Worker 还需要该 Worker 的编辑权限。",
                        )}
                      >
                        <Input
                          required
                          pattern="[a-f0-9]{32}"
                          value={zoneID}
                          onChange={(event) => setZoneID(event.target.value)}
                        />
                      </Field>
                    )}
                    {!p.system && (scopeKind === "workspace" || scopeKind === "organization") && (
                      <p className="max-h-24 overflow-y-auto break-words text-xs text-muted-foreground">
                        {(scopeKind === "workspace"
                          ? productRoles[role]
                          : catalog.data?.organization_roles?.[role]
                        )?.join(" · ")}
                      </p>
                    )}
                    {!p.system && (
                      <>
                        {canLimitEnvironments &&
                          (catalog.loading ? (
                            <Loading />
                          ) : catalog.error ? (
                            <ErrorState error={catalog.error} />
                          ) : (
                            <EnvironmentConditions
                              environments={environments}
                              selected={envs}
                              onChange={setEnvs}
                            />
                          ))}
                      </>
                    )}
                  </>
                )}
              </>
            )}
            <Button
              type="submit"
              disabled={busy || (canLimitEnvironments && !environmentConditionsReady)}
            >
              {busy && (
                <LoaderCircle
                  size={16}
                  className="animate-spin"
                />
              )}
              {t("保存")}
            </Button>
          </form>
        </DialogContent>
      </Dialog>
    </>
  );
}

export function CheckPage({
  scope,
  system,
  credentialKind,
}: {
  scope: string;
  system: boolean;
  credentialKind: string;
}) {
  useTranslation();
  const [kind, setKind] = useState(system ? "system" : "organization"),
    [id, setID] = useState(scope),
    [action, setAction] = useState(system ? "system.role.read" : "organization.read"),
    [selectedEnvironment, setEnvironment] = useState(""),
    [decision, setDecision] = useState<Decision | null>(null),
    [error, setError] = useState(""),
    [busy, setBusy] = useState(false);
  const catalog = usePermissionCatalog();
  const environments = catalog.data?.environments ?? [];
  const environment = environments.includes(selectedEnvironment)
    ? selectedEnvironment
    : (environments[0] ?? "");
  useEffect(() => {
    setKind(system ? "system" : "organization");
    setID(scope);
    setAction(system ? "system.role.read" : "organization.read");
    setDecision(null);
  }, [scope, system]);
  return (
    <>
      <PageHeader
        title={t("权限检查")}
        description={t("检查当前账号能否在指定环境中对资源执行某项操作。")}
      />
      <div className="grid gap-6 lg:grid-cols-[1fr_1fr]">
        <Card className="shadow-none">
          <CardHeader>
            <CardTitle className="text-base">{t("检查对象")}</CardTitle>
          </CardHeader>
          <CardContent>
            <form
              className="grid gap-5"
              onSubmit={async (e) => {
                e.preventDefault();
                if (!environment || catalog.loading || catalog.error) return;
                setBusy(true);
                setError("");
                setDecision(null);
                try {
                  setDecision(
                    await api<Decision>("/api/v1/authz/check", "POST", {
                      resource_kind: kind,
                      resource_id: id,
                      action,
                      environment,
                    }),
                  );
                } catch (e) {
                  setError(errorMessage(e));
                } finally {
                  setBusy(false);
                }
              }}
            >
              <Field label={t("资源类型")}>
                <SelectField
                  value={kind}
                  onChange={setKind}
                >
                  {["system", "organization", "workspace", "worker", "model", "api_key"].map(
                    (k) => (
                      <option
                        key={k}
                        value={k}
                      >
                        {resourceLabel(k)}
                      </option>
                    ),
                  )}
                </SelectField>
              </Field>
              <Field label={t("资源 ID")}>
                <Input
                  required
                  value={id}
                  onChange={(e) => setID(e.target.value)}
                />
              </Field>
              <Field label={t("动作")}>
                <Input
                  required
                  value={action}
                  onChange={(e) => setAction(e.target.value)}
                  placeholder="worker.read"
                />
              </Field>
              <Field label={t("目标环境")}>
                <SelectField
                  value={environment}
                  disabled={!environment || catalog.loading || !!catalog.error}
                  onChange={setEnvironment}
                >
                  {environments.map((env) => (
                    <option
                      key={env}
                      value={env}
                    >
                      {environmentLabel(env)}
                    </option>
                  ))}
                </SelectField>
              </Field>
              {catalog.loading && <Loading />}
              {catalog.error && <ErrorState error={catalog.error} />}
              <Button
                disabled={busy || !environment || catalog.loading || !!catalog.error}
                type="submit"
              >
                {t("检查权限")}
                <ArrowRight size={16} />
              </Button>
            </form>
          </CardContent>
        </Card>
        <Card className="shadow-none">
          <CardHeader>
            <CardTitle className="text-base">{t("检查结果")}</CardTitle>
          </CardHeader>
          <CardContent>
            {error ? (
              <ErrorState error={t(error)} />
            ) : decision ? (
              <div>
                <div
                  className={`mb-6 rounded-lg border p-6 ${decision.allowed ? "border-emerald-200 bg-emerald-50 dark:border-emerald-800 dark:bg-emerald-950" : "border-red-200 bg-red-50 dark:border-red-800 dark:bg-red-950"}`}
                >
                  {decision.allowed ? (
                    <ShieldCheck
                      className="mb-3 text-emerald-600 dark:text-emerald-400"
                      size={28}
                    />
                  ) : (
                    <ShieldAlert
                      className="mb-3 text-red-600 dark:text-red-400"
                      size={28}
                    />
                  )}
                  <h3 className="text-xl font-semibold">
                    {decision.allowed ? t("允许访问") : t("拒绝访问")}
                  </h3>
                  {decision.reason === "OAUTH_SCOPE" && (
                    <p className="mt-2 text-sm text-muted-foreground">
                      {t("当前登录凭据未获准执行此操作。")}
                    </p>
                  )}
                </div>
                {!decision.allowed && decision.reason !== "OAUTH_SCOPE" && (
                  <ul className="grid gap-2 text-sm">
                    {!decision.user_allowed && <li>{t("当前账号未获准执行此操作。")}</li>}
                    {credentialKind === "api_key" && !decision.key_allowed && (
                      <li>{t("当前 API Key 未获准执行此操作。")}</li>
                    )}
                  </ul>
                )}
              </div>
            ) : (
              <Empty title={t("等待检查")} />
            )}
          </CardContent>
        </Card>
      </div>
    </>
  );
}
