import { t, locale } from "./i18n.ts";
import { notifyAuthRequired } from "./auth-required.ts";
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
  const response = await fetchAPI(path, method, input, signal);
  if (response.ok) onHeaders?.(response.headers);
  return readAPIJSON<T>(response);
}

export async function apiForm<T>(
  path: string,
  input: FormData,
  idempotencyKey: string,
  signal?: AbortSignal,
): Promise<T> {
  const response = await fetchAPI(path, "POST", input, signal, idempotencyKey);
  return readAPIJSON<T>(response);
}

export async function downloadAuditCSV(path: string): Promise<Blob> {
  const response = await fetchAPI(path, "GET");
  if (!response.ok) await readAPIJSON(response);
  if (!response.headers.get("Content-Type")?.startsWith("text/csv")) {
    throw new APIError(response.status, "INVALID_RESPONSE", t("控制服务响应异常，请稍后刷新。"));
  }
  return response.blob();
}

async function fetchAPI(
  path: string,
  method: string,
  input?: unknown,
  signal?: AbortSignal,
  idempotencyKey?: string,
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
    const response = await fetch("/api/auth/csrf", {
      method: "POST",
      credentials: "same-origin",
      signal,
      headers: { "Accept-Language": locale() },
    });
    notifyAuthRequired(response.status);
    if (!response.ok)
      throw new APIError(response.status, "CSRF_UNAVAILABLE", t("无法获取安全令牌"));
    headers["X-CSRF-Token"] = (await response.json()).csrf_token;
  }
  const response = await fetch(path, {
    method,
    headers,
    credentials: "same-origin",
    signal,
    body: multipart ? input : JSON.stringify(input),
  });
  notifyAuthRequired(response.status);
  return response;
}

async function readAPIJSON<T>(response: Response): Promise<T> {
  if (response.status === 204) return undefined as T;
  const raw = await response.text();
  let data;
  try {
    data = raw ? JSON.parse(raw) : {};
  } catch {
    throw new APIError(response.status, "INVALID_RESPONSE", t("控制服务响应异常，请稍后刷新。"));
  }
  if (!response.ok)
    throw new APIError(
      response.status,
      data.error?.code ?? String(data.errors?.[0]?.code ?? "REQUEST_FAILED"),
      data.error?.message ?? data.errors?.[0]?.message ?? t("请求失败"),
      data.request_id,
    );
  return data as T;
}
export type User = {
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
  conditions: { environments?: string[] };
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
