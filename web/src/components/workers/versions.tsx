import { useEffect, useRef, useState } from "react";
import { Check, ChevronDown, ChevronUp, Copy, LoaderCircle, Rocket } from "lucide-react";
import { api, APIError } from "@/lib/api";
import { t, errorMessage } from "@/lib/i18n";
import {
  pending,
  shortID,
  type WorkerData,
  type Environment,
  type Operation,
  type Version,
} from "@/lib/workers";
import { Button } from "@/components/ui/button";
import { Badge } from "@/components/ui/badge";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { cn } from "@/lib/utils";
import { OperationPanel } from "./version";
import { Status } from "./shared";
import { useCollectionPage } from "@/lib/collection-page";
import { CollectionPagination, CollectionToolbar } from "@/components/collection-controls";
import { VersionDetails } from "./version-details";
import { VersionConfiguration } from "./version-configuration";

type Deployment = {
  id: string;
  version_id: string;
  candidate_version?: string;
  candidate_weight?: number;
  message?: string;
  environment: string;
  state: string;
  hosts: string[];
  expires_at: string;
  created_at: string;
  committed_at?: string;
  operation_id: string;
};

type SubTab = "versions" | "deployments";

function versionState(
  version: Version,
  env: Environment,
  data: WorkerData,
  operations: Operation[],
) {
  if (version.id === env.candidate_version) {
    return t("灰度版本");
  }
  if (version.id === env.version_id) {
    return version.id === env.confirmed_version_id ? t("当前部署") : t("生效中");
  }
  if (version.id === env.confirmed_version_id) {
    return t("上次已确认");
  }
  const operation = operations.find(
    (item) => item.version_id === version.id && item.environment === env.name,
  );
  if (operation && pending(operation.state)) {
    return t("部署中");
  }
  if ((data.histories[env.name] || []).some((entry) => entry.version_id === version.id)) {
    return t("历史部署");
  }
  if (operation?.state === "failed") {
    return t("部署失败");
  }
  if (operation?.state === "superseded") {
    return t("已被替换");
  }
  return t("待部署");
}

