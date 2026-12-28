import { useTranslation } from "react-i18next";
import { workspaceHref } from "@/lib/workspace-resources";
import { Button } from "@/components/ui/button";
import { Empty } from "./common";

export function EmptyWorkspace({
  organizationReference,
  canCreateWorkspace,
}: {
  organizationReference: string;
  canCreateWorkspace: boolean;
}) {
  const { t } = useTranslation();
  return (
    <Empty
      title={t("当前没有可用的工作空间")}
      description={
        canCreateWorkspace
          ? t("创建资源前，请先创建工作空间。")
          : t("请联系组织管理员创建工作空间并授予访问权限。")
      }
      action={
        canCreateWorkspace ? (
          <Button asChild>
            <a href={workspaceHref(organizationReference, undefined, { create_workspace: "1" })}>
              {t("创建工作空间")}
            </a>
          </Button>
        ) : undefined
      }
    />
  );
}

export function WorkspaceManagementNotice({
  organizationReference,
}: {
  organizationReference: string;
}) {
  const { t } = useTranslation();
  return (
    <div className="mb-4 flex flex-wrap items-center justify-between gap-2 rounded-md border bg-secondary/60 px-4 py-2 text-sm">
      <span>
        {t("普通视图按成员和协作权限列出工作空间。进入平台管理可查看本组织的全部工作空间。")}
      </span>
      <Button
        asChild
        size="sm"
        variant="outline"
      >
        <a href={workspaceHref(organizationReference, undefined, { view: "manage" })}>
          {t("管理本组织的工作空间")}
        </a>
      </Button>
    </div>
  );
}
