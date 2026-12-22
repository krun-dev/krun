import { useState, useEffect } from "react";
import { useTranslation } from "react-i18next";
import { ArrowUpRight, ChartNoAxesCombined, RefreshCw } from "lucide-react";
import { adminHref, adminNavigation, type AdminSection } from "@/lib/platform";
import { locale, t } from "@/lib/i18n";
import { Button } from "./ui/button";
import { PageHeader, Loading } from "./common";
import { useData, ErrorState } from "./management";

type Snapshot = {
  counts: Record<string, number>;
  grafana: { usage?: string; runtime?: string; alerts?: string };
  time: string;
};
const assets = ["orgs", "users", "spaces", "workers", "buckets", "domains", "hyperdrive"] as const;
const actions: [string, string, AdminSection, Record<string, string>][] = [
  ["builds", "构建次数", "activity", { category: "build" }],
  ["releases", "发布操作", "activity", { category: "release" }],
  ["failed", "构建失败", "activity", { status: "failed", category: "build" }],
  ["denied", "拒绝记录", "audit", { decision: "deny" }],
  ["queued", "等待构建", "activity", { status: "queued", category: "build" }],
  ["retries", "清理重试", "cleanup", { status: "retry" }],
  ["risks", "待核查密钥", "risks", {}],
];

export function PlatformOverview({
  refresh,
  reload,
  mode,
}: {
  refresh: number;
  reload: () => void;
  mode: "dashboard" | "instances" | "usage";
}) {
  useTranslation();
  const { data, error, loading } = useData<Snapshot>("/api/v1/system/reports/overview", refresh);
  const [panel, setPanel] = useState<"usage" | "runtime">(
    mode === "instances" ? "runtime" : "usage",
  );
  const [range, setRange] = useState("24h");
  const [dark, setDark] = useState(document.documentElement.classList.contains("dark"));
  // Keep the embedded dashboard in step with the console theme.
  useThemeChange(setDark);
  const stats = data?.counts;
  const links = data?.grafana;
  const href = links?.[panel];
  const source = href
    ? href + "?from=now-" + range + "&to=now&theme=" + (dark ? "dark" : "light")
    : "";
  return (
    <div className="mb-6 space-y-5">
      {mode === "dashboard" && (
        <PageHeader
          title={t("平台概览")}
          description={data?.time ? new Date(data.time).toLocaleString(locale()) : undefined}
          action={
            <div className="flex gap-2">
              <Button
                asChild
                variant="outline"
              >
                <a href={adminHref("search")}>{t("全局搜索")}</a>
              </Button>
              <Button
                variant="outline"
                onClick={reload}
              >
                <RefreshCw size={15} />
                {t("刷新")}
              </Button>
            </div>
          }
        />
      )}
      {loading ? (
        <Loading />
      ) : error ? (
        <ErrorState error={error} />
      ) : (
        stats &&
        mode === "dashboard" && (
          <>
            <div className="grid grid-cols-2 gap-px overflow-hidden rounded-xl border bg-border sm:grid-cols-4 xl:grid-cols-7">
              {assets.map((key) => {
                const entry = adminNavigation.find((n) => n.id === key)!;
                return (
                  <a
                    key={key}
                    href={adminHref(key)}
                    className="group bg-card p-4 hover:bg-secondary"
                  >
                    <entry.icon
                      className="mb-3 text-primary"
                      size={18}
                    />
                    <div className="text-2xl font-semibold tabular-nums">
                      {stats[key]?.toLocaleString(locale()) ?? "—"}
                    </div>
                    <div className="mt-1 text-xs text-muted-foreground">{t(entry.name)}</div>
                  </a>
                );
              })}
            </div>
            <div className="grid gap-4 xl:grid-cols-[4fr_3fr]">
              {[actions.slice(0, 4), actions.slice(4)].map((list, i) => (
                <div
                  key={i}
                  className="rounded-xl border bg-card p-4"
                >
                  <div className="mb-3 text-sm font-semibold">
                    {t(i ? "当前待处理" : "过去 24 小时")}
                  </div>
                  <div
                    className={
                      i ? "grid grid-cols-3 gap-2" : "grid grid-cols-2 gap-2 sm:grid-cols-4"
                    }
                  >
                    {list.map(([key, label, page, query]) => (
                      <a
                        className="rounded-lg bg-muted/50 p-3 hover:bg-secondary"
                        key={key}
                        href={adminHref(
                          page,
                          i
                            ? query
                            : {
                                ...query,
                                from: new Date(Date.parse(data!.time) - 86400000).toISOString(),
                              },
                        )}
                      >
                        <div className="text-xs text-muted-foreground">{t(label)}</div>
                        <div
                          className={
                            "mt-1 text-xl font-medium tabular-nums " +
                            (stats[key] > 0 && !["builds", "releases"].includes(key)
                              ? "text-amber-700 dark:text-amber-400"
                              : "")
                          }
                        >
                          {stats[key] ?? "—"}
                          {key === "releases" &&
                            stats.releases > 0 &&
                            typeof stats.available === "number" && (
                              <span className="ml-2 text-xs font-normal text-muted-foreground">
                                {t("已可用")} {Math.round((stats.available / stats.releases) * 100)}
                                %
                              </span>
                            )}
                        </div>
                      </a>
                    ))}
                  </div>
                </div>
              ))}
            </div>
          </>
        )
      )}
      <section className="rounded-xl border bg-card">
        <div className="flex flex-wrap items-center gap-3 p-4">
          <ChartNoAxesCombined
            className="text-primary"
            size={18}
          />
          <strong className="text-sm">Grafana</strong>
          {(["usage", "runtime"] as const).map((k) => (
            <Button
              size="sm"
              variant={k === panel ? "secondary" : "ghost"}
              onClick={() => setPanel(k)}
              key={k}
            >
              {t(k === "usage" ? "请求与用量" : "资源池与探测")}
            </Button>
          ))}
          <div className="ml-auto flex flex-wrap items-center gap-3 text-xs">
            {links?.alerts && (
              <a
                target="_blank"
                rel="noreferrer"
                href={links.alerts}
              >
                {t("告警规则")} ↗
              </a>
            )}
            {source && (
              <>
                <select
                  className="rounded-md border bg-background p-2"
                  aria-label={t("时间范围")}
                  value={range}
                  onChange={(e) => setRange(e.target.value)}
                >
                  {["1h", "24h", "7d", "30d"].map((x) => (
                    <option key={x}>{x}</option>
                  ))}
                </select>
                <a
                  href={source}
                  target="_blank"
                  rel="noreferrer"
                  className="flex items-center gap-1 text-primary"
                >
                  {t("打开看板")}
                  <ArrowUpRight size={14} />
                </a>
              </>
            )}
          </div>
        </div>
        {source ? (
          <iframe
            title={"Grafana · " + panel}
            src={source + "&kiosk"}
            className="h-[65vh] min-h-96 w-full rounded-b-xl border-t"
            loading="lazy"
            referrerPolicy="no-referrer"
          />
        ) : (
          !loading && (
            <p className="border-t p-5 text-sm text-muted-foreground">
              {t("未接入 Grafana，请配置 worker_metrics.grafana_url。")}
            </p>
          )
        )}
      </section>
    </div>
  );
}

function useThemeChange(setDark: (value: boolean) => void) {
  useEffect(() => {
    const sync = () => setDark(document.documentElement.classList.contains("dark"));
    window.addEventListener("krun-theme-change", sync);
    return () => window.removeEventListener("krun-theme-change", sync);
  }, [setDark]);
}
