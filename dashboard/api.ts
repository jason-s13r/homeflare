// Client for the Homeflare platform API. The Dashboard is served from the same
// origin, so the session cookie authenticates every call.

export type Message = { code: number; message: string };

type Envelope<T> = {
  success: boolean;
  errors: Message[];
  messages: Message[];
  result: T;
};

export class ApiError extends Error {
  constructor(
    public status: number,
    public errors: Message[],
  ) {
    super(errors.map((e) => e.message).join("; ") || `Request failed (${status})`);
  }
}

export type Result<T> = { result: T; messages: Message[] };

async function request<T>(method: string, path: string, body?: unknown): Promise<Result<T>> {
  const res = await fetch(path, {
    method,
    credentials: "same-origin",
    headers: body === undefined ? {} : { "Content-Type": "application/json" },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  let env: Envelope<T>;
  try {
    env = await res.json();
  } catch {
    throw new ApiError(res.status, [{ code: 0, message: `Unexpected response (${res.status})` }]);
  }
  if (!res.ok || !env.success) throw new ApiError(res.status, env.errors ?? []);
  return { result: env.result, messages: env.messages ?? [] };
}

const get = <T>(path: string) => request<T>("GET", path).then((r) => r.result);

// --- Types (mirroring the platform's JSON) ---

export type User = { id: string; username: string; email?: string; created_on: string };

export type Deployment = {
  id: string;
  build: string;
  runtime_version: string;
  created_on: string;
  env?: string;
  source?: string;
  warnings?: string[];
};

export type Exposure = "internal" | "public";

export type Domain = {
  id: string;
  name: string;
  app: string;
  exposure: Exposure;
  source: "route" | "manual";
  created_on: string;
  modified_on: string;
  zone_name?: string;
  dns_record_id?: string;
  status: string;
  error?: string;
  note?: string;
  warning?: string;
};

export type Status = {
  set_up: boolean;
  domain: string;
  edge: { domains: boolean; dns: boolean; tunnel: boolean };
};

export type Var = { name: string; type: "plain_text" | "json"; value: string };

export type App = {
  name: string;
  created_on: string;
  modified_on: string;
  url: string;
  current?: Deployment;
  deployments: Deployment[];
  secrets: string[];
  vars: Var[];
  domains: Domain[];
  runtime?: { app: string; active: boolean; state: string };
};

export type PermissionGroup = { id: string; name: string; scopes: string[] };

export type Token = {
  id: string;
  name: string;
  status: string;
  issued_on: string;
  modified_on: string;
  expires_on?: string;
  last_used_on?: string;
  policies: { id: string; effect: string; permission_groups: { id: string; name?: string }[] }[];
  value?: string;
};

export type Account = { id: string; name: string };

// --- Calls ---

export type LogEvent = {
  id: string;
  app: string;
  trace_id?: string;
  timestamp: number;
  type: string;
  outcome: "ok" | "exception" | "unknown";
  request?: { method: string; url: string; headers?: Record<string, string>; client_ip?: string };
  response?: { status: number };
  duration_ms: number;
  cron?: string;
  cell?: string;
  logs: { timestamp: number; level: string; message: string }[];
  exceptions: { timestamp: number; name: string; message: string; stack?: string }[];
};

export type LogFilter = { q?: string; outcome?: string; level?: string; type?: string; before?: number; limit?: number };

function logQuery(f: LogFilter) {
  const p = new URLSearchParams();
  for (const [k, v] of Object.entries(f)) if (v !== undefined && v !== "") p.set(k, String(v));
  const s = p.toString();
  return s ? `?${s}` : "";
}

export const api = {
  status: () => get<Status>("/homeflare/v1/status"),
  session: () => get<{ user: User; via: string }>("/homeflare/v1/session"),
  setup: (body: { setup_token: string; username: string; email?: string; password: string }) =>
    request<{ user: User; token: { id: string; name: string; value: string } }>("POST", "/homeflare/v1/setup", body).then(
      (r) => r.result,
    ),
  login: (username: string, password: string) =>
    request<{ user: User }>("POST", "/homeflare/v1/login", { username, password }).then((r) => r.result),
  logout: () => request<null>("POST", "/homeflare/v1/logout"),

  apps: () => get<App[]>("/homeflare/v1/apps"),
  app: (name: string) => get<App>(`/homeflare/v1/apps/${encodeURIComponent(name)}`),
  rollback: (name: string, deploymentId: string) =>
    request<{ deployment: Deployment }>(
      "POST",
      `/homeflare/v1/apps/${encodeURIComponent(name)}/deployments/${encodeURIComponent(deploymentId)}/rollback`,
    ),

  account: async (): Promise<Account> => (await get<Account[]>("/client/v4/accounts"))[0],
  putSecret: (accountId: string, app: string, name: string, text: string) =>
    request<{ name: string }>(
      "PUT",
      `/client/v4/accounts/${accountId}/workers/scripts/${encodeURIComponent(app)}/secrets`,
      { name, text, type: "secret_text" },
    ),
  deleteSecret: (accountId: string, app: string, name: string) =>
    request<null>(
      "DELETE",
      `/client/v4/accounts/${accountId}/workers/scripts/${encodeURIComponent(app)}/secrets/${encodeURIComponent(name)}`,
    ),

  putDomain: (hostname: string, app: string, exposure?: Exposure) =>
    request<Domain>("PUT", `/homeflare/v1/domains/${encodeURIComponent(hostname)}`, { app, exposure }),
  deleteDomain: (hostname: string) => request<{ hostname: string }>("DELETE", `/homeflare/v1/domains/${encodeURIComponent(hostname)}`),

  logs: (app: string, f: LogFilter) => get<LogEvent[]>(`/homeflare/v1/apps/${encodeURIComponent(app)}/logs${logQuery(f)}`),
  liveLogsURL: (app: string, f: LogFilter) => `/homeflare/v1/apps/${encodeURIComponent(app)}/logs/live${logQuery(f)}`,

  putVar: (app: string, name: string, type: Var["type"], value: unknown) =>
    request<Record<string, never>>("PUT", `/homeflare/v1/apps/${encodeURIComponent(app)}/vars/${encodeURIComponent(name)}`, { type, value }),
  deleteVar: (app: string, name: string) =>
    request<Record<string, never>>("DELETE", `/homeflare/v1/apps/${encodeURIComponent(app)}/vars/${encodeURIComponent(name)}`),

  tokens: () => get<Token[]>("/client/v4/user/tokens"),
  permissionGroups: () => get<PermissionGroup[]>("/client/v4/user/tokens/permission_groups"),
  createToken: (name: string, groupIds: string[], expiresOn?: string) =>
    request<Token>("POST", "/client/v4/user/tokens", {
      name,
      policies: [{ effect: "allow", permission_groups: groupIds.map((id) => ({ id })) }],
      expires_on: expiresOn || undefined,
    }).then((r) => r.result),
  deleteToken: (id: string) => request<{ id: string }>("DELETE", `/client/v4/user/tokens/${id}`),
};
