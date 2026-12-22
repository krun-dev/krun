import {
  LayoutDashboard,
  Search,
  Building2,
  Layers3,
  Users,
  UsersRound,
  ShieldCheck,
  ShieldQuestion,
  Activity,
  ShieldAlert,
  KeyRound,
  Boxes,
  HardDrive,
  Database,
  Globe,
  Gauge,
  Server,
  ListChecks,
  Workflow,
  ArrowRightLeft,
  Contact,
  Settings,
  Info,
} from "lucide-react";

export const adminNavigation = [
  { id: "dashboard", name: "平台概览", icon: LayoutDashboard, group: "" },
  { id: "search", name: "全局搜索", icon: Search, group: "" },
  { id: "orgs", name: "组织目录", icon: Building2, group: "组织与身份" },
  { id: "spaces", name: "全平台工作空间", icon: Layers3, group: "组织与身份" },
  { id: "transfers", name: "工作空间迁移", icon: ArrowRightLeft, group: "组织与身份" },
  { id: "users", name: "系统用户", icon: Users, group: "组织与身份" },
  { id: "groups", name: "系统用户组", icon: UsersRound, group: "组织与身份" },
  { id: "roles", name: "管理员授权", icon: ShieldCheck, group: "组织与身份" },
  { id: "workers", name: "全平台 Workers", icon: Boxes, group: "资源管理" },
  { id: "buckets", name: "全平台 Bucket", icon: HardDrive, group: "资源管理" },
  { id: "hyperdrive", name: "全平台 Hyperdrive", icon: Database, group: "资源管理" },
  { id: "domains", name: "全平台域名", icon: Globe, group: "资源管理" },
  { id: "keys", name: "全平台 API 密钥", icon: KeyRound, group: "资源管理" },
  { id: "activity", name: "构建与发布", icon: Workflow, group: "运行与监控" },
  { id: "instances", name: "运行实例", icon: Server, group: "运行与监控" },
  { id: "cleanup", name: "后台清理", icon: ListChecks, group: "运行与监控" },
  { id: "usage", name: "用量与配额", icon: Gauge, group: "运行与监控" },
  { id: "audit", name: "全平台审计", icon: Activity, group: "安全与审计" },
  { id: "risks", name: "密钥风险", icon: ShieldAlert, group: "安全与审计" },
  { id: "diagnose", name: "权限诊断", icon: ShieldQuestion, group: "安全与审计" },
  { id: "directory", name: "身份目录", icon: Contact, group: "平台设置" },
  { id: "info", name: "系统信息", icon: Info, group: "平台设置" },
  { id: "system-config", name: "系统配置", icon: Settings, group: "平台设置" },
] as const;
export type AdminSection = (typeof adminNavigation)[number]["id"];
export function adminHref(page: AdminSection, query: Record<string, string> = {}) {
  const params = new URLSearchParams({ view: "system", page, ...query });
  const workspace = new URLSearchParams(location.search).get("workspace");
  if (workspace) params.set("workspace", workspace);
  return "/?" + params;
}
