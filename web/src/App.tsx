import { adminNavigation, type AdminSection } from "@/lib/platform";
import { LanguageSwitch } from "@/components/language";
import { OrganizationName, OrganizationNameInput } from "@/components/organization-name";
import { OrganizationSwitcher } from "@/components/organization-switcher";
import { errorMessage, t } from "@/lib/i18n";
import { useTranslation } from "react-i18next";
import { lazy, Suspense, useCallback, useEffect, useState } from "react";
import {
  Activity,
  ArrowUpRight,
  Building2,
  Check,
  BookOpen,
  Clipboard,
  KeyRound,
  GitBranch,
  LayoutDashboard,
  Layers3,
  LogOut,
  PanelLeft,
  Plus,
  Search,
  ShieldCheck,
  Users,
  UsersRound,
} from "lucide-react";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Badge } from "@/components/ui/badge";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { api, APIError, type List, type Me, type Organization, type Provider } from "@/lib/api";
import { AUTH_REQUIRED_EVENT } from "@/lib/auth-required";
import { canOpenSection, type OrganizationPermissions, type Section } from "@/lib/navigation";
import {
  readWorkspaceFilter,
  workspaceHref,
  workspaceResourceGroups,
  workspaceResources,
} from "@/lib/workspace-resources";
import { useSuggestedShortName } from "@/lib/suggested-short-name";
import { cn } from "@/lib/utils";
import { Empty, Field, Loading, Logo, Notice, PageHeader, ThemeToggle } from "@/components/common";
const OAuthConsent = lazy(() =>
  import("@/components/oauth-consent").then((m) => ({
    default: m.OAuthConsent,
  })),
);
const Login = lazy(() =>
  import("@/components/login").then((module) => ({ default: module.Login })),
);
const Home = lazy(() => import("@/components/home").then((module) => ({ default: module.Home })));
const OrganizationInvitationJoin = lazy(() =>
  import("@/components/organization-invitation-join").then((module) => ({
    default: module.OrganizationInvitationJoin,
  })),
);
const IAMPage = lazy(() =>
  import("@/components/management").then((module) => ({
    default: module.IAMPage,
  })),
);
const CheckPage = lazy(() =>
  import("@/components/management").then((module) => ({
    default: module.CheckPage,
  })),
);
const PlatformPage = lazy(() => import("@/components/platform"));
const AuditPage = lazy(() =>
  import("@/components/audit").then((module) => ({
    default: module.AuditPage,
  })),
);
const WorkspacesPage = lazy(() => import("@/components/workspaces"));
const WorkspaceResourcesPage = lazy(() => import("@/components/workspace-resources"));
const WorkersPage = lazy(() =>
  import("@/components/workers").then((m) => ({ default: m.WorkersPage })),
);
const BucketsPage = lazy(() =>
  import("@/components/buckets").then((module) => ({
    default: module.BucketsPage,
  })),
);
const SystemConfigPage = lazy(() => import("@/components/system-config"));
const ResourceInventoryPage = lazy(() => import("@/components/resource-inventory"));
const RepositoryAuthorizations = lazy(() => import("@/components/repository-authorizations"));
const KeysPage = lazy(() =>
  import("@/components/keys").then((module) => ({ default: module.KeysPage })),
);

const navigation: {
  id: Section;
  name: string;
  icon: typeof Users;
  group: string;
}[] = [
  { id: "overview", name: "概览", icon: LayoutDashboard, group: "" },
  { id: "workspaces", name: "工作空间", icon: Layers3, group: "" },
  { id: "members", name: "组织成员", icon: Users, group: "组织管理" },
  { id: "groups", name: "用户组", icon: UsersRound, group: "组织管理" },
  { id: "roles", name: "角色授权", icon: ShieldCheck, group: "组织管理" },
  { id: "check", name: "权限检查", icon: Search, group: "组织管理" },
  { id: "audit", name: "审计记录", icon: Activity, group: "组织管理" },
  { id: "keys", name: "API Keys", icon: KeyRound, group: "个人设置" },
  { id: "git-authorizations", name: "Git 仓库授权", icon: GitBranch, group: "个人设置" },
];
function repositoryCallbackNotice(): string {
  const params = new URLSearchParams(window.location.search);
  if (params.get("repository_status") === "connected") {
    return t("仓库账号连接成功。");
  }
  if (params.get("repository_status") === "error") {
    const code = params.get("error") || "UNKNOWN";
    if (code === "WORKER_REPOSITORY_STATE_INVALID") {
      return t("仓库授权请求已失效，请返回 Git 仓库授权页面重新连接，并在同一浏览器中完成授权。");
    }
    return t("仓库账号连接失败（{{code}}）。", { code });
  }
  return "";
}

