import { Component, type ErrorInfo, type ReactNode } from "react";
import { Button } from "@/components/ui/button";
import { t } from "@/lib/i18n";
import { logClientError } from "@/lib/logger";

type ErrorBoundaryProps = {
  children: ReactNode;
};

type ErrorBoundaryState = {
  error: Error | null;
};

export class ErrorBoundary extends Component<ErrorBoundaryProps, ErrorBoundaryState> {
  state: ErrorBoundaryState = { error: null };

  static getDerivedStateFromError(error: Error): ErrorBoundaryState {
    return { error };
  }

  componentDidCatch(error: Error, info: ErrorInfo) {
    logClientError("react_error_boundary", error, {
      component_stack: info.componentStack,
    });
  }

  render() {
    if (!this.state.error) {
      return this.props.children;
    }

    return (
      <main className="flex min-h-dvh items-center justify-center bg-background p-6 text-foreground">
        <div
          role="alert"
          className="w-full max-w-md space-y-4 rounded-xl border bg-card p-6 shadow-sm"
        >
          <div className="space-y-1.5">
            <h1 className="text-lg font-semibold">{t("页面渲染出现异常")}</h1>
            <p className="text-sm text-muted-foreground">
              {t("请刷新页面重试；详细错误信息已记录到浏览器控制台。")}
            </p>
          </div>
          {this.state.error.message && (
            <pre className="max-h-40 overflow-auto rounded-md border bg-muted/50 p-3 font-mono text-xs break-words whitespace-pre-wrap text-foreground">
              {this.state.error.message}
            </pre>
          )}
          <div className="flex justify-end">
            <Button
              type="button"
              onClick={() => window.location.reload()}
            >
              {t("刷新页面")}
            </Button>
          </div>
        </div>
      </main>
    );
  }
}
