import { useTranslation } from "react-i18next";
import { errorMessage, t } from "@/lib/i18n";
import { Input } from "@/components/ui/input";
import { Button } from "@/components/ui/button";
import { useState } from "react";
import { api } from "@/lib/api";
import { Checkbox } from "@/components/ui/checkbox";
import { Badge } from "@/components/ui/badge";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Loading, PageHeader } from "./common";
import { DataTable, ErrorState, useData } from "./management";
import { RuntimePoolManifests } from "./runtime-pool-manifests";

type RuntimePool = {
  id: string;
  default: boolean;
  access: string[];
  private_egress: string;
  public_egress: string;
  validator_configured: boolean;
  network_profiles: string[];
  manifests_configured?: boolean;
};

type SystemConfig = {
  workers: {
    runtime_pools: RuntimePool[];
    validator_pool?: string;
    runtime_api_override: boolean;
    builder_mode: string;
    preview_limit: number;
  } | null;
  deployment?: { runtime_replicas: number; validator_replicas: number };
};

const accessLabels: Record<string, string> = { public: "公网", private: "内网" };
const egressLabels: Record<string, string> = {
  deny: "禁止",
  direct: "直连",
  "connect-proxy": "CONNECT 代理",
};

type GlobalSiteBar = {
  enabled: boolean;
  revision: number;
  can_manage: boolean;
  guide_url: string;
  auto_hide_seconds: number;
  default_guide_url: string;
  default_auto_hide_seconds: number;
};

function SiteBarControl({ refresh }: { refresh: number }) {
  const path = "/api/v1/system/config/site-bar";
  const [local, setLocal] = useState(0);
  const [busy, setBusy] = useState(false);
  const [message, setMessage] = useState("");
  const { data, error, loading } = useData<GlobalSiteBar>(path, refresh + local);
  async function change(enabled: boolean, settings?: FormData) {
    if (!data?.can_manage || busy) return;
    setBusy(true);
    setMessage("");
    try {
      await api<GlobalSiteBar>(path, "PUT", {
        enabled,
        expected_revision: data.revision,
        ...(settings
          ? {
              guide_url: String(settings.get("guide_url")).trim(),
              auto_hide_seconds: Number(settings.get("auto_hide_seconds")),
            }
          : {}),
      });
      setMessage(t("顶栏设置已保存，配置同步后刷新站点生效。"));
    } catch (e) {
      setMessage(errorMessage(e));
    } finally {
      setBusy(false);
      setLocal((v) => v + 1);
    }
  }
  return (
    <Card className="mb-6 shadow-none">
      <CardContent className="grid gap-2">
        {error ? (
          <ErrorState error={error} />
        ) : data ? (
          <label className="flex w-fit items-center gap-2 font-medium">
            <Checkbox
              checked={data.enabled}
              disabled={loading || busy || !data.can_manage}
              onCheckedChange={(v) => void change(v === true)}
            />
            {t("全局允许显示 KRUN 站点顶栏")}
          </label>
        ) : (
          <Loading />
        )}
        <p className="text-sm text-muted-foreground">
          {t(
            "关闭后，所有 Worker 在配置同步后停止展示顶栏。重新开启时保留各站点设置和访客的关闭选择。",
          )}
        </p>
        {data && (
          <form
            key={data.revision}
            className="mt-2 grid gap-4 md:grid-cols-[minmax(0,1fr)_11rem_auto] md:items-end"
            onSubmit={(e) => {
              e.preventDefault();
              void change(data.enabled, new FormData(e.currentTarget));
            }}
          >
            <label className="grid min-w-0 gap-2 text-sm">
              {t("「我也想建站」跳转地址")}
              <Input
                name="guide_url"
                type="url"
                pattern="https://.+"
                maxLength={2048}
                disabled={!data.can_manage || busy || loading}
                defaultValue={data.guide_url}
                placeholder={data.default_guide_url}
              />
            </label>
            <label className="grid gap-2 text-sm">
              {t("自动收起时间（秒）")}
              <Input
                name="auto_hide_seconds"
                type="number"
                min={1}
                max={86400}
                step={1}
                disabled={!data.can_manage || busy || loading}
                defaultValue={data.auto_hide_seconds || ""}
                placeholder={String(data.default_auto_hide_seconds)}
              />
            </label>
            <Button
              type="submit"
              disabled={!data.can_manage || busy || loading}
            >
              {t("保存顶栏设置")}
            </Button>
          </form>
        )}
        <p className="text-xs text-muted-foreground">
          {t("仅支持 HTTPS 链接。字段留空时使用部署默认值。全局开关单独生效。")}
        </p>
        {message && (
          <p
            role="status"
            className="text-sm"
          >
            {message}
          </p>
        )}
      </CardContent>
    </Card>
  );
}

