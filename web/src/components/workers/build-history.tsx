import { HistoryPagination, HistoryStatus, useHistoryPage } from "./history-pagination";
import { Check, Clock, FileText, History, LoaderCircle, Rocket, Split } from "lucide-react";
import { t } from "@/lib/i18n";
import { shortID, type Build, type WorkerData, type Environment } from "@/lib/workers";
import {
  isActivating,
  groupBuilds,
  type BuildMetadata,
  type DeploymentLabel,
} from "@/lib/build-groups";
import { cn } from "@/lib/utils";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { Status } from "./shared";
import { BuildVersionMenu } from "./version-create";

function Deployment({ deployment }: { deployment: DeploymentLabel }) {
  const { id, status, percentage } = deployment;
  const Icon = {
    当前版本: Check,
    灰度版本: Split,
    历史版本: History,
    生效中: Clock,
    上次已确认: History,
  }[status];
  return (
    <div>
      <div
        className={cn(
          "flex items-center gap-1.5 text-xs font-medium text-muted-foreground",
          (status === "当前版本" || status === "灰度版本") && "text-primary",
          status === "生效中" && "text-amber-700 dark:text-amber-400",
        )}
      >
        <Icon size={14} />
        {t(status)}
        {percentage !== undefined && <span>· {t("{{percentage}}% 流量", { percentage })}</span>}
      </div>
      <code
        className="text-xs"
        title={id}
      >
        {shortID(id)}
      </code>
    </div>
  );
}

function GroupVersions({
  deployments,
  builds,
  count,
  enabled,
}: {
  deployments: DeploymentLabel[];
  builds: Build[];
  count: number;
  enabled: boolean;
}) {
  const first = builds[0];
  const visible = deployments.filter((d) => d.status !== "历史版本");
  const history = deployments.slice(Math.max(visible.length, 1));
  const serving = deployments.some((d) => d.percentage !== undefined && d.percentage > 0);
  return (
    <TableCell
      rowSpan={builds.length}
      className={cn(
        "min-w-48 border-r px-4 py-3 max-md:col-span-2 max-md:border-r-0 max-md:border-b",
        serving && "border-l-2 border-l-primary bg-primary/5",
      )}
    >
      <div className="grid gap-1.5">
        {deployments.length === 0 && (
          <span className="text-xs text-muted-foreground">
            {!enabled
              ? t("未启用")
              : first.state === "succeeded" && first.artifact_id
                ? t("未发布")
                : t("不可用")}
          </span>
        )}
        {deployments.slice(0, Math.max(visible.length, 1)).map((d) => (
          <Deployment
            key={d.id}
            deployment={d}
          />
        ))}
        {count > 1 && (
          <span className="text-xs text-muted-foreground">
            {t("这 {{count}} 次构建的产物相同", { count })}
          </span>
        )}
        {history.length > 0 && (
          <details className="text-xs">
            <summary className="cursor-pointer text-muted-foreground">
              {t("另有 {{count}} 个历史版本", { count: history.length })}
            </summary>
            <div className="mt-2 grid gap-2">
              {history.map((d) => (
                <Deployment
                  key={d.id}
                  deployment={d}
                />
              ))}
            </div>
          </details>
        )}
      </div>
    </TableCell>
  );
}