export default function App() {
  useTranslation();
  const [me, setMe] = useState<Me | null>(null),
    [providers, setProviders] = useState<Provider[]>([]),
    [development, setDevelopment] = useState(false),
    [orgSelfService, setOrgSelfService] = useState(false),
    [loading, setLoading] = useState(true),
    [fatal, setFatal] = useState("");
  const [catalog, setCatalog] = useState<{ path: string; items: Organization[] } | null>(null),
    [scope, setScope] = useState(
      new URLSearchParams(window.location.search).get("workspace") || "",
    ),
    [section, setSection] = useState<Section>(() => {
      const params = new URLSearchParams(window.location.search);
      const page = params.get("page");
      const known: Section[] = [
        ...adminNavigation.map((n) => n.id),
        "overview",
        "workspaces",
        "orgs",
        "members",
        "groups",
        "roles",
        "keys",
        "git-authorizations",
        "check",
        "audit",
        "users",
        "workers",
        "buckets",
        "system-config",
      ];
      return known.includes(page as Section) ? (page as Section) : "overview";
    }),
    [notice, setNotice] = useState(repositoryCallbackNotice),
    [refresh, setRefresh] = useState(0),
    [menu, setMenu] = useState(false);
  const [workspaceAccount, setWorkspaceAccount] = useState(
    () => new URLSearchParams(location.search).get("account") || "",
  );
  const [workspaceFilter, setWorkspaceFilter] = useState(() =>
    readWorkspaceFilter(new URLSearchParams(location.search)),
  );
  const [organizationsError, setOrganizationsError] = useState("");
  const [systemView, setSystemView] = useState(
    () => new URLSearchParams(window.location.search).get("view") === "system",
  );
  const system = systemView && Boolean(me?.system_admin);
  const [managedReference, setManagedReference] = useState(() => {
    const params = new URLSearchParams(location.search);
    return params.get("view") === "manage" ? params.get("workspace") || "" : "";
  });
  const managing = !system && Boolean(me?.system_admin && managedReference);
  const orgPath = system
    ? "/api/v1/orgs"
    : managing
      ? "/api/v1/orgs/" + encodeURIComponent(managedReference)
      : "/api/v1/orgs?view=mine";
  // Never display the previous view's catalog while the next request is pending.
  const orgsLoaded = catalog?.path === orgPath;
  const orgs = orgsLoaded ? catalog.items : [];
  const workspaceResource =
    !system && section === "workspaces"
      ? workspaceResources.find(
          ({ id }) => id === new URLSearchParams(location.search).get("workspace_resource"),
        )
      : undefined;
  const [inventoryDetail, setInventoryDetail] = useState(() => {
    const params = new URLSearchParams(location.search);
    const section = params.get("page");
    const organization = params.get("inventory_org");
    const id = params.get("inventory_resource");
    if (
      params.get("view") === "system" &&
      organization &&
      id &&
      (section === "workers" || section === "buckets")
    ) {
      return { section, organization, id };
    }
    return null;
  });
  const selection = system && inventoryDetail?.section === section ? inventoryDetail : null;
  const inventoryOrg = orgs.find((organization) => organization.id === selection?.organization);
  const closeInventoryDetail = useCallback(() => setInventoryDetail(null), []);
  const [permissions, setPermissions] = useState<OrganizationPermissions | null>(null);
  const [permissionsError, setPermissionsError] = useState("");
  const [orgDialog, setOrgDialog] = useState(false),
    [orgName, setOrgName] = useState(""),
    [saving, setSaving] = useState(false),
    [copied, setCopied] = useState(false);
  const orgShortName = useSuggestedShortName(orgName, 32);
  const org = orgs.find((organization) => organization.id === scope);
  const orgReference = org?.short_name || scope;
  const permissionOrg = system ? inventoryOrg : org;
  const oauthLogin =
    new URLSearchParams(window.location.search).has("oauth") ||
    new URLSearchParams(window.location.search).has("oauth_device");
  const [joining] = useState(
    () =>
      new URLSearchParams(window.location.search).get("page") === "join" ||
      new URLSearchParams(window.location.hash.slice(1)).has("invite"),
  );
  const notify = useCallback((message: string) => setNotice(message), []);
  const reload = useCallback(() => setRefresh((x) => x + 1), []);
  useEffect(() => {
    const requireLogin = () => {
      setMe(null);
      setCatalog(null);
      setManagedReference("");
      setOrganizationsError("");
      setPermissions(null);
      setSystemView(false);
      setInventoryDetail(null);
      setMenu(false);
      setOrgDialog(false);
      setSaving(false);
      setNotice("");
    };
    window.addEventListener(AUTH_REQUIRED_EVENT, requireLogin);
    return () => window.removeEventListener(AUTH_REQUIRED_EVENT, requireLogin);
  }, []);
  useEffect(() => {
    if (!me || oauthLogin) return;
    const url = new URL(location.href);
    if (!url.searchParams.has("repository_status")) return;
    url.searchParams.delete("repository_status");
    url.searchParams.delete("repository_provider");
    url.searchParams.delete("error");
    url.searchParams.delete("request_id");
    history.replaceState(null, "", url);
  }, [me]);
  useEffect(() => {
    if (system || section !== "workspaces") return;
    function restoreWorkspaceOrganization() {
      const params = new URLSearchParams(location.search);
      if (params.get("page") !== "workspaces") return;
      const reference = params.get("workspace");
      const organization = orgs.find(
        ({ id, short_name }) => id === reference || short_name === reference,
      );
      if (organization) setScope(organization.id);
      setWorkspaceAccount(params.get("account") || "");
      setWorkspaceFilter(readWorkspaceFilter(params));
      setMenu(false);
    }
    window.addEventListener("popstate", restoreWorkspaceOrganization);
    return () => window.removeEventListener("popstate", restoreWorkspaceOrganization);
  }, [section, system, orgs]);
  // Keep the URL in step with the visible section. Navigating used to leave the
  // previous page's parameters behind, so refreshing or sharing a link reopened
  // the wrong page.
  useEffect(() => {
    if (oauthLogin || joining || !me) {
      return;
    }
    const url = new URL(location.href);
    if (system) {
      url.searchParams.set("view", "system");
    } else if (managing) {
      url.searchParams.set("view", "manage");
    } else {
      url.searchParams.delete("view");
    }
    if (!selection && url.searchParams.has("inventory_resource")) {
      for (const parameter of [
        "inventory_org",
        "inventory_resource",
        "environment",
        "worker_tab",
        "repository_pick",
        "configuration",
        "prefix",
      ]) {
        url.searchParams.delete(parameter);
      }
    }
    if (section === "overview") url.searchParams.delete("page");
    else url.searchParams.set("page", section);
    const workspaceResource =
      section === "workspaces" ? url.searchParams.get("workspace_resource") : null;
    if (section !== "workspaces") {
      url.searchParams.delete("account");
      url.searchParams.delete("workspace_resource");
      url.searchParams.delete("workspace_filter");
      if (!system || section !== "audit") url.searchParams.delete("resource");
      url.searchParams.delete("create_resource");
    }
    if (section !== "workers" && workspaceResource !== "workers") {
      url.searchParams.delete("repository_pick");
      url.searchParams.delete("worker");
      url.searchParams.delete("environment");
      url.searchParams.delete("worker_tab");
    }
    if (section !== "buckets" && workspaceResource !== "buckets") {
      url.searchParams.delete("bucket");
      url.searchParams.delete("prefix");
    }
    if (scope) url.searchParams.set("workspace", orgReference);
    else url.searchParams.delete("workspace");
    if (url.toString() !== location.href) history.replaceState(null, "", url);
  }, [section, orgReference, system, managing, selection, me, oauthLogin, joining]);
  useEffect(() => {
    let active = true;
    Promise.all([
      api<{
        providers: Provider[];
        development: boolean;
        organization_self_service?: boolean;
      }>("/api/auth/providers"),
      api<Me>("/api/auth/me").catch((e) => {
        if (e instanceof APIError && e.status === 401) return null;
        throw e;
      }),
    ])
      .then(([p, u]) => {
        if (active) {
          setProviders(p.providers);
          setDevelopment(p.development);
          setOrgSelfService(Boolean(p.organization_self_service));
          setMe(u);
          setLoading(false);
        }
      })
      .catch(() => {
        if (active) {
          setFatal(t("无法连接控制服务，请检查服务状态后刷新。"));
          setLoading(false);
        }
      });
    return () => {
      active = false;
    };
  }, []);
  useEffect(() => {
    if (!me || oauthLogin) return;
    let active = true;
    setOrganizationsError("");
    const organizations = managing
      ? api<Organization>(orgPath).then((item) => [item])
      : api<List<Organization>>(orgPath).then((data) => data.items);
    Promise.all([organizations, api<Me>("/api/auth/me")])
      .then(([data, currentMe]) => {
        if (active) {
          setMe(currentMe);
          setCatalog({ path: orgPath, items: data });
          setScope(
            (current) =>
              data.find((o) => o.id === current || o.short_name === current)?.id ??
              data[0]?.id ??
              "",
          );
        }
      })
      .catch((e) => {
        if (active) setOrganizationsError(errorMessage(e));
      });
    return () => {
      active = false;
    };
  }, [me?.user.user_id, refresh, oauthLogin, orgPath, managing]);
  useEffect(() => {
    const refreshPermissions = () => reload();
    window.addEventListener("focus", refreshPermissions);
    return () => window.removeEventListener("focus", refreshPermissions);
  }, [reload]);
  useEffect(() => {
    setPermissionsError("");
    if (!me || !permissionOrg || oauthLogin) {
      setPermissions(null);
      return;
    }
    // Revalidate the same organization without unmounting its page and losing
    // unsaved forms. A different organization remains closed until its reply.
    setPermissions((current) => (current?.organization_id === permissionOrg.id ? current : null));
    const controller = new AbortController();
    api<OrganizationPermissions>(
      `/api/v1/orgs/${encodeURIComponent(permissionOrg.short_name || permissionOrg.id)}/permissions`,
      "GET",
      undefined,
      controller.signal,
    )
      .then((data) => {
        if (!controller.signal.aborted) {
          setPermissions(data);
        }
      })
      .catch((error) => {
        if (!controller.signal.aborted) {
          setPermissions(null);
          setPermissionsError(errorMessage(error));
        }
      });
    return () => controller.abort();
  }, [
    me?.user.user_id,
    me?.revision,
    permissionOrg?.id,
    permissionOrg?.short_name,
    system,
    refresh,
    oauthLogin,
  ]);
  const canOpen = (page: Section) =>
    (!systemView || system) &&
    canOpenSection(
      page,
      system,
      Boolean(me?.system_admin),
      org?.id ?? "",
      organizationsError || permissionsError ? null : permissions,
    );
  const permissionsReady =
    orgsLoaded && (system || !org || permissions?.organization_id === org.id);
  useEffect(() => {
    if (!joining && me && permissionsReady && !canOpen(section)) {
      if (!system) setSystemView(false);
      setSection(system ? "dashboard" : "overview");
    }
  }, [
    joining,
    me,
    permissionsReady,
    systemView,
    permissions,
    organizationsError,
    permissionsError,
    section,
    system,
    org?.id,
  ]);
  async function mutate(operation: () => Promise<unknown>, message: string) {
    setSaving(true);
    try {
      await operation();
      notify(message);
      reload();
    } catch (e) {
      notify(errorMessage(e));
    } finally {
      setSaving(false);
    }
  }
  // Creation is allowed for system admins always, and for everyone else only
  // when the server enables self-service organizations.
  const canCreateOrg = Boolean(me?.system_admin) || orgSelfService;
  function selectWorkspaceFilter(workspaceID: string) {
    const url = new URL(location.href);
    url.searchParams.delete("account");
    if (workspaceID) url.searchParams.set("workspace_filter", workspaceID);
    else url.searchParams.delete("workspace_filter");
    history.replaceState(null, "", url);
    setWorkspaceAccount("");
    setWorkspaceFilter(workspaceID);
  }
  function clearWorkspaceSelection(keepResource = false) {
    const url = new URL(location.href);
    if (!keepResource) url.searchParams.delete("workspace_resource");
    for (const parameter of [
      "account",
      "workspace_filter",
      "resource",
      "create_resource",
      "worker",
      "worker_tab",
      "workers_tab",
      "environment",
      "repository_pick",
      "configuration",
      "bucket",
      "prefix",
    ]) {
      url.searchParams.delete(parameter);
    }
    if (url.href !== location.href) history.replaceState(null, "", url);
    setWorkspaceAccount("");
    setWorkspaceFilter("");
  }
  function selectOrganization(id: string) {
    if (system) {
      location.assign(workspaceHref(id));
      return;
    }
    if (id !== scope && (section === "workers" || section === "buckets")) {
      location.assign(
        workspaceHref(orgs.find((entry) => entry.id === id)?.short_name || id, section),
      );
      return;
    }
    if (id !== scope) {
      clearWorkspaceSelection(Boolean(workspaceResource));
      setScope(id);
    }
    if (section === "overview" || section === "workspaces") {
      setSection("workspaces");
    }
    setMenu(false);
  }
  function sectionHref(page: Section) {
    const params = new URLSearchParams();
    if (scope) {
      params.set("workspace", orgReference);
    }
    if (system) {
      params.set("view", "system");
    } else if (managing) {
      params.set("view", "manage");
    }
    if (page !== "overview") {
      params.set("page", page);
    }
    const query = params.toString();
    return query ? `/?${query}` : "/";
  }
  const homeHref = sectionHref(system ? "dashboard" : "overview");
  async function copyID() {
    try {
      await navigator.clipboard.writeText(me!.user.user_id);
      setCopied(true);
      setTimeout(() => setCopied(false), 2000);
    } catch {
      notify(t("复制失败，请手动选中用户 ID。"));
    }
  }
  if (!me && !joining && !oauthLogin && window.location.search === "") {
    return (
      <Suspense fallback={<Loading fullScreen />}>
        <Home />
      </Suspense>
    );
  }
  if (loading) return <Loading fullScreen />;
  if (fatal)
    return (
      <div className="m-auto max-w-lg p-10">
        <div className="flex items-center justify-between gap-4">
          <Logo />
          <ThemeToggle />
          <LanguageSwitch />
        </div>
        <p
          role="alert"
          className="mt-8"
        >
          {t(fatal)}
        </p>
        <Button
          className="mt-4"
          onClick={() => window.location.reload()}
        >
          {t("重试")}
        </Button>
      </div>
    );
  if (joining)
    return (
      <Suspense fallback={<Loading fullScreen />}>
        <OrganizationInvitationJoin
          me={me}
          providers={providers}
          development={development}
        />
      </Suspense>
    );
  if (oauthLogin)
    return (
      <Suspense fallback={<Loading fullScreen />}>
        <OAuthConsent
          me={me}
          providers={providers}
          development={development}
          onLogout={() => setMe(null)}
        />
      </Suspense>
    );
  if (!me)
    return (
      <Suspense fallback={<Loading fullScreen />}>
        <Login
          providers={providers}
          development={development}
          error={new URLSearchParams(window.location.search).get("error") ?? undefined}
        />
      </Suspense>
    );
  const base = system ? "/api/v1/system" : `/api/v1/orgs/${encodeURIComponent(orgReference)}`;
  const resourceFilter =
    section === "workspaces" && !workspaceResource ? workspaceAccount : workspaceFilter;
  const workspaceCatalog = managing
    ? "/api/v1/me/workspaces?organization_id=" + encodeURIComponent(scope)
    : "/api/v1/me/workspaces?view=mine";
  const noOrganization = (
    <NoOrganization
      canCreate={canCreateOrg && !managing}
      onCreate={() => setOrgDialog(true)}
      userId={me.user.user_id}
    />
  );
  const canCreateWorkspace =
    Boolean(org) && (Boolean(me.system_admin) || permissions?.actions["workspace.create"] === true);
  const canEnterManagement = Boolean(me.system_admin && org && !system && !managing);
  const resourceBase = inventoryOrg
    ? `/api/v1/orgs/${encodeURIComponent(inventoryOrg.short_name || inventoryOrg.id)}`
    : base;
  const detailNavigation = selection
    ? { id: selection.id, back: closeInventoryDetail }
    : !system && (section === "workers" || section === "buckets")
      ? {
          id:
            new URLSearchParams(location.search).get(section === "workers" ? "worker" : "bucket") ||
            "",
          back: () => location.replace(workspaceHref(orgReference, section)),
        }
      : undefined;
  const canUseResource =
    !selection ||
    (inventoryOrg && canOpenSection(section, false, false, inventoryOrg.id, permissions));
  return (
    <div className="min-h-screen lg:pl-[232px]">
      <aside
        className={cn(
          "fixed inset-y-0 left-0 z-30 w-[232px] flex-col overflow-y-auto overscroll-contain border-r bg-card px-3 py-5 transition-transform lg:translate-x-0",
          menu ? "flex translate-x-0 shadow-lg" : "hidden -translate-x-full lg:flex",
        )}
      >
        <div className="px-3">
          <Logo />
        </div>
        <div className="mt-6">
          <p className="px-2 text-xs font-medium text-muted-foreground">{t("组织管理范围")}</p>
          <OrganizationSwitcher
            searchable={system}
            organizations={orgs}
            value={scope}
            onChange={selectOrganization}
          />
        </div>
        {system ? (
          <>
            <div className="mt-7 px-3 text-[10px] font-semibold uppercase tracking-widest text-primary/80">
              {t("平台管理")}
            </div>
            <nav className="mt-3 grid gap-1">
              {Array.from(new Set(adminNavigation.map((n) => n.group))).map((group) => {
                const links = adminNavigation
                  .filter((n) => n.group === group)
                  .map((n) => (
                    <button
                      key={n.id}
                      onClick={() => {
                        closeInventoryDetail();
                        const url = new URL(location.href);
                        for (const key of [
                          "q",
                          "status",
                          "actor",
                          "resource",
                          "decision",
                          "user_id",
                          "month",
                          "from",
                          "category",
                          "report_after",
                          "report_size",
                        ])
                          url.searchParams.delete(key);
                        history.replaceState(null, "", url);
                        setSection(n.id);
                        setMenu(false);
                      }}
                      className={cn(
                        "flex w-full items-center gap-3 rounded-md px-3 py-2 text-left text-[13px] transition",
                        section === n.id
                          ? "bg-secondary font-medium text-foreground"
                          : "text-muted-foreground hover:bg-secondary/60 hover:text-foreground",
                      )}
                    >
                      <n.icon size={16} />
                      {t(n.name)}
                      {section === n.id && (
                        <span className="ml-auto size-1.5 rounded-full bg-primary" />
                      )}
                    </button>
                  ));
                return group ? (
                  <details
                    key={group}
                    open
                    className="mt-2"
                  >
                    <summary className="cursor-pointer px-3 py-2 text-xs font-medium text-muted-foreground">
                      {t(group)}
                    </summary>
                    {links}
                  </details>
                ) : (
                  <div key="home">{links}</div>
                );
              })}
            </nav>
          </>
        ) : (
          <>
            <div className="mt-7 px-3 text-[10px] font-semibold uppercase tracking-widest text-muted-foreground">
              {t("平台控制台")}
            </div>
            <nav className="mt-3 grid gap-1">
              {[
                ...navigation.filter((n) => n.group === ""),
                ...navigation.filter((n) => n.group === "组织管理"),
                ...navigation.filter((n) => n.group === "个人设置"),
              ]
                .filter((n) => canOpen(n.id))
                .map((n, index, all) => (
                  <div
                    key={n.id}
                    className="contents"
                  >
                    {index > 0 && n.group !== all[index - 1].group && (
                      <div className="mt-5 px-3 pb-1 text-[10px] font-semibold uppercase tracking-widest text-muted-foreground/80">
                        {n.group === "" ? t("通用") : t(n.group)}
                      </div>
                    )}
                    <button
                      aria-current={section === n.id && !workspaceResource ? "page" : undefined}
                      onClick={() => {
                        if (n.id === "workspaces" && (workspaceAccount || workspaceResource)) {
                          if (workspaceResource) {
                            location.assign(workspaceHref(orgReference));
                            return;
                          }
                          clearWorkspaceSelection();
                        }
                        setSection(n.id);
                        setMenu(false);
                      }}
                      className={cn(
                        "flex items-center gap-3 rounded-md px-3 py-2.5 text-left text-[13px] transition",
                        section === n.id && !workspaceResource
                          ? "bg-secondary font-medium text-foreground"
                          : "text-muted-foreground hover:bg-secondary/60 hover:text-foreground",
                      )}
                    >
                      {n.group === "" ? null : <span className="w-[17px] shrink-0" />}
                      <n.icon size={17} />
                      {t(n.name)}
                      {section === n.id && !workspaceResource && (
                        <span className="ml-auto size-1.5 rounded-full bg-primary" />
                      )}
                    </button>
                    {n.id === "workspaces" &&
                      workspaceResourceGroups.map(({ label: group, resources }) => (
                        <div
                          key={group}
                          role="group"
                          aria-label={t(group)}
                          className="mt-3 grid gap-1"
                        >
                          <div className="px-3 text-[10px] font-semibold tracking-widest text-muted-foreground/80">
                            {t(group)}
                          </div>
                          {resources.map(({ id, label, icon: Icon }) => (
                            <a
                              key={id}
                              href={workspaceHref(
                                orgReference,
                                id,
                                resourceFilter ? { workspace_filter: resourceFilter } : {},
                              )}
                              aria-current={workspaceResource?.id === id ? "page" : undefined}
                              className={cn(
                                "flex items-center gap-3 rounded-md px-3 py-2.5 text-[13px]",
                                workspaceResource?.id === id
                                  ? "bg-secondary font-medium text-foreground"
                                  : "text-muted-foreground hover:bg-secondary/60 hover:text-foreground",
                              )}
                            >
                              <Icon
                                size={17}
                                aria-hidden="true"
                              />
                              {t(label)}
                            </a>
                          ))}
                        </div>
                      ))}
                  </div>
                ))}
            </nav>
          </>
        )}
        <a
          href="/docs/"
          className="mt-auto flex items-center gap-3 rounded-md border bg-background px-3 py-3 text-sm font-medium text-primary hover:bg-secondary"
        >
          <BookOpen size={17} />
          {t("使用文档")}
        </a>
      </aside>
      {menu && (
        <button
          className="fixed inset-0 z-20 bg-black/20 lg:hidden"
          aria-label={t("关闭导航")}
          onClick={() => setMenu(false)}
        />
      )}
      <header className="flex h-[56px] items-center justify-between border-b bg-card px-3 sm:px-5 md:px-9">
        <div className="flex min-w-0 flex-1 items-center gap-3">
          <Button
            className="shrink-0 lg:hidden"
            variant="ghost"
            size="icon"
            aria-label={t("打开导航")}
            onClick={() => setMenu(true)}
          >
            <PanelLeft size={18} />
          </Button>
          <nav
            aria-label={t("面包屑")}
            className="min-w-0"
          >
            {!system && section === "workspaces" ? (
              <span
                className="text-sm font-medium"
                aria-current="page"
              >
                {t(workspaceResource?.label || "工作空间")}
              </span>
            ) : (
              <ol className="flex min-w-0 items-center gap-3">
                {!system && (
                  <>
                    <li className="hidden shrink-0 text-sm text-muted-foreground sm:block">
                      <a
                        href={homeHref}
                        className="hover:text-foreground hover:underline"
                      >
                        {t("组织")}
                      </a>
                    </li>
                    <li
                      aria-hidden="true"
                      className="hidden text-muted-foreground/40 sm:block"
                    >
                      /
                    </li>
                  </>
                )}
                <li className="min-w-0 text-sm font-medium">
                  <a
                    href={homeHref}
                    className="block truncate hover:underline"
                  >
                    {system ? (
                      t("平台管理")
                    ) : org ? (
                      <OrganizationName organization={org} />
                    ) : (
                      t("选择组织")
                    )}
                  </a>
                </li>
                <li
                  aria-hidden="true"
                  className="hidden text-muted-foreground/40 xl:block"
                >
                  /
                </li>
                <li className="hidden shrink-0 text-xs text-muted-foreground xl:block">
                  <a
                    href={sectionHref(section)}
                    aria-current="page"
                    className="hover:text-foreground hover:underline"
                  >
                    {t(
                      (system ? adminNavigation : navigation).find((n) => n.id === section)?.name ??
                        "概览",
                    )}
                  </a>
                </li>
              </ol>
            )}
          </nav>
        </div>
        <div className="ml-2 flex shrink-0 items-center gap-1.5 sm:ml-3 sm:gap-3">
          {me.system_admin ? (
            <Button
              variant={system ? "default" : "ghost"}
              className="gap-1.5 px-2.5 text-[12px]"
              aria-label={system ? t("返回组织") : t("平台管理")}
              onClick={() => {
                closeInventoryDetail();
                if (workspaceAccount || workspaceFilter) clearWorkspaceSelection();
                setManagedReference("");
                setSystemView((v) => !v);
                setSection(system ? "workspaces" : "dashboard");
              }}
            >
              <ShieldCheck size={15} />
              <span className="hidden sm:inline">{system ? t("返回组织") : t("平台管理")}</span>
            </Button>
          ) : null}
          <Button
            asChild
            variant="outline"
            size="sm"
            className="gap-1.5 px-2.5"
          >
            <a
              href="/docs/"
              aria-label={t("使用文档")}
            >
              <BookOpen size={16} />
              <span className="hidden sm:inline">{t("使用文档")}</span>
            </a>
          </Button>
          <LanguageSwitch />
          <ThemeToggle />
          {development && (
            <Badge
              variant="outline"
              className="hidden border-primary/25 bg-primary/5 text-primary sm:flex"
            >
              {t("开发环境")}
            </Badge>
          )}
          <div className="hidden size-8 items-center justify-center rounded-full bg-primary/10 text-xs font-semibold text-primary min-[370px]:flex">
            {me.user.name.slice(0, 1).toUpperCase() || "K"}
          </div>
          <span className="hidden max-w-28 truncate text-sm xl:inline">{me.user.name}</span>
          <Button
            size="icon"
            variant="ghost"
            aria-label={t("退出登录")}
            disabled={saving}
            onClick={async () => {
              setSaving(true);
              try {
                await api("/api/auth/logout", "POST", {});
                window.location.assign("/");
              } catch (e) {
                notify(errorMessage(e));
                setSaving(false);
              }
            }}
          >
            <LogOut size={16} />
          </Button>
        </div>
      </header>
      <main className="mx-auto max-w-[1440px] px-5 py-7 md:px-9 md:py-8">
        {notice && (
          <Notice
            message={notice}
            close={() => setNotice("")}
          />
        )}
        {managing && (
          <div className="mb-4 flex flex-wrap items-center justify-between gap-2 rounded-md border bg-secondary/60 px-4 py-2 text-sm">
            <span className="min-w-0 break-words">
              {t("平台管理")} · {org ? <OrganizationName organization={org} /> : managedReference}
            </span>
            <Button
              asChild
              size="sm"
              variant="outline"
            >
              <a href="/?page=workspaces">{t("返回我的组织")}</a>
            </Button>
          </div>
        )}
        {selection && inventoryOrg && (
          <p className="mb-4 text-sm text-muted-foreground">
            {t("所属组织")} · <OrganizationName organization={inventoryOrg} />
          </p>
        )}
        <Suspense fallback={<Loading />}>
          {organizationsError || (permissionsError && !system) ? (
            <div
              role="alert"
              className="grid justify-items-start gap-4"
            >
              <p>{organizationsError || permissionsError}</p>
              <Button onClick={reload}>{t("重试")}</Button>
            </div>
          ) : !permissionsReady || !canOpen(section) ? (
            <Loading />
          ) : section === "workspaces" && workspaceResource ? (
            <WorkspaceResourcesPage
              canEnterManagement={canEnterManagement}
              workspaceCatalog={workspaceCatalog}
              key={`${org?.id || ""}:${workspaceResource.id}`}
              noOrganization={noOrganization}
              resource={workspaceResource}
              filter={workspaceFilter}
              onFilterChange={selectWorkspaceFilter}
              organizationID={org?.id}
              organizationReference={orgReference}
              canCreateWorkspace={canCreateWorkspace}
              notify={notify}
              refresh={refresh}
            />
          ) : section === "workspaces" ? (
            <WorkspacesPage
              canEnterManagement={canEnterManagement}
              workspaceCatalog={
                !managing && org
                  ? workspaceCatalog + "&directory_org=" + encodeURIComponent(org.id)
                  : workspaceCatalog
              }
              key={org?.id || ""}
              noOrganization={noOrganization}
              organization={org}
              organizationReference={orgReference}
              organizations={orgs}
              account={workspaceAccount}
              canCreate={canCreateWorkspace}
            />
          ) : orgs.length === 0 && !system ? (
            noOrganization
          ) : system &&
            !["system-config", "groups", "roles", "keys", "workers", "buckets", "audit"].includes(
              section,
            ) ? (
            <PlatformPage
              key={section}
              section={section as AdminSection}
              orgs={orgs}
              onSelect={selectOrganization}
              refresh={refresh}
              reload={reload}
              notify={notify}
            />
          ) : section === "overview" ? (
            <>
              <PageHeader
                title={t("组织概览")}
                action={
                  canCreateOrg && !managing ? (
                    <Button onClick={() => setOrgDialog(true)}>
                      <Plus size={16} />
                      {t("创建组织")}
                    </Button>
                  ) : undefined
                }
              />
              <div className="grid gap-6 xl:grid-cols-[1.35fr_1fr]">
                <Card className="gap-0 shadow-none">
                  <CardHeader className="border-b pb-5">
                    <CardTitle className="text-base">
                      {t(managing ? "当前组织" : "我的组织")}
                    </CardTitle>
                  </CardHeader>
                  <CardContent className="pt-5">
                    {orgs.length ? (
                      orgs.map((o) => (
                        <button
                          className="mb-2 flex w-full items-center gap-4 rounded-lg border p-4 text-left hover:bg-secondary/50"
                          key={o.id}
                          onClick={() => selectOrganization(o.id)}
                        >
                          <div className="rounded-lg bg-secondary p-2.5">
                            <Building2 size={18} />
                          </div>
                          <div className="min-w-0">
                            <OrganizationName
                              organization={o}
                              className="block text-sm font-medium"
                            />
                            {o.short_name && (
                              <p className="mt-1 font-mono text-[11px] text-muted-foreground">
                                {o.short_name}
                              </p>
                            )}
                          </div>
                          <ArrowUpRight
                            className="ml-auto text-muted-foreground"
                            size={16}
                          />
                        </button>
                      ))
                    ) : (
                      <Empty
                        title={t("尚未加入组织")}
                        description={
                          me.system_admin
                            ? undefined
                            : t("把本地用户 ID 提供给管理员，申请加入组织。")
                        }
                      />
                    )}
                  </CardContent>
                </Card>
                <Card className="gap-0 shadow-none">
                  <CardHeader className="border-b pb-5">
                    <CardTitle className="text-base">{t("当前身份")}</CardTitle>
                  </CardHeader>
                  <CardContent className="grid gap-3 pt-5">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="text-sm font-medium">{me.user.name}</span>
                      <Badge variant="outline">
                        {me.system_admin ? t("系统管理员") : t("平台用户")}
                      </Badge>
                    </div>
                    <div className="mt-1 rounded-lg bg-secondary/70 p-4">
                      <p className="text-xs text-muted-foreground">{t("你的本地用户 ID")}</p>
                      <div className="mt-2 flex items-center gap-2">
                        <code className="min-w-0 break-all text-xs">{me.user.user_id}</code>
                        <Button
                          size="icon"
                          className="ml-auto shrink-0"
                          variant="ghost"
                          aria-label={t("复制用户 ID")}
                          onClick={copyID}
                        >
                          {copied ? <Check size={14} /> : <Clipboard size={14} />}
                        </Button>
                      </div>
                    </div>
                  </CardContent>
                </Card>
              </div>
            </>
          ) : section === "system-config" ? (
            <SystemConfigPage refresh={refresh} />
          ) : !scope && !system ? (
            noOrganization
          ) : ["members", "groups", "roles"].includes(section) ? (
            <IAMPage
              key={scope + section}
              section={section as "members" | "groups" | "roles"}
              base={base}
              scope={system ? "system" : scope}
              system={system}
              canInvite={
                !system &&
                permissions?.actions["member.manage"] === true &&
                permissions?.actions["iam.grant"] === true
              }
              notify={notify}
              refresh={refresh}
              reload={reload}
            />
          ) : section === "git-authorizations" ? (
            <RepositoryAuthorizations
              workspaceCatalog={workspaceCatalog}
              key={scope}
              organizationBase={base}
              organizationID={scope}
              organizationReference={orgReference}
              canCreateWorkspace={canCreateWorkspace}
              refresh={refresh}
              notify={notify}
            />
          ) : section === "keys" ? (
            <KeysPage
              key={base}
              organizations={orgs}
              base={base}
              scope={scope}
              system={system}
              notify={notify}
              refresh={refresh}
              reload={reload}
            />
          ) : system && !selection && (section === "workers" || section === "buckets") ? (
            <ResourceInventoryPage
              key={section}
              section={section}
              organizations={orgs}
              workspace={orgReference}
              refresh={refresh}
            />
          ) : selection &&
            (!inventoryOrg ||
              permissionsError ||
              (permissions?.organization_id === inventoryOrg.id && !canUseResource)) ? (
            <Empty
              title={t("资源不存在或无权访问。")}
              description={permissionsError || ""}
              action={
                <Button
                  variant="outline"
                  onClick={closeInventoryDetail}
                >
                  {t("返回全平台列表")}
                </Button>
              }
            />
          ) : selection && !canUseResource ? (
            <Loading />
          ) : section === "workers" && detailNavigation?.id ? (
            <WorkersPage
              key={`${resourceBase}:${selection?.id || ""}`}
              base={resourceBase}
              detail={detailNavigation}
              canCreate={permissions?.actions["worker.create"] === true}
              domainCatalogHref={workspaceHref(
                inventoryOrg?.short_name || inventoryOrg?.id || orgReference,
                "domains",
              )}
              notify={notify}
            />
          ) : section === "buckets" && detailNavigation?.id ? (
            <BucketsPage
              key={`${resourceBase}:${selection?.id || ""}`}
              base={resourceBase}
              detail={detailNavigation}
              canUpdate={permissions?.actions["storage.bucket.update"] === true}
              canWrite={permissions?.actions["storage.object.write"] === true}
              canDelete={permissions?.actions["storage.object.delete"] === true}
              notify={notify}
            />
          ) : !system && (section === "workers" || section === "buckets") ? (
            <Empty
              title={t("资源不存在或无权访问。")}
              action={
                <Button
                  variant="outline"
                  asChild
                >
                  <a href={workspaceHref(orgReference)}>{t("查看工作空间")}</a>
                </Button>
              }
            />
          ) : section === "check" ? (
            <CheckPage
              scope={scope}
              system={system}
              credentialKind={me.credential_kind}
            />
          ) : (
            <AuditPage
              key={base}
              base={base}
              refresh={refresh}
            />
          )}
        </Suspense>
      </main>
      <Dialog
        open={orgDialog}
        onOpenChange={setOrgDialog}
      >
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{t("创建组织")}</DialogTitle>
            <DialogDescription>{t("组织是团队成员与资源权限的隔离边界。")}</DialogDescription>
          </DialogHeader>
          <form
            className="grid gap-5"
            onSubmit={async (e) => {
              e.preventDefault();
              await mutate(async () => {
                const organization = await api<Organization>("/api/v1/orgs", "POST", {
                  name: orgName,
                  short_name: orgShortName.value,
                });
                selectOrganization(organization.id);
                setOrgDialog(false);
                setOrgName("");
                orgShortName.reset();
              }, t("组织已创建。"));
            }}
          >
            <Field label={t("组织名称")}>
              <OrganizationNameInput
                value={orgName}
                onChange={setOrgName}
              />
            </Field>
            <Field
              label={t("组织短名（可选）")}
              hint={t("根据组织名称自动填写，可修改，最多 32 个字符。创建后固定。")}
            >
              <Input
                value={orgShortName.value}
                onChange={(e) => orgShortName.edit(e.target.value)}
                placeholder="platform"
                maxLength={32}
              />
            </Field>
            <Button
              type="submit"
              disabled={saving}
            >
              {t("创建组织")}
            </Button>
          </form>
        </DialogContent>
      </Dialog>
    </div>
  );
}

