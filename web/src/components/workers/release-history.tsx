import { HistoryPagination, HistoryStatus, useHistoryPage } from "./history-pagination";
import { t } from "@/lib/i18n";
import { shortID, type Environment, type History, type WorkerData } from "@/lib/workers";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { operationLabel } from "./shared";

export function ReleaseHistory({
  base,
  data,
  env,
  busy,
  onRollback,
}: {
  base: string;
  data: WorkerData;
  env: Environment;
  busy: boolean;
  onRollback: (version: { id: string; tag?: string }) => void;
}) {
  const page = useHistoryPage<History>(
    base + "/environments/" + encodeURIComponent(env.name) + "/history",
    data,
  );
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
        {!page.result ? (
          <HistoryStatus page={page} />
        ) : page.items.length === 0 ? (
          <p className="text-sm text-muted-foreground">{t("尚无成功生效的发布。")}</p>
        ) : (
          page.items.map((h) => (
            <div
              key={h.operation_id}
              className="flex flex-wrap items-center justify-between gap-3 border-t py-3 first:border-0"
            >
              <div>
                <span
                  className="break-all text-sm font-medium"
                  title={h.version_id}
                >
                  {h.tag || shortID(h.version_id)}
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
                onClick={() => onRollback({ id: h.version_id, tag: h.tag })}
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
