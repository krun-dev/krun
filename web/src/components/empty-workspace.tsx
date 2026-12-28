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
