import { api } from "./api.ts";

// A workspace owns its resources. Legacy organization resources use the organization ID.
export function cloudflareAccount(base: string) {
  const match = /^\/api\/v1\/orgs\/([^/]+)(?:\/workspaces\/([^/]+))?$/.exec(base);
  if (!match) throw new Error("Invalid resource scope");
  return "/api/v1/cloudflare/client/v4/accounts/" + (match[2] ?? match[1]);
}

export async function cloudflare<T>(
  path: string,
  method = "GET",
  input?: unknown,
  signal?: AbortSignal,
) {
  const envelope = await api<{ success: boolean; result: T }>(path, method, input, signal);
  if (envelope?.success !== true) throw new Error("Invalid Cloudflare response");
  return envelope.result;
}

export type HyperdriveConfig = {
  id: string;
  created_at?: string;
  name: string;
  scheme?: string;
  host: string;
  port: number;
  database: string;
  user: string;
};

type ConfigResponse = Pick<HyperdriveConfig, "id" | "name"> & {
  created_on?: string;
  origin: Omit<HyperdriveConfig, "id" | "name" | "created_at">;
};

export function hyperdrivePath(base: string) {
  return cloudflareAccount(base) + "/hyperdrive/configs";
}

export async function listHyperdrive(
  base: string,
  signal: AbortSignal,
): Promise<HyperdriveConfig[]> {
  const configs = await cloudflare<ConfigResponse[]>(
    hyperdrivePath(base),
    "GET",
    undefined,
    signal,
  );
  return configs.map(
    ({ id, name, created_on, origin: { scheme, host, port, database, user } }) => ({
      id,
      name,
      created_at: created_on,
      scheme,
      host,
      port,
      database,
      user,
    }),
  );
}