export function VersionsPanel({
  base,
  env,
  data,
  reload,
  notify,
  createdVersion,
  operations,
  operation,
  selectOperation,
  deployed,
}: {
  base: string;
  env: Environment;
  data: WorkerData;
  reload: () => void;
  notify: (s: string) => void;
  createdVersion: Version | null;
  operations: Operation[];
  operation?: Operation;
  selectOperation: (id: string) => void;
  deployed: (operation: Operation) => void;
}) {
  const [subTab, setSubTab] = useState<SubTab>("versions");
  const [selectedVersion, setSelectedVersion] = useState("");
  const [expandedDeploymentHosts, setExpandedDeploymentHosts] = useState<Record<string, boolean>>(
    {},
  );
  const progress = useRef<HTMLDivElement>(null);
  const focusedVersion = useRef("");
  const [busy, setBusy] = useState(false);
  const [percentage, setPercentage] = useState("100");
  const [confirmation, setConfirmation] = useState<{
    version: Version;
    revision: number;
  } | null>(null);
  const [error, setError] = useState("");
  const [stale, setStale] = useState(false);
  const submitting = useRef(false);
  const deploymentKey = useRef("");
  const createdRow = useRef<HTMLTableRowElement>(null);
  const active = operations.some((item) => item.environment === env.name && pending(item.state));
  const refreshKey = JSON.stringify([
    Object.keys(data.versions).sort(),
    createdVersion?.id,
    env.deployment_revision,
    env.confirmed_version_id,
    operations.map((item) => [item.id, item.state]),
  ]);
  const versionPage = useCollectionPage<Version>(
    base + "/versions?environment=" + encodeURIComponent(env.name),
    subTab === "versions",
    refreshKey,
  );
  const deploymentPage = useCollectionPage<Deployment>(
    base + "/deployments?environment=" + encodeURIComponent(env.name),
    subTab === "deployments",
    refreshKey,
  );
  const versions = [...(versionPage.items || [])];
  if (
    createdVersion?.environment === env.name &&
    versionPage.pageNumber === 1 &&
    !versionPage.search &&
    !versions.some((version) => version.id === createdVersion.id)
  ) {
    versions.unshift(createdVersion);
  }
  const environmentVersions = versions.slice(0, versionPage.pageSize);
  const weight = Math.round(Number(percentage) * 1000);
  const validPercentage =
    /^\d{1,3}(?:\.\d{1,3})?$/.test(percentage) &&
    weight >= 0 &&
    weight <= 100000 &&
    (weight === 0 || weight === 100000 || (weight >= 10 && weight <= 99990));
  const canSplit = !!env.version_id && confirmation?.version.id !== env.version_id;
  const confirmedVersion = env.confirmed_version_id
    ? data.versions[env.confirmed_version_id]
    : undefined;

  useEffect(() => {
    if (!createdVersion || focusedVersion.current === createdVersion.id) return;
    setSubTab("versions");
    const frame = requestAnimationFrame(() => {
      if (createdRow.current) {
        createdRow.current.focus({ preventScroll: true });
        createdRow.current.scrollIntoView({ block: "nearest" });
        focusedVersion.current = createdVersion.id;
      }
    });
    return () => cancelAnimationFrame(frame);
  }, [createdVersion?.id, versionPage.items]);

  async function copyHost(host: string) {
    try {
      await navigator.clipboard.writeText(host);
      notify(t("已复制"));
    } catch {
      notify(t("复制失败，请手动复制。"));
    }
  }

  async function deploy() {
    if (!confirmation || submitting.current || stale || !validPercentage) {
      return;
    }
    submitting.current = true;
    setBusy(true);
    setError("");
    try {
      const result = await api<Operation>(
        base +
          "/environments/" +
          encodeURIComponent(confirmation.version.environment) +
          "/deployments",
        "POST",
        {
          ...(canSplit && weight !== 100000
            ? {
                versions: [
                  { version_id: env.version_id, percentage: (100000 - weight) / 1000 },
                  { version_id: confirmation.version.id, percentage: weight / 1000 },
                ],
              }
            : { version_id: confirmation.version.id }),
          expected_revision: confirmation.revision,
          idempotency_key: deploymentKey.current,
        },
      );
      deployed(result);
      requestAnimationFrame(() => {
        progress.current?.scrollIntoView({
          block: "nearest",
          behavior: "smooth",
        });
      });
      setConfirmation(null);
      reload();
      notify(t("发布已提交，正在等待实际生效。"));
    } catch (cause) {
      if (cause instanceof APIError && cause.code === "REVISION_CONFLICT") {
        setError(t("当前部署已改变，请关闭后重新核对再部署。"));
        setStale(true);
      } else {
        setError(errorMessage(cause));
      }
      reload();
    } finally {
      submitting.current = false;
      setBusy(false);
    }
  }

  return (
    <div className="grid min-w-0 gap-4">
      <section
        aria-label={t("当前部署")}
        className="flex flex-wrap items-center justify-between gap-3 rounded-lg border bg-muted/30 px-4 py-3"
      >
        <div className="flex min-w-0 flex-wrap items-center gap-x-4 gap-y-2 text-sm">
          <h3 className="font-medium">
            {env.name} · {t("当前部署")}
          </h3>
          <div className="flex flex-wrap items-center gap-2">
            <span className="text-xs text-muted-foreground">{t("当前生效版本")}</span>
            {env.confirmed_version_id ? (
              <>
                <Button
                  variant="link"
                  size="sm"
                  className="h-auto min-w-0 shrink p-0 font-mono text-xs"
                  title={env.confirmed_version_id}
                  onClick={() => setSelectedVersion(env.confirmed_version_id!)}
                >
                  {shortID(env.confirmed_version_id)}
                </Button>
                {confirmedVersion?.tag ? (
                  <Badge
                    variant="secondary"
                    title={confirmedVersion.tag}
                    className="max-w-48 truncate"
                  >
                    {confirmedVersion.tag}
                  </Badge>
                ) : null}
              </>
            ) : (
              <span className="text-xs text-muted-foreground">{t("尚无已确认生效的版本")}</span>
            )}
            {!env.enabled ? <Badge variant="outline">{t("已禁用")}</Badge> : null}
          </div>
          {env.candidate_version ? (
            <div className="flex flex-wrap items-center gap-2 text-xs">
              <span className="text-muted-foreground">
                {t("灰度版本")} · {(env.candidate_weight ?? 0) / 1000}%
              </span>
              <Button
                variant="link"
                size="sm"
                className="h-auto min-w-0 shrink p-0 font-mono text-xs"
                title={env.candidate_version}
                onClick={() => setSelectedVersion(env.candidate_version!)}
              >
                {shortID(env.candidate_version)}
              </Button>
            </div>
          ) : null}
          {env.version_id && env.version_id !== env.confirmed_version_id ? (
            <div className="flex flex-wrap items-center gap-2 text-xs">
              <LoaderCircle
                size={14}
                className="animate-spin"
              />
              <span className="text-muted-foreground">{t("正在生效的版本")}</span>
              <Button
                variant="link"
                size="sm"
                className="h-auto min-w-0 shrink p-0 font-mono text-xs"
                title={env.version_id}
                onClick={() => setSelectedVersion(env.version_id!)}
              >
                {shortID(env.version_id)}
              </Button>
            </div>
          ) : null}
        </div>
        {env.confirmed_version_id ? (
          <Button
            variant="outline"
            size="sm"
            onClick={() => setSelectedVersion(env.confirmed_version_id!)}
          >
            {t("查看详情")}
          </Button>
        ) : null}
      </section>

      <div
        ref={progress}
        className="scroll-mt-6"
      >
        {operation ? (
          <OperationPanel
            base={base}
            operation={operation}
            operations={operations.filter((item) => item.environment === env.name)}
            select={selectOperation}
          />
        ) : null}
      </div>

      <div className="grid min-w-0 gap-3">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div
            role="tablist"
            aria-label={t("版本与部署视图")}
            className="inline-flex rounded-lg border bg-muted/40 p-0.5 text-xs"
          >
            <button
              type="button"
              role="tab"
              aria-selected={subTab === "versions"}
              className={cn(
                "rounded-md px-3 py-1.5 font-medium transition-colors",
                subTab === "versions"
                  ? "bg-background text-foreground shadow-xs"
                  : "text-muted-foreground hover:text-foreground",
              )}
              onClick={() => setSubTab("versions")}
            >
              {t("版本列表")}
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={subTab === "deployments"}
              className={cn(
                "rounded-md px-3 py-1.5 font-medium transition-colors",
                subTab === "deployments"
                  ? "bg-background text-foreground shadow-xs"
                  : "text-muted-foreground hover:text-foreground",
              )}
              onClick={() => setSubTab("deployments")}
            >
              {t("部署记录与固定地址")}
            </button>
          </div>
          {subTab === "versions" ? (
            <p className="text-xs text-muted-foreground">
              {t("版本固定代码与创建时的环境配置，在“构建”更多操作中可提前创建待部署版本。")}
            </p>
          ) : (
            <p className="text-xs text-muted-foreground">
              {t("固定地址在部署验证通过并提交后生成，按需展开查看或复制。")}
            </p>
          )}
        </div>

        {subTab === "versions" ? (
          <section
            aria-label={t("版本列表")}
            className="grid min-w-0 gap-3"
          >
            <CollectionToolbar
              page={versionPage}
              label={t("搜索版本 ID、标签、说明或保存者")}
            />
            {versionPage.error ? (
              <p
                role="alert"
                className="text-sm text-destructive"
              >
                {versionPage.error}
              </p>
            ) : null}
            {versionPage.loading ? (
              <p
                role="status"
                className="text-sm text-muted-foreground"
              >
                {t("正在加载版本…")}
              </p>
            ) : null}
            {environmentVersions.length === 0 && !versionPage.loading && !versionPage.error ? (
              <p className="rounded-md border border-dashed p-6 text-center text-sm text-muted-foreground">
                {versionPage.search || versionPage.hasPrevious
                  ? t("没有匹配的版本。")
                  : t("此环境还没有版本。可以直接发布成功构建，或先创建待部署版本。")}
              </p>
            ) : environmentVersions.length > 0 ? (
              <div className="overflow-x-auto rounded-lg border">
                <table className="w-full border-collapse text-left text-xs">
                  <thead>
                    <tr className="border-b bg-muted/40 text-muted-foreground">
                      <th className="px-3.5 py-2.5 font-medium">{t("版本与状态")}</th>
                      <th className="px-3 py-2.5 font-medium">{t("说明与关联构建")}</th>
                      <th className="whitespace-nowrap px-3 py-2.5 font-medium">
                        {t("保存者与时间")}
                      </th>
                      <th className="whitespace-nowrap px-3.5 py-2.5 text-right font-medium">
                        {t("操作")}
                      </th>
                    </tr>
                  </thead>
                  <tbody className="divide-y">
                    {environmentVersions.map((version) => {
                      const justCreated = version.id === createdVersion?.id;
                      const awaitingDeployment =
                        justCreated &&
                        version.id !== env.version_id &&
                        !operations.some((item) => item.version_id === version.id);
                      const sourceBuilds = data.builds.filter(
                        (build) => build.artifact_id === version.artifact_id,
                      );
                      const primaryBuild = sourceBuilds[0];
                      const state = versionState(version, env, data, operations);
                      const isCurrent =
                        version.id === env.version_id && version.id === env.confirmed_version_id;
                      return (
                        <tr
                          key={version.id}
                          ref={justCreated ? createdRow : undefined}
                          tabIndex={-1}
                          aria-label={t("版本 {{id}}", { id: version.id })}
                          className={cn(
                            "scroll-mt-6 transition-colors hover:bg-muted/30 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-primary",
                            justCreated && "bg-primary/5",
                          )}
                        >
                          <td className="px-3.5 py-2.5 align-middle whitespace-nowrap">
                            <div className="flex flex-wrap items-center gap-1.5">
                              <Button
                                variant="link"
                                size="sm"
                                className="h-auto p-0 font-mono text-xs"
                                title={version.id}
                                onClick={() => setSelectedVersion(version.id)}
                              >
                                {shortID(version.id)}
                              </Button>
                              {version.tag ? (
                                <Badge
                                  title={version.tag}
                                  variant="secondary"
                                  className="max-w-40 truncate"
                                >
                                  {version.tag}
                                </Badge>
                              ) : null}
                              <Badge variant={isCurrent ? "default" : "outline"}>{state}</Badge>
                            </div>
                            {awaitingDeployment ? (
                              <p
                                role="status"
                                className="mt-1 flex items-center gap-1 text-primary"
                              >
                                <Check size={12} />
                                {t("待部署版本已创建，线上部署未改变。")}
                              </p>
                            ) : null}
                          </td>
                          <td className="min-w-52 px-3 py-2.5 align-middle">
                            {version.message ? (
                              <p
                                title={version.message}
                                className="max-w-md truncate font-medium text-foreground"
                              >
                                {version.message}
                              </p>
                            ) : null}
                            <div className="mt-0.5 flex flex-wrap items-center gap-x-2 gap-y-0.5 text-muted-foreground">
                              {primaryBuild ? (
                                <>
                                  <code title={primaryBuild.id}>{shortID(primaryBuild.id)}</code>
                                  {primaryBuild.repository_source ? (
                                    <span className="truncate">
                                      {primaryBuild.repository_source.repository} ·{" "}
                                      {primaryBuild.repository_source.ref}
                                      {primaryBuild.repository_source.commit
                                        ? ` · ${primaryBuild.repository_source.commit.slice(0, 12)}`
                                        : ""}
                                    </span>
                                  ) : null}
                                  {sourceBuilds.length > 1 ? (
                                    <span>+{sourceBuilds.length - 1}</span>
                                  ) : null}
                                </>
                              ) : (
                                <span>{t("无关联构建记录")}</span>
                              )}
                            </div>
                          </td>
                          <td className="whitespace-nowrap px-3 py-2.5 align-middle text-muted-foreground">
                            <div
                              className="max-w-36 truncate text-foreground"
                              title={version.created_by}
                            >
                              {version.created_by_name || version.created_by || t("未记录")}
                            </div>
                            <time dateTime={version.created_at}>
                              {new Date(version.created_at).toLocaleString()}
                            </time>
                          </td>
                          <td className="whitespace-nowrap px-3.5 py-2.5 text-right align-middle">
                            <div className="inline-flex items-center gap-1.5">
                              <Button
                                variant="outline"
                                size="sm"
                                className="h-7 px-2.5 text-xs"
                                onClick={() => setSelectedVersion(version.id)}
                              >
                                {t("详情")}
                              </Button>
                              <Button
                                size="sm"
                                className="h-7 px-2.5 text-xs"
                                disabled={
                                  busy ||
                                  active ||
                                  !env.enabled ||
                                  (version.id === env.version_id && !env.candidate_version)
                                }
                                onClick={() => {
                                  deploymentKey.current = crypto.randomUUID();
                                  setError("");
                                  setStale(false);
                                  setPercentage(
                                    version.id === env.candidate_version
                                      ? String((env.candidate_weight ?? 0) / 1000)
                                      : "100",
                                  );
                                  setConfirmation({
                                    version,
                                    revision: env.deployment_revision,
                                  });
                                }}
                              >
                                <Rocket size={12} />
                                {t("部署此版本")}
                              </Button>
                            </div>
                          </td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>
            ) : null}
            <CollectionPagination page={versionPage} />
          </section>
        ) : (
          <section
            aria-label={t("部署记录与固定地址")}
            className="grid min-w-0 gap-3"
          >
            <CollectionToolbar
              page={deploymentPage}
              label={t("搜索部署 ID、版本 ID 或状态")}
            />
            {deploymentPage.error ? (
              <p
                role="alert"
                className="text-sm text-destructive"
              >
                {deploymentPage.error}
              </p>
            ) : null}
            {deploymentPage.loading ? (
              <p
                role="status"
                className="text-sm text-muted-foreground"
              >
                {t("正在加载部署记录…")}
              </p>
            ) : null}
            {deploymentPage.items?.length === 0 ? (
              <p className="rounded-md border border-dashed p-6 text-center text-sm text-muted-foreground">
                {deploymentPage.search || deploymentPage.hasPrevious
                  ? t("没有匹配的部署记录。")
                  : t("尚无部署记录。固定地址在部署验证通过并提交后生成。")}
              </p>
            ) : deploymentPage.items && deploymentPage.items.length > 0 ? (
              <div className="overflow-x-auto rounded-lg border">
                <table className="w-full border-collapse text-left text-xs">
                  <thead>
                    <tr className="border-b bg-muted/40 text-muted-foreground">
                      <th className="px-3.5 py-2.5 font-medium">{t("部署 ID 与状态")}</th>
                      <th className="px-3 py-2.5 font-medium">{t("版本")}</th>
                      <th className="px-3 py-2.5 font-medium">{t("固定地址")}</th>
                      <th className="whitespace-nowrap px-3 py-2.5 font-medium">
                        {t("时间与保留期")}
                      </th>
                      <th className="whitespace-nowrap px-3.5 py-2.5 text-right font-medium">
                        {t("操作")}
                      </th>
                    </tr>
                  </thead>
                  <tbody className="divide-y">
                    {deploymentPage.items.map((deployment) => {
                      const hostsExpanded = !!expandedDeploymentHosts[deployment.id];
                      const hasOperation = operations.some(
                        (item) => item.id === deployment.operation_id,
                      );
                      return (
                        <tr
                          key={deployment.id}
                          className="transition-colors hover:bg-muted/30"
                        >
                          <td className="whitespace-nowrap px-3.5 py-2.5 align-middle">
                            <div className="flex flex-wrap items-center gap-1.5">
                              <code title={deployment.id}>{shortID(deployment.id)}</code>
                              <Status state={deployment.state} />
                              {deployment.version_id === env.confirmed_version_id &&
                              deployment.state === "available" ? (
                                <Badge>{t("当前生效版本")}</Badge>
                              ) : null}
                            </div>
                          </td>
                          <td className="px-3 py-2.5 align-middle">
                            <div className="flex flex-wrap items-center gap-2">
                              <Button
                                variant="link"
                                size="sm"
                                className="h-auto p-0 font-mono text-xs"
                                title={deployment.version_id}
                                onClick={() => setSelectedVersion(deployment.version_id)}
                              >
                                {shortID(deployment.version_id)}
                              </Button>
                              {deployment.candidate_version ? (
                                <span className="inline-flex items-center gap-1 text-muted-foreground">
                                  <span>
                                    {t("灰度版本")} {(deployment.candidate_weight ?? 0) / 1000}%
                                  </span>
                                  <Button
                                    variant="link"
                                    size="sm"
                                    className="h-auto p-0 font-mono text-xs"
                                    onClick={() =>
                                      setSelectedVersion(deployment.candidate_version!)
                                    }
                                  >
                                    {shortID(deployment.candidate_version)}
                                  </Button>
                                </span>
                              ) : null}
                            </div>
                            {deployment.message ? (
                              <p
                                title={deployment.message}
                                className="mt-0.5 max-w-xs truncate text-muted-foreground"
                              >
                                {deployment.message}
                              </p>
                            ) : null}
                          </td>
                          <td className="px-3 py-2.5 align-middle">
                            {deployment.hosts.length > 0 ? (
                              <div className="grid gap-1.5">
                                <Button
                                  type="button"
                                  variant="outline"
                                  size="sm"
                                  className="h-7 justify-self-start gap-1 px-2 text-xs"
                                  aria-expanded={hostsExpanded}
                                  onClick={() =>
                                    setExpandedDeploymentHosts((current) => ({
                                      ...current,
                                      [deployment.id]: !current[deployment.id],
                                    }))
                                  }
                                >
                                  <span>
                                    {t("{{count}} 个固定地址", {
                                      count: deployment.hosts.length,
                                    })}
                                  </span>
                                  {hostsExpanded ? (
                                    <ChevronUp size={12} />
                                  ) : (
                                    <ChevronDown size={12} />
                                  )}
                                </Button>
                                {hostsExpanded ? (
                                  <div className="grid gap-1 font-mono">
                                    {deployment.hosts.map((host) => (
                                      <div
                                        key={host}
                                        className="flex items-center gap-1.5"
                                      >
                                        <a
                                          className="break-all underline"
                                          href={"https://" + host}
                                          target="_blank"
                                          rel="noreferrer"
                                        >
                                          {host}
                                        </a>
                                        <button
                                          type="button"
                                          aria-label={t("复制 {{name}}", { name: host })}
                                          className="shrink-0 text-muted-foreground hover:text-foreground"
                                          onClick={() => void copyHost(host)}
                                        >
                                          <Copy size={12} />
                                        </button>
                                      </div>
                                    ))}
                                  </div>
                                ) : null}
                              </div>
                            ) : (
                              <span className="text-muted-foreground">—</span>
                            )}
                          </td>
                          <td className="whitespace-nowrap px-3 py-2.5 align-middle text-muted-foreground">
                            <div>
                              <time dateTime={deployment.committed_at || deployment.created_at}>
                                {new Date(
                                  deployment.committed_at || deployment.created_at,
                                ).toLocaleString()}
                              </time>
                            </div>
                            <div>
                              {t("保留至")} {new Date(deployment.expires_at).toLocaleString()}
                            </div>
                          </td>
                          <td className="whitespace-nowrap px-3.5 py-2.5 text-right align-middle">
                            {hasOperation ? (
                              <Button
                                variant="outline"
                                size="sm"
                                className="h-7 px-2.5 text-xs"
                                onClick={() => {
                                  selectOperation(deployment.operation_id);
                                  requestAnimationFrame(() =>
                                    progress.current?.scrollIntoView({
                                      block: "nearest",
                                      behavior: "smooth",
                                    }),
                                  );
                                }}
                              >
                                {t("查看发布进度")}
                              </Button>
                            ) : (
                              <span className="text-muted-foreground">—</span>
                            )}
                          </td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>
            ) : null}
            <CollectionPagination page={deploymentPage} />
          </section>
        )}
      </div>

      <VersionDetails
        base={base}
        id={selectedVersion}
        data={data}
        env={env}
        operations={operations}
        close={() => setSelectedVersion("")}
      />
      <Dialog
        open={!!confirmation}
        onOpenChange={(open) => {
          if (!open && !busy) setConfirmation(null);
        }}
      >
        <DialogContent
          className="max-h-[85dvh] overflow-y-auto"
          showCloseButton={!busy}
        >
          <DialogHeader>
            <DialogTitle>{t("部署已保存版本")}</DialogTitle>
            <DialogDescription>
              {t(
                "将使用此版本创建时冻结的代码和配置，替换目标环境的当前部署。之后对环境配置的修改不会合入此版本。",
              )}
            </DialogDescription>
          </DialogHeader>
          {confirmation ? (
            <>
              <p className="break-all text-sm">
                <code>{shortID(confirmation.version.id)}</code> → {confirmation.version.environment}
              </p>
              {confirmation.version.tag ? (
                <p className="break-all text-sm font-medium">{confirmation.version.tag}</p>
              ) : null}
              {canSplit ? (
                <label className="grid gap-2 text-sm">
                  {t("此版本流量百分比")}
                  <input
                    className="w-32 rounded-md border bg-background px-3 py-2"
                    type="number"
                    min="0"
                    max="100"
                    step="0.001"
                    value={percentage}
                    onChange={(event) => setPercentage(event.target.value)}
                  />
                </label>
              ) : null}
              <VersionConfiguration config={confirmation.version} />
            </>
          ) : null}
          {error ? (
            <p
              role="alert"
              className="text-sm text-destructive"
            >
              {error}
            </p>
          ) : null}
          <div className="flex justify-end gap-2">
            <Button
              variant="outline"
              disabled={busy}
              onClick={() => setConfirmation(null)}
            >
              {t("取消")}
            </Button>
            <Button
              disabled={busy || active || stale || !env.enabled || !validPercentage}
              onClick={() => void deploy()}
            >
              {busy ? (
                <LoaderCircle
                  size={14}
                  className="animate-spin"
                />
              ) : (
                <Rocket size={14} />
              )}
              {busy ? t("提交中…") : t("确认部署")}
            </Button>
          </div>
        </DialogContent>
      </Dialog>
    </div>
  );
}
