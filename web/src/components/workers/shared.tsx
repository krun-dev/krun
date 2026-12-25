import { useTranslation } from "react-i18next";
import { LoaderCircle } from "lucide-react";
import { t } from "@/lib/i18n";
import { pending } from "@/lib/workers";
import { Badge } from "@/components/ui/badge";
import { cn } from "@/lib/utils";

// Shared vocabulary for the Workers console: state labels
// and colours, and the public URL helper. Each panel imports only this module,
// so moving a tab into its own file never drags the whole page along.

export const states: Record<string, string> = {
  queued: "排队中",
  fetching: "拉取源码",
  building: "构建中",
  succeeded: "构建成功",
  failed: "失败",
  validating: "验证候选",
  committed: "已提交，生效中",
  available: "已生效",
  superseded: "已被替换",
};
export const stepStates: Record<string, string> = {
  pending: "等待执行",
  running: "处理中",
  done: "已完成",
  failed: "失败",
};
export const stepNames: Record<string, string> = {
  artifact: "检查构建产物",
  candidate: "验证新版本",
  commit: "提交部署",
  synchronize: "等待部署生效",
};
export function operationLabel(kind: string) {
  const labels: Record<string, string> = {
    publish: "发布",
    rollback: "回滚",
    secret: "更新 Secret",
  };
  return t(labels[kind] ?? "部署");
}

export const idempotency = () => crypto.randomUUID();

// Always the production form: the plain domain over HTTPS. Local tunnels
// (ports, Host headers) are a developer concern and stay out of the URL.
export function workerURL(host: string): string {
  return "https://" + host + "/";
}

export function Status({ state }: { state: string }) {
  useTranslation();
  return (
    <Badge
      variant="outline"
      className={cn(
        "gap-1",
        state === "failed"
          ? "text-destructive"
          : state === "available" || state === "succeeded"
            ? "text-primary"
            : "text-muted-foreground",
      )}
    >
      {pending(state) ? (
        <LoaderCircle
          size={12}
          className="animate-spin"
        />
      ) : null}
      {t(states[state] || state)}
    </Badge>
  );
}
