import type { Organization } from "./api";
import type { AdminSection } from "./platform";
import { locale, t } from "./i18n";
export type Row = { id: string; [field: string]: string | number | boolean | null };
export type PlatformProps = {
  section: AdminSection;
  orgs: Organization[];
  onSelect: (org: string) => void;
  onCreateOrganization: () => void;
  refresh: number;
  reload: () => void;
  notify: (message: string) => void;
};

export const labels: Record<string, string> = {
  id: "ID",
  kind: "类型",
  name: "名称",
  short_name: "组织短名",
  full_name: "组织全名",
  members: "成员",
  workspaces: "工作空间",
  workers: "Workers",
  buckets: "Bucket",
  email: "邮箱",
  source: "身份来源",
  external_id: "外部身份",
  status: "状态",
  organizations: "组织",
  keys: "有效密钥",
  organization_name: "所属组织",
  organization_id: "组织 ID",
  workspace_id: "工作空间 ID",
  workspace_name: "所属工作空间",
  admins: "工作空间管理员",
  roles: "角色授权",
  path: "路径",
  match_type: "匹配类型",
  worker: "Worker",
  worker_id: "Worker ID",
  pool_id: "资源池 ID",
  enabled: "已启用",
  endpoint: "连接目标",
  bindings: "绑定 Worker",
  source_org_id: "源组织",
  target_org_id: "目标组织",
  source_approver: "源组织审批人",
  target_approver: "目标组织审批人",
  expires_at: "过期时间",
  pool: "资源池",
  state: "状态",
  applied: "已确认",
  lagging: "滞后",
  updated_at: "更新时间",
  env_name: "环境",
  created_at: "创建时间",
  wait_seconds: "等待（秒）",
  seconds: "耗时（秒）",
  account: "资源归属",
  attempts: "尝试次数",
  next_attempt_at: "下次尝试",
  completed_at: "完成时间",
  owner_user_id: "所有者 ID",
  risk: "风险",
  active_builds: "并发构建",
  artifact_bytes: "制品字节",
  builds: "月构建次数",
  worker_limit: "Worker 上限",
  bucket_limit: "Bucket 上限",
  build_limit: "并发构建上限",
  byte_limit: "制品字节上限",
  revision: "修订号",
  version: "生产版本",
  domain_type: "域名类型",
  suffix_id: "后缀 ID",
  gateway_managed: "网关托管",
  finished_at: "结束时间",
  type: "类型",
  claim: "标识字段",
  namespace: "目录命名空间",
  target_id: "目标 ID",
  active: "启用",
};
export function formatValue(key: string, value: Row[string]) {
  if (value === null || value === "" || value === undefined) return "—";
  if (typeof value === "number") return value.toLocaleString(locale());
  if (typeof value === "boolean") return t(value ? "是" : "否");
  if (key.endsWith("_at") && !isNaN(Date.parse(value)))
    return new Date(value).toLocaleString(locale());
  if (key === "risk")
    return value
      .split(", ")
      .map((x) =>
        t(
          (
            { permanent: "长期有效", broad: "通配授权", expiring: "即将到期" } as Record<
              string,
              string
            >
          )[x] || x,
        ),
      )
      .join(" · ");
  return value;
}
