import { ArrowUpRight, RefreshCw } from "lucide-react";
import { useEffect, useState } from "react";
import { Button } from "@/components/ui/button";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { api } from "@/lib/api";
import { errorMessage, t } from "@/lib/i18n";

const sections = ["metrics", "logs"] as const;
type Section = (typeof sections)[number];

const windows = [
  { minutes: 15, label: "最近 15 分钟" },
  { minutes: 60, label: "最近 1 小时" },
  { minutes: 360, label: "最近 6 小时" },
  { minutes: 1440, label: "最近 24 小时" },
] as const;

export function WorkerObservability({ base, environment }: { base: string; environment: string }) {
  const [section, setSection] = useState("metrics");
  const [level, setLevel] = useState("");
  const [range, setRange] = useState(() => ({ minutes: 60, end: Date.now() }));
  const from = range.end - range.minutes * 60_000;

  return (
    <Tabs
      value={section}
      onValueChange={setSection}
    >
      <div className="flex flex-wrap items-center justify-between gap-3">
        <TabsList aria-label={t("可观测")}>
          <TabsTrigger value="metrics">{t("指标")}</TabsTrigger>
          <TabsTrigger value="logs">{t("日志")}</TabsTrigger>
        </TabsList>
        <div className="flex flex-wrap items-center gap-2">
          {section === "logs" && (
            <label className="flex flex-wrap items-center gap-2 text-sm">
              {t("日志级别")}
              <select
                className="h-8 rounded-md border border-input bg-background px-2 text-sm focus-visible:outline-ring"
                value={level}
                onChange={(event) => setLevel(event.target.value)}
              >
                <option value="">{t("全部")}</option>
                {["debug", "log", "info", "warn", "error"].map((value) => (
                  <option
                    key={value}
                    value={value}
                  >
                    {value}
                  </option>
                ))}
              </select>
            </label>
          )}
          <label className="flex flex-wrap items-center gap-2 text-sm">
            {t("时间范围")}
            <select
              className="h-8 rounded-md border border-input bg-background px-2 text-sm focus-visible:outline-ring"
              value={range.minutes}
              onChange={(event) =>
                setRange({ minutes: Number(event.target.value), end: Date.now() })
              }
            >
              {windows.map(({ minutes, label }) => (
                <option
                  key={minutes}
                  value={minutes}
                >
                  {t(label)}
                </option>
              ))}
            </select>
          </label>
          <Button
            type="button"
            size="sm"
            variant="outline"
            onClick={() => setRange((current) => ({ ...current, end: Date.now() }))}
          >
            <RefreshCw aria-hidden="true" />
            {t("刷新")}
          </Button>
        </div>
      </div>
      {sections.map((section) => (
        <TabsContent
          key={section}
          value={section}
        >
          <DashboardFrame
            base={base}
            section={section}
            environment={environment}
            level={section === "logs" ? level : ""}
            from={from}
            to={range.end}
          />
        </TabsContent>
      ))}
    </Tabs>
  );
}

function DashboardFrame({
  base,
  section,
  environment,
  level,
  from,
  to,
}: {
  base: string;
  section: Section;
  environment: string;
  level: string;
  from: number;
  to: number;
}) {
  const [dashboard, setDashboard] = useState<{ dashboard_url?: string } | null>(null);
  const [error, setError] = useState("");
  const [theme, setTheme] = useState(() =>
    document.documentElement.classList.contains("dark") ? "dark" : "light",
  );

  useEffect(() => {
    const controller = new AbortController();
    api<{ dashboard_url?: string }>(base + "/" + section, "GET", undefined, controller.signal)
      .then(setDashboard)
      .catch((reason) => {
        if (!controller.signal.aborted) setError(errorMessage(reason));
      });
    return () => controller.abort();
  }, [base, section]);

  useEffect(() => {
    const syncTheme = () => {
      setTheme(document.documentElement.classList.contains("dark") ? "dark" : "light");
    };
    window.addEventListener("krun-theme-change", syncTheme);
    return () => window.removeEventListener("krun-theme-change", syncTheme);
  }, []);

  if (error)
    return (
      <p
        role="alert"
        className="text-sm text-destructive"
      >
        {error}
      </p>
    );
  if (!dashboard)
    return (
      <p
        role="status"
        className="text-sm text-muted-foreground"
      >
        {t("正在加载…")}
      </p>
    );
  if (!dashboard.dashboard_url) {
    return (
      <p className="text-sm text-muted-foreground">
        {section === "metrics"
          ? t("尚未配置 Grafana 指标看板。")
          : t("尚未配置 Grafana 日志看板。")}
      </p>
    );
  }

  const url = new URL(dashboard.dashboard_url);
  url.searchParams.set("var-environment", environment);
  if (section === "logs" && level) url.searchParams.set("var-level", level);
  url.searchParams.set("theme", theme);
  url.searchParams.set("from", String(from));
  url.searchParams.set("to", String(to));
  const embed = new URL(url);
  embed.searchParams.set("kiosk", "1");

  return (
    <div className="grid gap-3">
      <Button
        asChild
        variant="outline"
        size="sm"
        className="justify-self-end"
      >
        <a
          href={url.href}
          target="_blank"
          rel="noreferrer"
        >
          {t("在 Grafana 中打开")}
          <ArrowUpRight aria-hidden="true" />
        </a>
      </Button>
      <iframe
        src={embed.href}
        title={section === "metrics" ? t("Worker 指标") : t("Worker 日志")}
        referrerPolicy="no-referrer"
        className="h-[75vh] min-h-[32rem] w-full rounded-lg border bg-background"
      />
    </div>
  );
}
