import { useRef, useState } from "react";
import * as Tooltip from "radix-ui/tooltip";
import * as DropdownMenu from "radix-ui/dropdown-menu";
import { Building2, Check, ChevronsUpDown } from "lucide-react";
import { useTranslation } from "react-i18next";
import type { Organization } from "@/lib/api";
import { t } from "@/lib/i18n";
import { Input } from "./ui/input";

export function OrganizationSwitcher({
  organizations,
  searchable = false,
  value,
  onChange,
}: {
  organizations: Pick<Organization, "id" | "name" | "full_name" | "short_name">[];
  searchable?: boolean;
  value: string;
  onChange: (id: string) => void;
}) {
  useTranslation();
  const [search, setSearch] = useState("");
  const firstResult = useRef<HTMLDivElement>(null);
  const query = search.trim().toLowerCase();
  const matches = query
    ? organizations.filter(({ id, name, full_name, short_name }) =>
        [id, name, full_name, short_name].some((value) => value?.toLowerCase().includes(query)),
      )
    : organizations;
  const organization = organizations.find((item) => item.id === value);
  const name = organization?.name ?? t(organizations.length ? "选择组织" : "未加入组织");

  return (
    <DropdownMenu.Root
      onOpenChange={(open) => {
        if (!open) setSearch("");
      }}
    >
      <Tooltip.Provider delayDuration={300}>
        <Tooltip.Root>
          <Tooltip.Trigger asChild>
            <DropdownMenu.Trigger asChild>
              <button
                type="button"
                aria-label={`${t("切换组织")}: ${name}`}
                disabled={organizations.length === 0}
                className="flex w-full min-w-0 items-center gap-2.5 rounded-md px-2 py-2.5 text-left transition-colors hover:bg-secondary focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:cursor-default disabled:opacity-50 data-[state=open]:bg-secondary"
              >
                <span className="flex size-8 shrink-0 items-center justify-center rounded-md border bg-background">
                  <Building2
                    size={16}
                    aria-hidden="true"
                  />
                </span>
                <span className="min-w-0 flex-1 truncate text-sm font-medium">{name}</span>
                <ChevronsUpDown
                  size={14}
                  className="shrink-0 text-muted-foreground"
                  aria-hidden="true"
                />
              </button>
            </DropdownMenu.Trigger>
          </Tooltip.Trigger>
          <Tooltip.Portal>
            <Tooltip.Content
              side="right"
              sideOffset={8}
              collisionPadding={12}
              className="z-50 max-w-[min(24rem,calc(100vw-24px))] break-words rounded-md border bg-popover px-3 py-2 text-sm text-popover-foreground shadow-md"
            >
              {organization?.full_name || name}
            </Tooltip.Content>
          </Tooltip.Portal>
        </Tooltip.Root>
      </Tooltip.Provider>
      <DropdownMenu.Portal>
        <DropdownMenu.Content
          data-searchable={searchable}
          align="start"
          sideOffset={6}
          collisionPadding={12}
          className="z-50 max-h-[var(--radix-dropdown-menu-content-available-height)] w-[var(--radix-dropdown-menu-trigger-width)] data-[searchable=true]:w-[min(20rem,calc(100vw-24px))] overflow-y-auto rounded-md border bg-popover p-1 text-popover-foreground shadow-md"
        >
          {searchable ? (
            <div className="sticky top-0 z-10 bg-popover p-1">
              <Input
                autoFocus
                type="search"
                placeholder={t("搜索组织名称、短名或 ID")}
                aria-label={t("搜索组织名称、短名或 ID")}
                value={search}
                onChange={(event) => setSearch(event.target.value)}
                onKeyDown={(event) => {
                  if (event.key === "Escape") return;
                  event.stopPropagation();
                  if (event.nativeEvent.isComposing) return;
                  if (event.key === "ArrowDown" || event.key === "Enter") {
                    event.preventDefault();
                    if (event.key === "Enter") firstResult.current?.click();
                    else firstResult.current?.focus();
                  }
                }}
              />
            </div>
          ) : (
            <DropdownMenu.Label className="px-2 py-1.5 text-xs text-muted-foreground">
              {t("切换组织")}
            </DropdownMenu.Label>
          )}
          {!matches.length && (
            <p
              role="status"
              className="px-3 py-4 text-sm text-muted-foreground"
            >
              {t("没有匹配的组织")}
            </p>
          )}
          <DropdownMenu.RadioGroup value={value}>
            {matches.map((item, index) => (
              <DropdownMenu.RadioItem
                ref={index === 0 ? firstResult : undefined}
                key={item.id}
                value={item.id}
                title={item.full_name || item.name}
                onSelect={() => onChange(item.id)}
                className="flex min-h-10 cursor-default items-center gap-2 rounded-sm px-2 py-2 text-sm outline-none select-none data-[highlighted]:bg-accent data-[highlighted]:text-accent-foreground"
              >
                <span className="min-w-0 flex-1 break-words">
                  {item.name}
                  {searchable && (
                    <span className="block truncate font-mono text-xs text-muted-foreground">
                      {item.short_name ? item.short_name + " · " : ""}
                      {item.id}
                    </span>
                  )}
                </span>
                <span className="flex size-4 shrink-0 items-center justify-center">
                  <DropdownMenu.ItemIndicator>
                    <Check
                      size={14}
                      aria-hidden="true"
                    />
                  </DropdownMenu.ItemIndicator>
                </span>
              </DropdownMenu.RadioItem>
            ))}
          </DropdownMenu.RadioGroup>
        </DropdownMenu.Content>
      </DropdownMenu.Portal>
    </DropdownMenu.Root>
  );
}
