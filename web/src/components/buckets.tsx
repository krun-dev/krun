import { useCallback, useEffect, useState } from "react";
import { api } from "@/lib/api";
import { useSuggestedShortName } from "@/lib/suggested-short-name";
import { cloudflare, cloudflareAccount } from "@/lib/cloudflare";
import { errorMessage, t } from "@/lib/i18n";
import type { WorkerBucket } from "@/lib/object-storage";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Field, Loading, PageHeader } from "@/components/common";
import { BucketObjects } from "@/components/bucket-objects";

export function BucketsPage({
  base,
  creation,
  detail,
  canUpdate,
  canWrite,
  canDelete,
  notify,
}: {
  base: string;
  creation?: { workspaceName: string; close: () => void };
  detail?: { id: string; back: () => void };
  canUpdate: boolean;
  canWrite: boolean;
  canDelete: boolean;
  notify: (message: string) => void;
}) {
  const [detailError, setDetailError] = useState("");
  const [opened, setOpened] = useState<WorkerBucket | null>(null);
  const [formError, setFormError] = useState("");
  const [name, setName] = useState("");
  const bucketName = useSuggestedShortName(name, 63).value;
  const [target, setTarget] = useState<WorkerBucket | null>(null);
  const [busy, setBusy] = useState(false);
  const [refresh, setRefresh] = useState(0);
  const selected = detail?.id;
  const reload = useCallback(() => setRefresh((value) => value + 1), []);
  useEffect(() => {
    setOpened(null);
    setDetailError("");
    if (!selected) {
      return;
    }
    const controller = new AbortController();
    void api<WorkerBucket>(
      base + "/buckets/" + encodeURIComponent(selected),
      "GET",
      undefined,
      controller.signal,
    )
      .then((bucket) => {
        if (!controller.signal.aborted) {
          setOpened(bucket);
        }
      })
      .catch((cause) => {
        if (!controller.signal.aborted) {
          setDetailError(errorMessage(cause));
        }
      });
    return () => controller.abort();
  }, [base, selected, refresh]);
  async function createBucket() {
    setBusy(true);
    setFormError("");
    try {
      await cloudflare(cloudflareAccount(base) + "/r2/buckets", "POST", { name: bucketName });
      notify(t("桶已创建，可在 Worker 环境中添加对象存储绑定。"));
      creation?.close();
    } catch (cause) {
      setFormError(errorMessage(cause));
    } finally {
      setBusy(false);
    }
  }
  async function toggleBucket() {
    if (!target) {
      return;
    }
    setBusy(true);
    try {
      await api(base + "/buckets/" + encodeURIComponent(target.name), "PATCH", {
        enabled: !target.enabled,
        revision: target.revision,
      });
      notify(target.enabled ? t("桶已停用。") : t("桶已启用。"));
    } catch (cause) {
      notify(errorMessage(cause));
    } finally {
      setBusy(false);
      setTarget(null);
      reload();
    }
  }
  function statusAction(bucket: WorkerBucket, transferring = false) {
    return (
      <Button
        variant="outline"
        size="sm"
        disabled={busy || transferring || !canUpdate}
        onClick={() => setTarget(bucket)}
      >
        {bucket.enabled ? t("停用") : t("启用")}
      </Button>
    );
  }

  const statusDialog = (
    <Dialog
      open={Boolean(target)}
      onOpenChange={(open) => {
        if (!busy && !open) {
          setTarget(null);
        }
      }}
    >
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{target?.enabled ? t("停用桶") : t("启用桶")}</DialogTitle>
          <DialogDescription>
            {target?.enabled
              ? t("停用会影响使用此桶的所有 Worker，已有数据保留。")
              : t("启用后，Worker 可以重新绑定和访问此桶。")}
          </DialogDescription>
        </DialogHeader>
        <p className="break-all font-mono text-sm">{target?.name}</p>
        <Button
          disabled={busy}
          onClick={() => void toggleBucket()}
        >
          {t("确认")}
        </Button>
      </DialogContent>
    </Dialog>
  );
  if (detail && opened?.enabled) {
    return (
      <>
        <BucketObjects
          key={base + opened.id}
          base={base}
          bucket={opened}
          canWrite={canWrite}
          canDelete={canDelete}
          statusAction={
            canUpdate ? (transferring) => statusAction(opened, transferring) : undefined
          }
          back={detail.back}
          notify={notify}
        />
        {statusDialog}
      </>
    );
  }
  if (detail) {
    return (
      <>
        <Button
          variant="ghost"
          onClick={detail.back}
        >
          {t("返回桶列表")}
        </Button>
        {detailError ? (
          <p
            role="alert"
            className="my-4 text-sm text-destructive"
          >
            {detailError}
          </p>
        ) : opened ? (
          <>
            <PageHeader
              title={opened.name}
              description={t("已停用")}
              action={canUpdate ? statusAction(opened) : undefined}
            />
            <p className="text-sm text-muted-foreground">
              {t("创建时间")} ·{" "}
              <time dateTime={opened.created_at}>
                {new Date(opened.created_at).toLocaleString()}
              </time>
            </p>
          </>
        ) : (
          <Loading />
        )}
        {statusDialog}
      </>
    );
  }
  if (!creation) return null;
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!busy && !open) creation.close();
      }}
    >
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{t("创建桶")}</DialogTitle>
          <DialogDescription>
            {t("所属工作空间：{{workspace}}", { workspace: creation.workspaceName })}
          </DialogDescription>
        </DialogHeader>
        <form
          className="grid gap-4"
          onSubmit={(event) => {
            event.preventDefault();
            void createBucket();
          }}
        >
          <Field label={t("桶名称")}>
            <Input
              autoFocus
              aria-label={t("桶名称")}
              value={name}
              placeholder="product-images"
              disabled={busy}
              onChange={(event) => setName(event.target.value)}
            />
          </Field>
          {formError ? (
            <p
              role="alert"
              className="text-sm text-destructive"
            >
              {formError}
            </p>
          ) : null}
          <Button
            type="submit"
            disabled={busy || !bucketName}
          >
            {busy ? t("保存中…") : t("创建桶")}
          </Button>
        </form>
      </DialogContent>
    </Dialog>
  );
}
