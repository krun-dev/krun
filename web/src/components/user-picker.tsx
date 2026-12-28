import { useEffect, useId, useState } from "react";
import { useTranslation } from "react-i18next";
import { api, type List } from "@/lib/api";
import { t } from "@/lib/i18n";
import { Input } from "./ui/input";

type Match = { user_id: string; name: string; source_id: string; external_id?: string };

export function UserPicker({
  base,
  value,
  onChange,
  invite = false,
  label,
  disabled,
  name,
  hideLabel = false,
}: {
  base: string;
  value: string;
  onChange: (id: string) => void;
  invite?: boolean;
  label: string;
  disabled?: boolean;
  name?: string;
  hideLabel?: boolean;
}) {
  useTranslation();
  const id = useId();
  // Keep search text out of the parent form and its submission payload.
  const [draft, setDraft] = useState("");
  const [selected, setSelected] = useState<Match>();
  const [pastedID, setPastedID] = useState("");
  const [focused, setFocused] = useState(false);
  const [result, setResult] = useState<{ url: string; items: Match[]; error?: boolean }>();
  const [index, setIndex] = useState(-1);
  const q = draft.trim();
  const url =
    focused && !disabled && !value && Array.from(q).length >= 2
      ? base + "/users/search?q=" + encodeURIComponent(q) + (invite ? "&invite=true" : "")
      : "";
  const current = result?.url === url ? result : undefined;
  const options = current?.items ?? [];
  useEffect(() => {
    setIndex(-1);
    setResult(undefined);
    if (!url) return;
    const controller = new AbortController();
    const timer = setTimeout(() => {
      api<List<Match>>(url, "GET", undefined, controller.signal)
        .then((data) => {
          if (controller.signal.aborted) return;
          // A pasted legacy ID must match an actual local ID, never just
          // a name, email or LDAP account. Typed searches require selection.
          const exact = pastedID && pastedID === q && data.items.find((user) => user.user_id === q);
          if (exact) select(exact);
          else setResult({ url, items: data.items });
        })
        .catch(() => {
          if (!controller.signal.aborted) setResult({ url, items: [], error: true });
        });
    }, 250);
    return () => {
      clearTimeout(timer);
      controller.abort();
    };
  }, [url, pastedID]);
  function select(user: Match) {
    setPastedID("");
    setSelected(user);
    setDraft("");
    onChange(user.user_id);
  }
  function move(next: number) {
    setIndex(next);
    document.getElementById(id + "-" + next)?.scrollIntoView({ block: "nearest" });
  }
  const hint = t("搜索 LDAP、姓名、邮箱或粘贴本地 ID");
  return (
    <div className="relative grid min-w-0 flex-1 gap-2 text-sm font-medium">
      <label
        htmlFor={id}
        className={hideLabel ? "sr-only" : "leading-5"}
      >
        {label}
      </label>
      <Input
        id={id}
        autoComplete="off"
        required
        disabled={disabled}
        maxLength={254}
        placeholder={hint}
        aria-autocomplete="list"
        aria-controls={url ? id + "-list" : undefined}
        aria-activedescendant={url && options[index] ? id + "-" + index : undefined}
        value={value || draft}
        onFocus={() => setFocused(true)}
        onBlur={() => setFocused(false)}
        onClick={() => setFocused(true)}
        onChange={(e) => {
          setSelected(undefined);
          const text = e.target.value;
          const local = /^usr-[a-zA-Z0-9_-]+$/.test(text.trim());
          const pasted = (e.nativeEvent as InputEvent).inputType === "insertFromPaste";
          setPastedID(!local && pasted ? text.trim() : "");
          setDraft(local ? "" : text);
          onChange(local ? text.trim() : "");
        }}
        ref={(input) => {
          input?.setCustomValidity(
            !value && draft ? t("请从搜索结果选择用户，或粘贴本地用户 ID。") : "",
          );
        }}
        onKeyDown={(e) => {
          if (e.nativeEvent.isComposing) return;
          if (e.key === "Escape" && url) {
            e.preventDefault();
            e.stopPropagation();
            setFocused(false);
          }
          if (e.key === "Enter" && url) {
            e.preventDefault();
            if (options[index]) select(options[index]);
          }
          if (options.length && (e.key === "ArrowDown" || e.key === "ArrowUp")) {
            e.preventDefault();
            move(
              e.key === "ArrowDown"
                ? (index + 1) % options.length
                : index <= 0
                  ? options.length - 1
                  : index - 1,
            );
          }
        }}
        onInput={() => setFocused(true)}
      />
      {selected && value === selected.user_id && (
        <span
          role="status"
          className="text-xs font-normal text-muted-foreground break-all"
        >
          {[selected.name, selected.external_id, selected.source_id].filter(Boolean).join(" · ")}
        </span>
      )}
      {name && (
        <input
          type="hidden"
          name={name}
          value={value}
        />
      )}
      {url && (
        <div className="absolute top-full left-0 z-50 mt-1 max-h-60 w-full min-w-0 overflow-y-auto rounded-md border bg-popover p-1 text-popover-foreground shadow-lg">
          <div
            id={id + "-list"}
            role="listbox"
            aria-label={t("用户搜索结果")}
          >
            {options.map((user, i) => (
              <button
                key={user.user_id}
                id={id + "-" + i}
                type="button"
                role="option"
                aria-selected={index === i}
                tabIndex={-1}
                className="block w-full rounded-sm px-2 py-2 text-left break-all hover:bg-accent aria-selected:bg-accent"
                onMouseDown={(e) => e.preventDefault()}
                onClick={() => select(user)}
              >
                <span className="block">
                  {user.name || user.user_id}
                  {user.external_id && user.external_id !== user.name
                    ? " · " + user.external_id
                    : ""}
                </span>
                <span className="block text-xs font-normal text-muted-foreground">
                  {user.source_id} · {user.user_id}
                </span>
              </button>
            ))}
          </div>
          {!options.length && (
            <div
              className="p-2 text-xs font-normal text-muted-foreground"
              role="status"
            >
              {!current
                ? t("正在搜索…")
                : current.error
                  ? t("搜索失败，请重试或粘贴本地用户 ID。")
                  : invite
                    ? t(
                        "未找到用户。跨组织邀请请填写完整 LDAP 账号或已验证邮箱，并确认对方已登录过平台。",
                      )
                    : t("未找到可选用户，请核对账号和授权范围。")}
            </div>
          )}
        </div>
      )}
    </div>
  );
}