// Shown when the signed-in user has no organization yet. Every section is empty
// in that state, so this explains it and offers the one useful action.
function NoOrganization({
  canCreate,
  onCreate,
  userId,
}: {
  canCreate: boolean;
  onCreate: () => void;
  userId: string;
}) {
  const { t } = useTranslation();
  return (
    <section className="mx-auto grid max-w-2xl gap-5 py-10">
      <div className="rounded-lg border border-dashed p-10 text-center">
        <div className="mx-auto w-fit rounded-lg bg-secondary p-3 text-muted-foreground">
          <Building2 size={22} />
        </div>
        <h2 className="mt-4 text-lg font-semibold">{t("你还没有加入任何组织")}</h2>
        <p className="mx-auto mt-2 max-w-md text-sm text-muted-foreground">
          {canCreate
            ? t("组织是团队协作与权限隔离的边界。创建一个组织开始使用。")
            : t("组织是团队协作与权限隔离的边界。请联系管理员邀请你加入现有组织。")}
        </p>
        {canCreate ? (
          <Button
            className="mt-5"
            onClick={onCreate}
          >
            <Plus size={16} />
            {t("创建组织")}
          </Button>
        ) : (
          <div className="mx-auto mt-5 max-w-sm rounded-md border bg-card p-4 text-left">
            <p className="text-xs font-medium text-muted-foreground">
              {t("把你的用户 ID 提供给管理员")}
            </p>
            <code className="mt-1.5 block break-all text-xs">{userId}</code>
          </div>
        )}
      </div>
      {canCreate ? (
        <p className="text-center text-xs text-muted-foreground">
          {t("创建后你会自动成为该组织的管理员。")}
        </p>
      ) : null}
    </section>
  );
}
