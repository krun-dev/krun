import { useEffect, useState } from "react";
import { api } from "@/lib/api";
import { errorMessage, t } from "@/lib/i18n";
import { Button } from "@/components/ui/button";

const sizes = [10, 20, 50, 100];

type PageRequest = { page: number; size: number; selected?: string };
type PageResult<T> = { items: T[]; total_count: number; page?: number };

export function useHistoryPage<T, Metadata = unknown>(
  endpoint: string,
  revision: unknown,
  selected?: string,
) {
  const [request, setRequest] = useState<PageRequest>({ page: 1, size: sizes[0], selected });
  const [response, setResponse] = useState<{
    endpoint: string;
    request: PageRequest;
    result?: PageResult<T> & Metadata;
    error?: string;
  }>();
  const { size } = request;
  useEffect(() => {
    if (!endpoint) return;
    const controller = new AbortController();
    const params = new URLSearchParams({ page: String(request.page), per_page: String(size) });
    if (request.selected) params.set("selected", request.selected);
    const url = endpoint + (endpoint.includes("?") ? "&" : "?") + params;
    void api<PageResult<T> & Metadata>(url, "GET", undefined, controller.signal)
      .then((result) => {
        if (controller.signal.aborted) return;
        const last = Math.max(1, Math.ceil(result.total_count / size));
        if (!result.items.length && request.page > last) {
          setRequest({ page: last, size });
          return;
        }
        setResponse({ endpoint, request, result });
      })
      .catch((cause) => {
        if (!controller.signal.aborted)
          setResponse({ endpoint, request, error: errorMessage(cause) });
      });
    return () => controller.abort();
  }, [endpoint, revision, request, size]);
  const current =
    response?.endpoint === endpoint && response.request === request ? response : undefined;
  const result = current?.result;
  const total = result?.total_count ?? 0;
  const page = result?.page ?? request.page;
  return {
    result,
    items: result?.items ?? [],
    total,
    size,
    page,
    pages: Math.max(1, Math.ceil(total / size)),
    loading: !!endpoint && !current,
    error: current?.error,
    retry: () => setRequest({ ...request }),
    locate: (id: string) => setRequest({ size, page: 1, selected: id }),
    previous: () => setRequest({ size, page: page - 1 }),
    next: () => setRequest({ size, page: page + 1 }),
    resize: (size: number) => setRequest({ size, page: 1, selected }),
  };
}

export function HistoryStatus({ page }: { page: ReturnType<typeof useHistoryPage> }) {
  if (page.error)
    return (
      <div
        role="alert"
        className="text-sm text-destructive"
      >
        {page.error}
        <Button
          variant="ghost"
          onClick={page.retry}
        >
          {t("重试")}
        </Button>
      </div>
    );
  if (page.loading)
    return (
      <p
        role="status"
        className="text-sm text-muted-foreground"
      >
        {t("加载中…")}
      </p>
    );
  return null;
}

export function HistoryPagination({
  label,
  page,
}: {
  label: string;
  page: ReturnType<typeof useHistoryPage>;
}) {
  if (page.total <= sizes[0]) return null;
  return (
    <nav
      aria-label={t("{{label}}分页", { label })}
      className="flex flex-wrap items-center gap-3 text-xs text-foreground"
    >
      <select
        aria-label={t("每页条数")}
        className="h-8 rounded-md border bg-background px-2 text-foreground"
        value={page.size}
        onChange={(event) => page.resize(Number(event.target.value))}
      >
        {sizes.map((size) => (
          <option
            key={size}
            value={size}
          >
            {t("每页 {{size}} 条", { size })}
          </option>
        ))}
      </select>
      <div className="flex flex-wrap items-center gap-2">
        <Button
          size="sm"
          variant="outline"
          className="px-2 text-xs"
          disabled={page.page === 1}
          onClick={page.previous}
        >
          {t("上一页")}
        </Button>
        <span
          aria-live="polite"
          className="text-muted-foreground tabular-nums"
        >
          {t("第 {{page}} 页，共 {{pages}} 页", { page: page.page, pages: page.pages })}
        </span>
        <Button
          size="sm"
          variant="outline"
          className="px-2 text-xs"
          disabled={page.page === page.pages}
          onClick={page.next}
        >
          {t("下一页")}
        </Button>
      </div>
    </nav>
  );
}
