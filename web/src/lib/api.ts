import { t, locale } from "./i18n.ts";
import { notifyAuthRequired } from "./auth-required.ts";
import { isAbortError, logAPIError } from "./logger.ts";
export class APIError extends Error {
  status: number;
  code: string;
  requestID?: string;

  constructor(status: number, code: string, message: string, requestID?: string) {
    super(message);
    this.status = status;
    this.code = code;
    this.requestID = requestID;
  }
}
export async function api<T>(
  path: string,
  method = "GET",
  input?: unknown,
  signal?: AbortSignal,
  onHeaders?: (headers: Headers) => void,
): Promise<T> {
  const startedAt = performance.now();
  const response = await fetchAPI(path, method, input, signal, undefined, startedAt);
  if (response.ok) onHeaders?.(response.headers);
  return readAPIJSON<T>(response, { method, path, startedAt });
}

export async function apiForm<T>(
  path: string,
  input: FormData,
  idempotencyKey: string,
  signal?: AbortSignal,
): Promise<T> {
  const startedAt = performance.now();
  const response = await fetchAPI(path, "POST", input, signal, idempotencyKey, startedAt);
  return readAPIJSON<T>(response, { method: "POST", path, startedAt });
}

export async function downloadAuditCSV(path: string): Promise<Blob> {
  const startedAt = performance.now();
  const response = await fetchAPI(path, "GET", undefined, undefined, undefined, startedAt);
  if (!response.ok) await readAPIJSON(response, { method: "GET", path, startedAt });
  if (!response.headers.get("Content-Type")?.startsWith("text/csv")) {
    const requestID = response.headers.get("X-Request-ID") ?? undefined;
    const message = t("控制服务响应异常，请稍后刷新。");
    logAPIError({
      method: "GET",
      path,
      status: response.status,
      code: "INVALID_RESPONSE",
      message,
      requestID,
      durationMs: performance.now() - startedAt,
    });
    throw new APIError(response.status, "INVALID_RESPONSE", message, requestID);
  }
  return response.blob();
}

async function fetchAPI(
  path: string,
  method: string,
  input?: unknown,
  signal?: AbortSignal,
  idempotencyKey?: string,
  startedAt = performance.now(),
): Promise<Response> {
  if (!path.startsWith("/api/")) {
    throw new APIError(0, "INVALID_API_PATH", "Refusing a non-API request path");
  }
  const multipart = input instanceof FormData;
  const timeout = AbortSignal.timeout(multipart ? 180_000 : 20_000);
  signal = signal ? AbortSignal.any([signal, timeout]) : timeout;
  const headers: Record<string, string> = { "Accept-Language": locale() };
  if (!multipart) headers["Content-Type"] = "application/json";
  if (idempotencyKey) headers["Idempotency-Key"] = idempotencyKey;
  if (method !== "GET") {
    let response: Response;
    try {
      response = await fetch("/api/auth/csrf", {
        method: "POST",
        credentials: "same-origin",
        signal,
        headers: { "Accept-Language": locale() },
      });
    } catch (error) {
      if (!isAbortError(error)) {
        logAPIError({
          method: "POST",
          path: "/api/auth/csrf",
          status: 0,
          code: "NETWORK_ERROR",
          message: error instanceof Error ? error.message : String(error),
          durationMs: performance.now() - startedAt,
        });
      }
      throw error;
    }
    notifyAuthRequired(response.status);
    if (!response.ok) {
      const requestID = response.headers.get("X-Request-ID") ?? undefined;
      const message = t("无法获取安全令牌");
      logAPIError({
        method: "POST",
        path: "/api/auth/csrf",
        status: response.status,
        code: "CSRF_UNAVAILABLE",
        message,
        requestID,
        durationMs: performance.now() - startedAt,
      });
      throw new APIError(response.status, "CSRF_UNAVAILABLE", message, requestID);
    }
    headers["X-CSRF-Token"] = (await response.json()).csrf_token;
  }
  let response: Response;
  try {
    response = await fetch(path, {
      method,
      headers,
      credentials: "same-origin",
      signal,
      body: multipart ? input : JSON.stringify(input),
    });
  } catch (error) {
    if (!isAbortError(error)) {
      logAPIError({
        method,
        path,
        status: 0,
        code: "NETWORK_ERROR",
        message: error instanceof Error ? error.message : String(error),
        durationMs: performance.now() - startedAt,
      });
    }
    throw error;
  }
  notifyAuthRequired(response.status);
  return response;
}

