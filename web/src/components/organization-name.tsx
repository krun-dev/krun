import type { ReactElement } from "react";
import * as Tooltip from "radix-ui/tooltip";
import type { Organization } from "@/lib/api";
import { t } from "@/lib/i18n";
import { Input } from "./ui/input";
import { cn } from "@/lib/utils";

type OrganizationLabel = Pick<Organization, "name" | "full_name">;

export function organizationTitle(organization: OrganizationLabel) {
  return organization.full_name || organization.name;
}

export function OrganizationName({
  organization,
  className,
  children,
}: {
  organization: OrganizationLabel;
  className?: string;
  children?: (name: string) => ReactElement;
}) {
  const title = organizationTitle(organization);
  if (!children) {
    return (
      <span
        className={cn("inline-block min-w-0 max-w-full truncate align-bottom", className)}
        title={title}
      >
        {organization.name}
      </span>
    );
  }

  // Attach the tooltip to the whole control so keyboard focus reveals it too.
  return (
    <Tooltip.Provider delayDuration={300}>
      <Tooltip.Root>
        <Tooltip.Trigger asChild>{children(organization.name)}</Tooltip.Trigger>
        <Tooltip.Portal>
          <Tooltip.Content
            side="right"
            sideOffset={8}
            collisionPadding={12}
            className="z-50 max-w-[min(24rem,calc(100vw-24px))] break-words rounded-md border bg-popover px-3 py-2 text-sm text-popover-foreground shadow-md"
          >
            {title}
          </Tooltip.Content>
        </Tooltip.Portal>
      </Tooltip.Root>
    </Tooltip.Provider>
  );
}

export function OrganizationNameInput({
  value,
  onChange,
}: {
  value: string;
  onChange: (name: string) => void;
}) {
  const invalid = !value.trim() || value.includes("\0");
  const tooLong = new TextEncoder().encode(value).length > 512;
  const error = tooLong ? t("组织名称最多 512 字节。") : invalid ? t("Name required") : "";
  return (
    <Input
      value={value}
      onChange={(event) => onChange(event.target.value)}
      ref={(input) => input?.setCustomValidity(error)}
      required
      placeholder={t("例如：Platform Engineering")}
    />
  );
}
