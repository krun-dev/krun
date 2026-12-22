export type APILogContext = {
  method: string;
  path: string;
  status: number;
  code: string;
  message: string;
  requestID?: string;
  durationMs: number;
};

function sanitizePath(path: string): string {
  const index = path.indexOf("?");
  return index === -1 ? path : path.slice(0, index);
}

export function isAbortError(error: unknown): boolean {
  return error instanceof DOMException
    ? error.name === "AbortError"
    : error instanceof Error && error.name === "AbortError";
}

export function logAPIError(context: APILogContext): void {
  const payload = {
    event: "api_request_failed",
    method: context.method,
    path: sanitizePath(context.path),
    status: context.status,
    code: context.code,
    message: context.message,
    request_id: context.requestID || undefined,
    duration_ms: Math.round(context.durationMs),
  };
  if (context.status >= 500 || context.status === 0) {
    console.error("[krun-web]", payload);
  } else {
    console.warn("[krun-web]", payload);
  }
}

export function logClientError(
  event: string,
  error: unknown,
  extra?: Record<string, unknown>,
): void {
  if (isAbortError(error)) {
    return;
  }
  const message = error instanceof Error ? error.message : String(error);
  const stack = error instanceof Error ? error.stack : undefined;
  console.error("[krun-web]", {
    event,
    message,
    stack,
    ...extra,
  });
}

let globalHandlersInstalled = false;

export function installGlobalErrorHandlers(): void {
  if (globalHandlersInstalled || typeof window === "undefined") {
    return;
  }
  globalHandlersInstalled = true;
  window.addEventListener("error", (event) => {
    logClientError("window_error", event.error ?? event.message, {
      filename: event.filename || undefined,
      lineno: event.lineno || undefined,
      colno: event.colno || undefined,
    });
  });
  window.addEventListener("unhandledrejection", (event) => {
    logClientError("unhandled_rejection", event.reason);
  });
}
