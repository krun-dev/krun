import { HistoryPagination, useHistoryPage } from "./history-pagination";
import { t } from "@/lib/i18n";
import { shortID, type Environment, type WorkerData } from "@/lib/workers";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { operationLabel } from "./shared";

export function ReleaseHistory({
  data,
  env,
  busy,
  onRollback,
}: {
  data: WorkerData;
  env: Environment;
  busy: boolean;
  onRollback: (version: string) => void;
}) {
  const history = data.histories[env.name] ?? [];
  const page = useHistoryPage(history.length);
  return (
    <Card className="py-0 shadow-none">
      <CardContent className="p-5">
        <div className="mb-4 flex flex-wrap items-center justify-between gap-2">
          <h3 className="font-medium">
            {env.name} · {t("发布历史")}
          </h3>
          <HistoryPagination
            label={t("发布历史")}
            page={page}
          />
        </div>
        {history.length === 0 ? (
          <p className="text-sm text-muted-foreground">{t("尚无成功生效的发布。")}</p>
        ) : (
          history.slice(page.start, page.end).map((h) => (
            <div
              key={h.operation_id}
              className="flex flex-wrap items-center justify-between gap-3 border-t py-3 first:border-0"
            >
              <div>
                <span
                  className="break-all text-sm font-medium"
                  title={h.version_id}
                >
                  {data.versions[h.version_id]?.tag || shortID(h.version_id)}
                </span>
                <p className="mt-1 text-xs text-muted-foreground">
                  {operationLabel(h.kind)} ·{" "}
                  <time dateTime={h.time}>{new Date(h.time).toLocaleString()}</time>
                </p>
              </div>
              <Button
                variant="outline"
                size="sm"
                disabled={busy || !env.enabled || env.version_id === h.version_id}
                onClick={() => onRollback(h.version_id)}
              >
                {t("回滚到此版本")}
              </Button>
            </div>
          ))
        )}
      </CardContent>
    </Card>
  );
}