async function readAPIJSON<T>(
  response: Response,
  request: { method: string; path: string; startedAt: number },
): Promise<T> {
  if (response.status === 204) return undefined as T;
  const raw = await response.text();
  const headerRequestID = response.headers.get("X-Request-ID") ?? undefined;
  let data;
  try {
    data = raw ? JSON.parse(raw) : {};
  } catch {
    const message = t("控制服务响应异常，请稍后刷新。");
    logAPIError({
      method: request.method,
      path: request.path,
      status: response.status,
      code: "INVALID_RESPONSE",
      message,
      requestID: headerRequestID,
      durationMs: performance.now() - request.startedAt,
    });
    throw new APIError(response.status, "INVALID_RESPONSE", message, headerRequestID);
  }
  if (!response.ok) {
    const code = data.error?.code ?? String(data.errors?.[0]?.code ?? "REQUEST_FAILED");
    const message = data.error?.message ?? data.errors?.[0]?.message ?? t("请求失败");
    const requestID = data.request_id ?? headerRequestID;
    logAPIError({
      method: request.method,
      path: request.path,
      status: response.status,
      code,
      message,
      requestID,
      durationMs: performance.now() - request.startedAt,
    });
    throw new APIError(response.status, code, message, requestID);
  }
  return data as T;
}
export type User = {
  directory_only?: boolean;
  membership?: "member";
  directory_synced?: boolean;
  user_id: string;
  name: string;
  email?: string;
  email_verified: boolean;
  source_id: string;
  subject: string;
  external_id?: string;
  status: string;
};
export type Me = {
  user: User;
  system_admin: boolean;
  credential_kind: string;
  revision: number;
};
export type Organization = {
  id: string;
  full_name?: string;
  short_name?: string;
  name: string;
  allowed_sources: string[];
  revision: number;
};
export type Group = {
  id: string;
  name: string;
  scope_kind: string;
  scope_id: string;
  members: string[];
  member_names?: Record<string, string>;
  revision: number;
};
export type Assignment = {
  assignment_id: string;
  subject_kind: string;
  subject_id: string;
  subject_name?: string;
  role_id: string;
  scope_kind: string;
  scope_id: string;
  scope_name?: string;
  conditions: { environments?: string[]; zone_id?: string };
  revision: number;
  revoke_blocked?: boolean;
};
export type Resource = {
  created_at: string;
  id: string;
  locator?: string;
  resource_path?: string;
  kind: string;
  name: string;
  organization_id: string;
  revision: number;
};
export type APIKey = {
  id: string;
  name: string;
  owner_user_id: string;
  organization_id?: string;
  organization_name?: string;
  prefix: string;
  revoked: boolean;
  expires_at: string | null;
  policy_revision: number;
  policy: Policy;
};
export type Policy = {
  schema_version: number;
  statements: {
    effect: "allow" | "deny";
    actions: string[];
    resource: {
      organization_id?: string;
      kind: string;
      ids?: string[];
      all_in_organization?: boolean;
      all_in_system?: boolean;
    };
    conditions: { environments?: string[] };
  }[];
};
export type Provider = { id: string; type: string; name: string };
export type Decision = {
  allowed: boolean;
  user_allowed: boolean;
  key_allowed: boolean;
  revision: number;
  reason: string;
};
type Audit = {
  id: string;
  time: string;
  actor: string;
  credential: string;
  action: string;
  resource: string;
  allowed: boolean;
  request_id: string;
};
export type AuditPageResponse = {
  items: Audit[];
  total: number;
  limit: number;
  has_more: boolean;
  cursor: string;
  next_cursor: string;
  as_of: string;
  retention_days: number;
};
export type List<T> = { items: T[]; next_after?: string };