function WorkersConfig({
  workers,
  deployment,
}: {
  workers: NonNullable<SystemConfig["workers"]>;
  deployment: SystemConfig["deployment"];
}) {
  const summary = [
    {
      label: "候选校验方式",
      value: workers.validator_pool
        ? t("独立校验池 {{pool}}", { pool: workers.validator_pool })
        : t("使用业务池的运行实例"),
    },
    {
      label: "Runtime API 连接",
      value: workers.runtime_api_override ? t("自定义地址（已隐藏）") : t("集群内部 Service"),
    },
    { label: "构建执行方式", value: workers.builder_mode },
    { label: "每个 Worker 的预览环境上限", value: workers.preview_limit },
  ];
  if (deployment) {
    summary.push({ label: "默认运行副本数", value: deployment.runtime_replicas });
    if (workers.validator_pool) {
      summary.push({ label: "声明的独立校验副本数", value: deployment.validator_replicas });
    }
  }
  return (
    <>
      <Card className="mb-8 shadow-none">
        <CardHeader>
          <CardTitle className="text-base">{t("Workers 运行配置")}</CardTitle>
        </CardHeader>
        <CardContent>
          <dl className="grid gap-x-6 gap-y-4 sm:grid-cols-2 lg:grid-cols-3">
            {summary.map(({ label, value }) => (
              <div key={label}>
                <dt className="text-xs text-muted-foreground">{t(label)}</dt>
                <dd className="mt-1 break-words text-sm font-medium">{value}</dd>
              </div>
            ))}
          </dl>
        </CardContent>
      </Card>
      <section aria-labelledby="runtime-pools-heading">
        <h2
          id="runtime-pools-heading"
          className="mb-3 text-base font-medium"
        >
          {t("运行资源池")}
        </h2>
        <DataTable
          rows={workers.runtime_pools}
          getKey={(pool) => pool.id}
          columns={[
            {
              title: t("资源池 ID"),
              render: (pool) => (
                <div className="flex flex-wrap items-center gap-2">
                  <code>{pool.id}</code>
                  {pool.default && <Badge variant="secondary">{t("默认池")}</Badge>}
                </div>
              ),
            },
            {
              title: t("入口能力"),
              render: (pool) =>
                pool.access.map((value) => t(accessLabels[value] ?? value)).join(" / "),
            },
            {
              title: t("公网出口"),
              render: (pool) => t(egressLabels[pool.public_egress] ?? pool.public_egress),
            },
            {
              title: t("内网出口"),
              render: (pool) => t(egressLabels[pool.private_egress] ?? pool.private_egress),
            },
            {
              title: t("独立校验服务"),
              render: (pool) =>
                pool.id === workers.validator_pool ? (
                  <Badge variant="secondary">{t("正在使用")}</Badge>
                ) : (
                  t(pool.validator_configured ? "已配置，未选用" : "未配置")
                ),
            },
            {
              title: t("匹配的网络档案"),
              render: (pool) =>
                pool.network_profiles.length ? (
                  <div className="flex flex-wrap gap-1">
                    {pool.network_profiles.map((id) => (
                      <Badge
                        key={id}
                        variant="outline"
                        className="font-mono"
                      >
                        {id}
                      </Badge>
                    ))}
                  </div>
                ) : (
                  <span className="text-muted-foreground">{t("无匹配档案")}</span>
                ),
            },
            {
              title: t("Kubernetes 清单"),
              render: (pool) =>
                pool.manifests_configured ? (
                  <RuntimePoolManifests poolID={pool.id} />
                ) : (
                  <span className="text-muted-foreground">{t("未配置")}</span>
                ),
            },
          ]}
        />
      </section>
    </>
  );
}

export default function SystemConfigPage({ refresh }: { refresh: number }) {
  useTranslation();
  const { data, error, loading } = useData<SystemConfig>("/api/v1/system/config", refresh);
  return (
    <>
      <PageHeader
        title={t("系统配置")}
        description={t("查看 Workers 的资源池和网络配置。")}
      />
      {loading ? (
        <Loading />
      ) : error ? (
        <ErrorState error={error} />
      ) : data?.workers ? (
        <>
          {" "}
          <SiteBarControl refresh={refresh} />{" "}
          <WorkersConfig
            workers={data.workers}
            deployment={data.deployment}
          />
        </>
      ) : (
        <p className="rounded-xl border border-dashed p-8 text-center text-muted-foreground">
          {t("未配置 Workers 运行池。")}
        </p>
      )}
    </>
  );
}
