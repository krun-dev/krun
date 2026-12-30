import { useState } from "react";
import { t } from "@/lib/i18n";
import { Button } from "@/components/ui/button";

const sizes = [10, 20, 50, 100];

// Keep the selected snapshot visible when opening a configuration link or resizing.
export function useHistoryPage(
  total: number,
  selection?: { index: number; select: (index: number) => void },
) {
  const [size, setSize] = useState(sizes[0]);
  const [offset, setOffset] = useState(0);
  const pages = Math.max(1, Math.ceil(total / size));
  const index = Math.max(0, selection?.index ?? offset);
  const page = Math.min(pages, Math.floor(index / size) + 1);
  const start = (page - 1) * size;
  const move = selection?.select ?? setOffset;
  return {
    total,
    size,
    page,
    pages,
    start,
    end: Math.min(total, start + size),
    previous: () => move(start - size),
    next: () => move(start + size),
    resize(value: number) {
      setSize(value);
      setOffset(0);
    },
  };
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
