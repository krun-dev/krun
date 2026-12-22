import { ArrowUpRight, RefreshCw } from "lucide-react";
import { useEffect, useMemo, useState } from "react";
import { Button } from "@/components/ui/button";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { api, APIError } from "@/lib/api";
import { errorMessage, locale, t } from "@/lib/i18n";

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
          {section === "logs" ? (
            <WorkerLogHistory
              base={base}
              environment={environment}
              level={level}
              from={from}
              to={range.end}
            />
          ) : (
            <DashboardFrame
              base={base}
              section={section}
              environment={environment}
              level=""
              from={from}
              to={range.end}
            />
          )}
        </TabsContent>
      ))}
    </Tabs>
  );
}

type DashboardWindow = {
  base: string;
  environment: string;
  level: string;
  from: number;
  to: number;
};

type LogHistory = {
  enabled: boolean;
  entries: {
    _time: string;
    _msg: string;
    level: string;
    version?: string;
    stack?: string;
  }[];
};

function formatLogAge(time: Date, now: number, formatter: Intl.RelativeTimeFormat) {
  const seconds = (time.getTime() - now) / 1000;
  const age = Math.abs(seconds);
  if (age >= 86_400) return formatter.format(Math.trunc(seconds / 86_400), "day");
  if (age >= 3600) return formatter.format(Math.trunc(seconds / 3600), "hour");
  if (age >= 60) return formatter.format(Math.trunc(seconds / 60), "minute");
  return formatter.format(Math.trunc(seconds), "second");
}

function WorkerLogHistory(props: DashboardWindow) {
  const query = new URLSearchParams({
    from: new Date(props.from).toISOString(),
    to: new Date(props.to).toISOString(),
  });
  if (props.level) query.set("level", props.level);
  const path = `${props.base}/environments/${encodeURIComponent(props.environment)}/log-entries?${query}`;
  const [result, setResult] = useState<{ path: string; history?: LogHistory; error?: string }>();
  const [now, setNow] = useState(Date.now);
  const language = locale();
  const relativeTime = useMemo(
    () => new Intl.RelativeTimeFormat(language, { numeric: "auto" }),
    [language],
  );
  const hasEntries = result?.path === path && Boolean(result.history?.entries.length);

  useEffect(() => {
    if (!hasEntries) return;
    setNow(Date.now());
    const timer = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, [hasEntries]);

  useEffect(() => {
    const controller = new AbortController();
    api<LogHistory>(path, "GET", undefined, controller.signal)
      .then((history) => {
        if (!controller.signal.aborted) setResult({ path, history });
      })
      .catch((reason) => {
        if (controller.signal.aborted) return;
        if (
          reason instanceof APIError &&
          reason.status === 404 &&
          reason.code === "RESOURCE_NOT_FOUND"
        ) {
          setResult({ path, history: { enabled: false, entries: [] } });
        } else {
          setResult({ path, error: errorMessage(reason) });
        }
      });
    return () => controller.abort();
  }, [path]);

  if (result?.path !== path) {
    return (
      <p
        role="status"
        className="text-sm text-muted-foreground"
      >
        {t("正在加载…")}
      </p>
    );
  }
  if (result.history?.enabled === false)
    return (
      <DashboardFrame
        {...props}
        section="logs"
      />
    );

  return (
    <div className="grid min-w-0 gap-3">
      <DashboardFrame
        {...props}
        section="logs"
        showFrame={false}
      />
      {result.error ? (
        <p
          role="alert"
          className="text-sm text-destructive"
        >
          {result.error}
        </p>
      ) : result.history?.entries.length ? (
        <ul
          aria-label={t("Worker 日志")}
          tabIndex={0}
          className="max-h-[min(60dvh,32rem)] min-w-0 divide-y overflow-y-auto overscroll-y-contain rounded-lg border bg-background focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none"
        >
          {result.history.entries.map((entry, index) => {
            const time = new Date(entry._time);
            const validTime = Number.isFinite(time.getTime());
            return (
              <li
                key={`${entry._time}-${index}`}
                className="min-w-0 space-y-1.5 px-3 py-2.5"
              >
                <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-muted-foreground">
                  <time
                    dateTime={entry._time}
                    title={validTime ? time.toLocaleString(language) : undefined}
                  >
                    {validTime ? formatLogAge(time, now, relativeTime) : entry._time}
                  </time>
                  <span className="font-medium">{entry.level}</span>
                  {entry.version && (
                    <span
                      className="max-w-full break-all font-mono"
                      title={entry.version}
                    >
                      {entry.version}
                    </span>
                  )}
                </div>
                <pre className="break-words whitespace-pre-wrap font-mono text-sm">
                  {entry.stack ? `${entry._msg}\n${entry.stack}` : entry._msg}
                </pre>
              </li>
            );
          })}
        </ul>
      ) : (
        <p
          role="status"
          className="text-sm text-muted-foreground"
        >
          {t("所选时间范围内没有日志。")}
        </p>
      )}
    </div>
  );
}

function DashboardFrame({
  base,
  section,
  environment,
  level,
  from,
  to,
  showFrame = true,
}: DashboardWindow & { section: Section; showFrame?: boolean }) {
  const [dashboard, setDashboard] = useState<{ dashboard_url?: string } | null>(null);
  const [error, setError] = useState("");
  const [theme, setTheme] = useState(() =>
    document.documentElement.classList.contains("dark") ? "dark" : "light",
  );

  useEffect(() => {
    const controller = new AbortController();
    setError("");
    setDashboard(null);
    api<{ dashboard_url?: string }>(base + "/" + section, "GET", undefined, controller.signal)
      .then((value) => {
        if (!controller.signal.aborted) setDashboard(value);
      })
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

  if (!showFrame && (error || !dashboard?.dashboard_url)) return null;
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

  let url: URL;
  try {
    url = new URL(dashboard.dashboard_url);
  } catch {
    return (
      <p
        role="alert"
        className="text-sm text-destructive"
      >
        {t("看板地址无效。")}
      </p>
    );
  }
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
      {showFrame && (
        <iframe
          src={embed.href}
          title={section === "metrics" ? t("Worker 指标") : t("Worker 日志")}
          referrerPolicy="no-referrer"
          className="h-[75vh] min-h-[32rem] w-full rounded-lg border bg-background"
        />
      )}
    </div>
  );
}