export function BuildHistory({
  base,
  data,
  env,
  inspectingBuild,
  active,
  busy,
  inspectBuild,
  onPublish,
  onCreate,
}: {
  base: string;
  data: WorkerData;
  env: Environment;
  inspectingBuild: string | null;
  active: boolean;
  busy: boolean;
  inspectBuild: (build: Build) => void;
  onPublish: (build: Build) => void;
  onCreate: (build: Build) => void;
}) {
  const page = useHistoryPage<Build, BuildMetadata>(
    base + "/builds?environment=" + encodeURIComponent(env.name),
    data,
  );
  if (!page.result) return <HistoryStatus page={page} />;
  const groups = groupBuilds(page.result, env, isActivating(data, env));
  return (
    <>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-baseline gap-2">
          <h3 className="break-all font-medium">
            {t("构建记录")} · {env.name}
          </h3>
          <span className="text-xs text-muted-foreground">
            {t("{{builds}} 次构建，{{versions}} 个部署版本", {
              builds: page.total,
              versions: page.result.version_count,
            })}
          </span>
        </div>
        <HistoryPagination
          label={t("构建记录")}
          page={page}
        />
      </div>
      <Card className="min-w-0 py-0 shadow-none">
        <Table
          aria-label={t("构建记录")}
          className="max-md:block"
        >
          <TableHeader className="max-md:sr-only">
            <TableRow>
              <TableHead className="px-4">{t("部署版本")}</TableHead>
              <TableHead>{t("构建记录")}</TableHead>
              <TableHead>{t("构建状态")}</TableHead>
              <TableHead>{t("操作")}</TableHead>
            </TableRow>
          </TableHeader>
          {groups.map(({ builds, deployments, count }) => (
            <TableBody
              key={builds[0].id}
              className="border-b last:border-0 max-md:block"
            >
              {builds.map((b, index) => (
                <TableRow
                  key={b.id}
                  className="max-md:grid max-md:grid-cols-[minmax(0,1fr)_auto]"
                >
                  {index === 0 && (
                    <GroupVersions
                      builds={builds}
                      count={count}
                      deployments={deployments}
                      enabled={env.enabled}
                    />
                  )}
                  <TableCell className="max-w-sm whitespace-normal break-all py-3">
                    <code className="text-xs">{shortID(b.id)}</code>
                    <p className="mt-1 text-xs text-muted-foreground">
                      {b.entrypoint} · {new Date(b.created_at).toLocaleString()}
                    </p>
                    {b.repository_source ? (
                      <p className="mt-1 text-xs text-muted-foreground">
                        {b.repository_source.repository} · {b.repository_source.ref} ·{" "}
                        {b.repository_source.commit?.slice(0, 12) || t("等待解析 Commit")}
                      </p>
                    ) : null}
                  </TableCell>
                  <TableCell className="whitespace-normal break-all">
                    <Status state={b.state} />
                    {b.error ? (
                      <p className="mt-1 max-w-xs text-xs text-destructive">{b.error}</p>
                    ) : null}
                  </TableCell>
                  <TableCell className="max-md:col-span-2">
                    <div className="flex items-center gap-2">
                      <Button
                        variant="outline"
                        className="border-primary/20 bg-primary/5 text-primary shadow-none hover:border-primary/40 hover:bg-primary/10 hover:text-primary"
                        size="sm"
                        disabled={!!inspectingBuild}
                        onClick={() => void inspectBuild(b)}
                      >
                        {inspectingBuild === b.id ? (
                          <LoaderCircle
                            size={14}
                            className="animate-spin"
                          />
                        ) : (
                          <FileText size={14} />
                        )}
                        {inspectingBuild === b.id ? t("加载中…") : t("日志与制品")}
                      </Button>
                      <Button
                        size="sm"
                        className="shadow-none"
                        disabled={b.state !== "succeeded" || active || !env.enabled}
                        onClick={() => onPublish(b)}
                      >
                        <Rocket size={14} />
                        {t("发布")}
                      </Button>
                      <BuildVersionMenu
                        disabled={b.state !== "succeeded" || busy || !env.enabled}
                        create={() => onCreate(b)}
                      />
                    </div>
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          ))}
          {groups.length === 0 && (
            <TableBody>
              <TableRow>
                <TableCell
                  colSpan={4}
                  className="py-10 text-center text-muted-foreground"
                >
                  {t("还没有构建。")}
                </TableCell>
              </TableRow>
            </TableBody>
          )}
        </Table>
      </Card>
    </>
  );
}
