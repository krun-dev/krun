import { useEffect, useState, type FormEvent } from "react";
import {
  cloudflare,
  hyperdrivePath,
  listHyperdrive,
  type HyperdriveConfig,
} from "@/lib/cloudflare";
import { errorMessage, t } from "@/lib/i18n";
import { Empty, Field, PageHeader } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";

type FormAction = { type: "create" } | { type: "rotate" | "delete"; config: HyperdriveConfig };

export default function HyperdrivePage({
  base,
  resourceID,
  creation,
  canManage,
  notify,
}: {
  base: string;
  resourceID?: string;
  creation?: { workspaceName: string; close: () => void };
  canManage: boolean;
  notify: (message: string) => void;
}) {
  const endpoint = hyperdrivePath(base);
  const [items, setItems] = useState<HyperdriveConfig[] | null>(null);
  const [refresh, setRefresh] = useState(0);
  const [error, setError] = useState("");
  const [action, setAction] = useState<FormAction | null>(creation ? { type: "create" } : null);
  const [formError, setFormError] = useState("");
  const [scheme, setScheme] = useState("postgresql");
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    if (!resourceID) return;
    const controller = new AbortController();
    setError("");
    void listHyperdrive(base, controller.signal)
      .then((data) => {
        if (!controller.signal.aborted) setItems(data);
      })
      .catch((cause) => {
        if (!controller.signal.aborted) setError(errorMessage(cause));
      });
    return () => controller.abort();
  }, [base, refresh, resourceID]);

  function open(next: FormAction | null) {
    setFormError("");
    setAction(next);
  }

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!action) return;
    const values = new FormData(event.currentTarget);
    const password = String(values.get("password") || "");
    const path = action.type === "create" ? endpoint : endpoint + "/" + action.config.id;
    setBusy(true);
    setFormError("");
    try {
      if (action.type === "create") {
        await cloudflare(path, "POST", {
          name: values.get("name"),
          origin: {
            scheme,
            host: values.get("host"),
            port: Number(values.get("port")),
            database: values.get("database"),
            user: values.get("user"),
            password,
          },
        });
      } else if (action.type === "rotate") {
        await cloudflare(path, "PATCH", { origin: { password } });
      } else {
        await cloudflare(path, "DELETE");
      }
      open(null);
      setRefresh((current) => current + 1);
      notify(t("Hyperdrive 配置已更新。"));
      if (action.type === "create") creation?.close();
    } catch (cause) {
      setFormError(errorMessage(cause));
    } finally {
      setBusy(false);
    }
  }

  const item = items?.find(({ id }) => id === resourceID);
  const actionTitle =
    action?.type === "create"
      ? t("创建 Hyperdrive 配置")
      : action?.type === "rotate"
        ? t("轮换源库密码")
        : t("删除 Hyperdrive 配置");

  return (
    <>
      <PageHeader
        title="Hyperdrive"
        description={t("为 Worker 配置 PostgreSQL 或 MySQL 直连。")}
      />
      {creation ? null : error ? (
        <p
          role="alert"
          className="text-sm text-destructive"
        >
          {error}
        </p>
      ) : items === null ? (
        <p
          role="status"
          className="text-sm text-muted-foreground"
        >
          {t("加载中…")}
        </p>
      ) : !item ? (
        <Empty title={t("资源不存在或无权访问。")} />
      ) : (
        <div className="rounded-lg border">
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>{t("名称")}</TableHead>
                <TableHead>{t("源数据库")}</TableHead>
                <TableHead>{t("配置 ID")}</TableHead>
                {canManage && <TableHead>{t("操作")}</TableHead>}
              </TableRow>
            </TableHeader>
            <TableBody>
              <TableRow>
                <TableCell className="font-medium">{item.name}</TableCell>
                <TableCell>
                  {item.scheme === "mysql" ? "MySQL" : "PostgreSQL"} · {item.host}:{item.port}/
                  {item.database}
                </TableCell>
                <TableCell>
                  <code>{item.id}</code>
                </TableCell>
                {canManage && (
                  <TableCell>
                    <div className="flex gap-2">
                      <Button
                        variant="outline"
                        size="sm"
                        onClick={() => open({ type: "rotate", config: item })}
                      >
                        {t("轮换源库密码")}
                      </Button>
                      <Button
                        variant="outline"
                        size="sm"
                        onClick={() => open({ type: "delete", config: item })}
                      >
                        {t("删除")}
                      </Button>
                    </div>
                  </TableCell>
                )}
              </TableRow>
            </TableBody>
          </Table>
        </div>
      )}
      <Dialog
        open={Boolean(action)}
        onOpenChange={(shown) => {
          if (!shown && !busy) {
            open(null);
            if (action?.type === "create") creation?.close();
          }
        }}
      >
        <DialogContent className="max-h-[90dvh] overflow-y-auto">
          <DialogHeader>
            <DialogTitle>{actionTitle}</DialogTitle>
            <DialogDescription>
              {action?.type === "delete"
                ? t("删除后，使用此配置的 Worker 无法再建立新的数据库连接。")
                : t("绑定的 Worker 使用源库凭据直连数据库。")}
            </DialogDescription>
            {creation && (
              <p className="text-sm">
                {t("所属工作空间：{{workspace}}", { workspace: creation.workspaceName })}
              </p>
            )}
          </DialogHeader>
          {action && (
            <form
              className="grid gap-3"
              onSubmit={(event) => void submit(event)}
            >
              {action.type === "create" && (
                <>
                  <Field label={t("名称")}>
                    <Input
                      name="name"
                      required
                      maxLength={100}
                    />
                  </Field>
                  <Field label={t("数据库类型")}>
                    <select
                      name="scheme"
                      value={scheme}
                      onChange={(e) => setScheme(e.target.value)}
                      className="h-9 w-full rounded-md border bg-background px-3 text-sm text-foreground"
                    >
                      <option value="postgresql">PostgreSQL</option>
                      <option value="mysql">MySQL</option>
                    </select>
                  </Field>
                  <Field label={t("源库域名")}>
                    <Input
                      name="host"
                      required
                    />
                  </Field>
                  <Field label={t("端口")}>
                    <Input
                      name="port"
                      type="number"
                      key={scheme}
                      defaultValue={scheme === "mysql" ? 3306 : 5432}
                      min={1}
                      max={65535}
                      required
                    />
                  </Field>
                  <Field label={t("库名")}>
                    <Input
                      name="database"
                      required
                    />
                  </Field>
                  <Field label={t("源库用户名")}>
                    <Input
                      name="user"
                      required
                    />
                  </Field>
                </>
              )}
              {action.type !== "delete" && (
                <Field label={t("源库密码")}>
                  <Input
                    name="password"
                    type="password"
                    autoComplete="new-password"
                    required
                  />
                </Field>
              )}
              {formError && (
                <p
                  role="alert"
                  className="text-sm text-destructive"
                >
                  {formError}
                </p>
              )}
              <div className="flex justify-end gap-2">
                <Button
                  type="button"
                  variant="outline"
                  disabled={busy}
                  onClick={() => {
                    open(null);
                    if (action?.type === "create") creation?.close();
                  }}
                >
                  {t("取消")}
                </Button>
                <Button
                  type="submit"
                  disabled={busy}
                  variant={action.type === "delete" ? "destructive" : "default"}
                >
                  {action.type === "delete" ? t("删除") : t("保存")}
                </Button>
              </div>
            </form>
          )}
        </DialogContent>
      </Dialog>
    </>
  );
}
