import { Plus, Trash2 } from "lucide-react";
import { SelectField } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import type { AccessView, AccessRule } from "@/lib/worker-access";
import { t } from "@/lib/i18n";

const names: Record<string, string> = {
  user: "用户账号",
  subject: "稳定标识",
  group: "用户组",
  email: "邮箱",
  email_domain: "邮箱域名",
};

export function AccessRules({
  title,
  description,
  view,
  rules,
  providers,
  full,
  change,
}: {
  title: string;
  description: string;
  view: AccessView;
  rules: AccessRule[];
  providers: string[];
  full: boolean;
  change: (rules: AccessRule[]) => void;
}) {
  function patch(index: number, values: Partial<AccessRule>) {
    change(rules.map((rule, i) => (i === index ? { ...rule, ...values } : rule)));
  }
  const types = view.available_rule_types;
  const metadata = (type: string) => view.rule_types?.find((r) => r.type === type);
  return (
    <section
      aria-label={title}
      className="grid min-w-0 gap-3"
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div>
          <h4 className="font-medium">{title}</h4>
          <p className="mt-1 text-xs text-muted-foreground">{description}</p>
        </div>
        {view.can_manage && (
          <Button
            size="sm"
            variant="outline"
            disabled={full || !providers.length || !types.length}
            onClick={() =>
              change([...rules, { type: types[0], provider: providers[0], value: "" }])
            }
          >
            <Plus />
            {t("添加规则")}
          </Button>
        )}
      </div>
      {rules.map((rule, index) => (
        <div
          key={index}
          className="grid min-w-0 grid-cols-[1fr_auto] items-center gap-2 md:grid-cols-[1fr_1fr_2fr_auto]"
        >
          <div className="col-span-2 grid min-w-0 grid-cols-2 gap-2 md:contents">
            <SelectField
              value={rule.provider}
              ariaLabel={t("身份源")}
              onChange={(provider) => patch(index, { provider })}
            >
              {!providers.includes(rule.provider) && (
                <option
                  value={rule.provider}
                  disabled
                >
                  {t("需重新选择")}
                </option>
              )}
              {providers.map((id) => (
                <option
                  key={id}
                  value={id}
                >
                  {id}
                </option>
              ))}
            </SelectField>
            <SelectField
              value={rule.type}
              ariaLabel={t("规则类型")}
              onChange={(type) => patch(index, { type, value: "" })}
            >
              {!types.includes(rule.type) && (
                <option
                  value={rule.type}
                  disabled
                >
                  {t("需重新选择")}
                </option>
              )}
              {types.map((type) => (
                <option
                  key={type}
                  value={type}
                >
                  {metadata(type)?.label || t(names[type] ?? type)}
                </option>
              ))}
            </SelectField>
          </div>
          <Input
            value={rule.value}
            aria-label={t("规则值")}
            placeholder={metadata(rule.type)?.placeholder || t(names[rule.type] ?? rule.type)}
            onChange={(e) => patch(index, { value: e.target.value })}
          />
          {view.can_manage && (
            <Button
              variant="ghost"
              size="icon-sm"
              aria-label={t("移除规则")}
              onClick={() => change(rules.filter((_, i) => index !== i))}
            >
              <Trash2 />
            </Button>
          )}
        </div>
      ))}
    </section>
  );
}
