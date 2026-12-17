import { rangeQuery } from "./range";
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
    super(
      errors.map((e) => e.message).join("; ") || `Request failed (${status})`,
    );
  }
}

export type Result<T> = { result: T; messages: Message[] };

async function request<T>(
  method: string,
  path: string,
  body?: unknown,
): Promise<Result<T>> {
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
    throw new ApiError(res.status, [
      { code: 0, message: `Unexpected response (${res.status})` },
    ]);
  }
  if (!res.ok || !env.success) throw new ApiError(res.status, env.errors ?? []);
  return { result: env.result, messages: env.messages ?? [] };
}

const get = <T>(path: string) => request<T>("GET", path).then((r) => r.result);

// --- Types (mirroring the platform's JSON) ---

export type User = {
  id: string;
  username: string;
  email?: string;
  created_on: string;
};

export type Deployment = {
  id: string;
  build: string;
  runtime_version: string;
  created_on: string;
  env?: string;
  source?: string;
  warnings?: string[];
  git?: GitRef;
  tag?: string;
  message?: string;
};

export type QueueConsumer = {
  id: string;
  script: string;
  batch_size?: number;
  max_retries?: number;
  max_wait_time_ms?: number;
  max_concurrency?: number;
  retry_delay?: number;
  dead_letter_queue?: string;
  created_on: string;
};

// celld's `queue info`.
export type QueueInfo = {
  backlogCount: number;
  backlogBytes: number;
  oldestMessageTimestamp: number | null;
  stored: number;
  paused: boolean;
};

export type Queue = {
  id: string;
  name: string;
  app?: string;
  consumer?: QueueConsumer;
  created_on: string;
  modified_on: string;
  producers: { app: string; binding: string }[];
  dead_letter_queue_for: string[];
  fleet?: string;
  info?: QueueInfo;
  info_error?: string;
};

export type QueueMessage = {
  id: string;
  bodyBase64: string;
  contentType: string;
  size: number;
  enqueuedAt: number;
  visibleAt: number;
  attempts: number;
  state: "visible" | "delayed" | "leased" | "moving" | "purging";
  leasedUntil: number | null;
  transferTarget: string | null;
  deadLetterSource: string | null;
};

export type QueueAction = "pause" | "resume" | "purge" | "redrive";

export type MediaModeStats = { jobs: number; failures: number; bytes_in: number; bytes_out: number; total_ms: number };

export type MediaJob = {
  at: string;
  mode: string;
  format?: string;
  width?: number;
  height?: number;
  bytes_in: number;
  bytes_out: number;
  ms: number;
  code?: number;
  error?: string;
};

export type AIProvider = {
  id: string;
  kind: string;
  base_url: string;
  default_base_url: string;
  account_id?: string;
  has_key: boolean;
  created_on: string;
};
export type AIModel = { name: string; provider: string; model: string; task?: string };
export type AICall = {
  at: string;
  app: string;
  model: string;
  provider?: string;
  upstream?: string;
  task?: string;
  ms: number;
  input_tokens?: number;
  output_tokens?: number;
  error?: string;
};
export type AIModelStats = {
  app: string;
  model: string;
  provider?: string;
  requests: number;
  errors: number;
  input_tokens: number;
  output_tokens: number;
  total_ms: number;
};
export type AIInfo = {
  providers: AIProvider[];
  models: AIModel[];
  default: string;
  default_model: string;
  workers: { app: string; binding: string }[];
  stats: { since: string; models: AIModelStats[]; recent: AICall[] };
  kinds: string[];
  tasks: string[];
};
export type AIProviderInput = { kind: string; base_url: string; account_id: string; key?: string; clear_key?: boolean };
export type AITryResult = { content_type: string; result?: unknown; text?: string; bytes?: string };

export type BrowserSession = {
  sessionId: string;
  app: string;
  startTime: number;
  connectionId?: string;
  connectionStartTime?: number;
  keepAliveMs: number;
  lastActive: number;
};
export type BrowserRecord = {
  sessionId: string;
  app: string;
  startTime: number;
  endTime: number;
  closeReason: number;
  closeReasonText: string;
};
export type BrowserInfo = {
  enabled: boolean;
  url?: string;
  reachable: boolean;
  error?: string;
  stats?: { maxConcurrentSessions: number; launched: number; failed: number; active: BrowserSession[]; history: BrowserRecord[] };
  workers: { app: string; binding: string }[];
  service_process: string;
};

export type MediaInfo = {
  enabled: boolean;
  url?: string;
  reachable: boolean;
  error?: string;
  celld_binding: boolean;
  celld_features: string[];
  stats?: {
    started: string;
    running: number;
    modes: Record<string, MediaModeStats>;
    recent: MediaJob[];
    settings: { max_input_mb: number; concurrency: number; timeout_s: number; max_output_s: number };
  };
  workers: { app: string; binding: string }[];
  service_process: string;
};

export type GitRef = {
  build: string;
  branch: string;
  commit: string;
  message?: string;
};

export type GitConfig = {
  repo: string;
  branch: string;
  root_dir: string;
  build_command: string;
  deploy_command: string;
  default_deploy_command: string;
  output_dir: string;
  vars: Record<string, string>;
  poll: boolean;
  has_token: boolean;
  account_id?: string;
  hook_created: boolean;
  hook_stale: boolean;
  webhook_url: string;
  webhook_secret: string;
  modified_on: string;
};

export type GitInput = {
  repo: string;
  branch: string;
  root_dir?: string;
  build_command?: string;
  deploy_command?: string;
  output_dir?: string;
  vars?: Record<string, string>;
  poll: boolean;
  token?: string | null; // undefined keeps it, "" removes it
  account_id?: string;
  build?: boolean;
  /** Where a new Worker runs (celld, workerd, pool:<name>; "" for the default). */
  runtime?: string;
};

export type GitProvider = "github" | "forgejo" | "gitlab";
export type GitAccount = {
  id: string;
  provider: GitProvider;
  base_url: string;
  login: string;
  created_on: string;
};
export type Repo = {
  full_name: string;
  clone_url: string;
  html_url: string;
  default_branch: string;
  private: boolean;
  updated_at: string;
};

export type WebhookSettings = {
  enabled: boolean;
  hostname: string;
  status?: string;
  error?: string;
  note?: string;
  warning?: string;
  tunnel: boolean;
  api_url: string;
  path: string;
  /** Workers connected to git, and where their webhooks go. */
  hooks: GitHook[];
};

export type GitHook = {
  app: string;
  repo: string;
  branch: string;
  poll: boolean;
  /** Homeflare created the webhook on the git host. */
  hook_created: boolean;
  /** It sends somewhere other than webhook_url now. */
  hook_stale: boolean;
  webhook_url: string;
};

export type PublicAPISettings = Omit<WebhookSettings, "api_url" | "path" | "hooks"> & {
  lan_url: string;
  public_url?: string;
};

export type MCPClient = {
  id: string;
  name: string;
  access: "admin" | "read" | "custom";
  groups: string[];
  /** The pools and Workers it's limited to; none: everything. */
  scope?: string[];
  token_id: string;
  created_on: string;
  last_used_on?: string;
  expires_on: string;
};

export type MCPSettings = Omit<WebhookSettings, "api_url" | "path" | "hooks"> & {
  lan_url: string;
  public_url?: string;
  clients: MCPClient[];
};

export type S3Bucket = {
  name: string;
  created_on: string;
  kind: "fleet" | "standalone" | "other";
  app?: string;
};
export type S3Object = {
  key: string;
  size: number;
  last_modified: string;
  etag: string;
};
export type S3Listing = {
  objects: S3Object[];
  prefixes: string[];
  next?: string;
};
export type S3Key = {
  access_key: string;
  name?: string;
  description?: string;
  expiration?: string;
  status?: string;
};

export type ServiceHost = Domain & {
  upstream: string;
  upstream_tls?: boolean;
  tls_insecure?: boolean;
  description?: string;
  process?: string;
};
export type ServiceInput = {
  upstream: string;
  tls_insecure?: boolean;
  exposure: Exposure;
  description?: string;
  process?: string;
};
export type Candidates = {
  containers: {
    id: string;
    name: string;
    image: string;
    state: string;
    unit?: string;
    pod?: string;
    pod_ports?: boolean;
    networks: string[];
    addresses: { upstream: string; note: string; used_by?: string }[];
  }[];
  user_services: {
    unit: string;
    description: string;
    active_state: string;
    sub_state: string;
  }[];
  podman_error?: string;
  systemd_error?: string;
};
export type RuleAction = "redirect" | "worker" | "upstream";
export type Rule = {
  id: string;
  host: string;
  path: string;
  action: RuleAction;
  target: string;
  status?: number;
  keep_uri?: boolean;
  upstream_tls?: boolean;
  tls_insecure?: boolean;
  enabled: boolean;
  description?: string;
  order: number;
};
export type RuleInput = Omit<Rule, "id" | "order" | "upstream_tls">;

export type Overview = {
  range: string;
  workers: {
    total: number;
    running: number;
    starting: number;
    failed: number;
    stopped: number;
    archived: number;
    unknown: number;
  };
  counts: {
    domains: number;
    services: number;
    rules: number;
    d1: number;
    r2: number;
    kv: number;
    git_accounts: number;
  };
  builds: {
    count: number;
    failed: number;
    minutes: number;
    previous_minutes: number;
  };
  recent_deployments: (Deployment & { app: string })[];
  recent_builds: Build[];
  metrics?: Metrics;
};

export type BuildStatus =
  "queued" | "running" | "success" | "failure" | "canceled";

export type Build = {
  id: string;
  app: string;
  trigger: "push" | "poll" | "manual";
  branch: string;
  commit?: string;
  author?: string;
  message?: string;
  status: BuildStatus;
  created_on: string;
  started_on?: string;
  finished_on?: string;
  deployment?: string;
  error?: string;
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
  /** Homeflare's version: a release (0.1.0) or a build past one (0.1.0-3-gabc1234, dev-abc1234). */
  version: string;
};

export type About = {
  version: string;
  /** The celld the runtimes run: `celld --version`, and its image's labels. */
  celld: {
    version?: string;
    features: string[];
    image: string;
    source?: string;
    revision?: string;
    error?: string;
  };
  /** Homeflare's CHANGELOG.md; "" when the image has none. */
  changelog: string;
};

export type Var = { name: string; type: "plain_text" | "json"; value: string };

// A celld Worker's conversion into a workerd pool of its own.
export type ConvertJob = {
  app: string;
  state: "running" | "done" | "failed";
  step: string;
  log: string[];
  error?: string;
  started: string;
  ended?: string;
};

export type App = {
  name: string;
  created_on: string;
  modified_on: string;
  url: string;
  /** Whether url serves the Worker; Wrangler's workers_dev: false turns it off. */
  default_domain: boolean;
  current?: Deployment;
  deployments: Deployment[];
  secrets: string[];
  vars: Var[];
  domains: Domain[];
  runtime?: { app: string; active: boolean; state: string };
  bindings: { name: string; type: string; target?: string; id?: string }[];
  /** Cron triggers, as Wrangler set them. */
  crons: string[];
  /** Queues whose messages this Worker consumes. */
  consumes: string[];
  /** Dead-letter queues its consumers send failed messages to. */
  dead_letters?: string[];
  git?: { repo: string; branch: string };
  stopped: boolean;
  archived: boolean;
  /** What runs it: celld (the default), workerd, or a workerd pool. */
  runtime_name?: "celld" | "pool";
  /** The workerd pool it runs in (runtime_name pool). */
  pool?: string;
};

export type MetricBucket = {
  t: number;
  requests: number;
  status_2xx: number;
  status_3xx: number;
  status_4xx: number;
  status_5xx: number;
  errors: number;
  scheduled: number;
  p50_ms: number;
  p90_ms: number;
  p95_ms: number;
  p99_ms: number;
};
export type MetricTotals = {
  requests: number;
  errors: number;
  scheduled: number;
  status_5xx: number;
  p50_ms: number;
  p90_ms: number;
  p95_ms: number;
  p99_ms: number;
};
export type Metrics = {
  since: number;
  until: number;
  bucket_ms: number;
  buckets: MetricBucket[];
  totals: MetricTotals;
  previous: MetricTotals;
  apps?: Record<string, MetricTotals>;
  /** The busiest request paths in the range, busiest first. */
  paths?: MetricPath[];
  /** The most frequent exceptions in the range. */
  exceptions?: MetricException[];
};
export type MetricPath = {
  app: string;
  path: string;
  requests: number;
  status_4xx: number;
  status_5xx: number;
  errors: number;
  p50_ms: number;
};
export type MetricException = {
  app: string;
  name: string;
  message: string;
  count: number;
  last_seen: number;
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
  policies: {
    id: string;
    effect: string;
    permission_groups: { id: string; name?: string }[];
    resources?: Record<string, string>;
  }[];
  value?: string;
  /** The pools and Workers it's limited to; none: everything. */
  homeflare_scope?: string[];
};

/** An account: a pool. homeflare_runtime is workerd or celld; homeflare_worker marks a pool of one. */
export type Account = {
  id: string;
  name: string;
  homeflare_pool?: string;
  homeflare_worker?: string;
  homeflare_runtime?: string;
};

// --- Calls ---

export type LogEvent = {
  id: string;
  app: string;
  trace_id?: string;
  timestamp: number;
  type: string;
  outcome: "ok" | "exception" | "unknown";
  request?: {
    method: string;
    url: string;
    headers?: Record<string, string>;
    client_ip?: string;
  };
  response?: { status: number };
  duration_ms: number;
  cron?: string;
  cell?: string;
  logs: { timestamp: number; level: string; message: string }[];
  exceptions: {
    timestamp: number;
    name: string;
    message: string;
    stack?: string;
  }[];
  spans?: TraceSpan[];
};

export type TraceSpan = {
  id: string;
  parent?: string;
  name: string;
  kind?: string;
  start: number; // unix ms
  duration_ms: number;
  error?: string;
  attrs?: Record<string, string>;
};

// Processes: containers and user service units on this machine.
export type ProcessKind = "container" | "unit" | "host";

// Containers manager (Podman). Owner says what runs a container: "manager"
// containers were made here and can be changed here.
export type ContainerOwner = "manager" | "homeflare" | "worker" | "unit" | "other";
export type ContainerPort = { container_port: number; host_port?: number; host_ip?: string; protocol?: string };
export type ManagedContainer = {
  id: string;
  name: string;
  image: string;
  state: string;
  status?: string;
  created: string;
  unit?: string;
  pod?: string;
  networks: string[];
  ports: ContainerPort[];
  labels?: Record<string, string>;
  owner: ContainerOwner;
  worker?: string;
  class?: string;
};
export type ContainerSpec = {
  name: string;
  image: string;
  command?: string[];
  env?: Record<string, string>;
  ports?: ContainerPort[];
  volumes?: { source: string; dest: string; read_only?: boolean }[];
  network?: string;
  restart?: "no" | "on-failure" | "always" | "unless-stopped";
};
export type ResourceSample = {
  t: number;
  cpu: number; // percent of one core; -1 when not tracked
  mem: number;
  mem_limit: number;
  net_rx: number; // bytes per second
  net_tx: number;
  disk_r: number;
  disk_w: number;
  pids: number;
  cpu_max?: number;
  mem_max?: number;
};
export type Process = {
  app?: string; // its Quadlet application (folder)
  quadlet?: string; // its Quadlet file
  key: string;
  kind: "container" | "unit";
  name: string;
  description?: string;
  image?: string;
  state: string;
  pod?: string;
  unit?: string;
  homeflare?: boolean;
  worker?: string;
  services: string[];
  networks?: string[];
  sample?: ResourceSample;
  /** The user's own: the Dashboard can start, stop, restart and pull it. */
  controllable?: boolean;
  /** Its tag names a newer local image than the one it runs. */
  newer_image?: boolean;
};
export type ProcessAction = "start" | "stop" | "restart" | "pull" | "update";
export type ProcessActionResult = { action: ProcessAction; pulled?: boolean; restarted?: boolean; newer_image?: boolean; note?: string };
export type HostInfo = {
  hostname: string;
  distribution: string;
  kernel: string;
  cpus: number;
  mem_total: number;
  mem_free: number;
  /** Free plus reclaimable cache: total minus this is what's in use. */
  mem_available?: number;
  uptime: string;
  podman_version: string;
};
// A process's Prometheus series (counters as rates per second).
export type AppMetricSeries = { name: string; labels?: string; kind: "counter" | "gauge" | "untyped"; family: string; points: [number, number][] };
export type AppMetrics = {
  url: string;
  last_at?: number;
  error?: string;
  dropped?: number;
  help?: Record<string, string>;
  series: AppMetricSeries[];
};
// What's on this machine's disks, measured every 10 minutes.
export type DiskUsage = {
  measuring: boolean;
  snapshot?: {
    at: number;
    took_ms: number;
    disk?: { path?: string; total: number; used: number; free: number };
    rustfs?: { total: number; used: number; free: number };
    images_size: number;
    images: { repository: string; tag: string; id: string; size: number; unique_size: number; containers: number }[];
    containers: { name: string; size: number; rw_size: number; status: string }[];
    volumes: { name: string; size: number; containers: string[] }[];
    buckets: { name: string; objects: number; size: number; partial?: boolean; error?: string }[];
    data: { name: string; size: number }[];
    errors?: Record<string, string>;
  };
};
// One of the user's Quadlet files; app is the folder it's in.
export type Quadlet = { name: string; unit: string; path: string; status: string; app?: string; pod?: string };
export type ProcessList = {
  processes: Process[];
  quadlets?: Quadlet[];
  host: { info?: HostInfo; sample?: ResourceSample };
  errors: Record<string, string>;
  sampling: boolean;
};
export type LogLine = { t: number; stream: string; text: string };
export type ProcessInspect = {
  container?: {
    id: string;
    name: string;
    image: string;
    command?: string[];
    state: string;
    health?: string;
    started_at?: string;
    restarts: number;
    restart_policy?: string;
    env: string[];
    mounts: { type: string; name?: string; source: string; destination: string; rw: boolean }[];
    ports: { container_port: string; host_ip?: string; host_port: string }[];
    networks: { name: string; ip?: string; aliases?: string[] }[];
    pod?: { id: string; name: string; containers: string[] };
    unit?: string;
    labels?: Record<string, string>;
  };
  unit?: {
    unit: string;
    description?: string;
    active_state: string;
    sub_state: string;
    since?: number;
    main_pid?: number;
    restarts: number;
    restart?: string;
    fragment?: string;
    source?: string;
    exec_start?: string[];
    requires?: string[];
    after?: string[];
    wanted_by?: string[];
  };
  quadlet?: { path: string; text?: string };
  errors?: Record<string, string>;
};
export type ResourceSeries = {
  since: number;
  until: number;
  step_ms: number;
  samples: ResourceSample[];
};

// Domains and DNS: Homeflare's resolver and the Cloudflare account's zones.
export type DomainEntry = {
  name: string;
  builtin?: boolean;
  resolver?: boolean;
  local?: boolean;
  cloudflare?: string;
  status?: string;
  records: number;
  generated: number;
  comment?: string;
};
export type ZoneList = {
  domains: DomainEntry[];
  resolver: boolean;
  cloudflare: boolean;
  cloudflare_error?: string;
};
export type DNSNetwork = {
  name: "lan" | "tailnet";
  ip: string;
  port: number;
  on: boolean;
};
export type GeneratedRecord = {
  name: string;
  type: string;
  value: string;
  source: string;
  link?: string;
};
export type DNSOverview = {
  enabled: boolean;
  domain: string;
  networks?: DNSNetwork[];
  upstreams?: string[];
  log_queries?: boolean;
  outside?: GeneratedRecord[];
  error?: string;
};
export type DNSRecord = {
  id: string;
  zone: string;
  name: string;
  type: "A" | "AAAA" | "TXT";
  value: string;
  ttl?: number;
  network?: "" | "lan" | "tailnet";
  comment?: string;
  created_on: string;
};
export type DNSRecordInput = Omit<DNSRecord, "id" | "zone" | "created_on">;
export type ZoneDetail = {
  zone: {
    name: string;
    builtin?: boolean;
    local?: boolean;
    comment?: string;
    records: number;
    generated: number;
  };
  records: DNSRecord[];
  generated: GeneratedRecord[];
  addresses: Record<string, string>;
};
export type LookupResult = {
  name: string;
  type: string;
  results: {
    network: string;
    server: string;
    answers: string[];
    error?: string;
    ms: number;
  }[];
};

const proc = (kind: ProcessKind, name: string) =>
  `/homeflare/v1/processes/${kind}/${encodeURIComponent(name)}`;

export type LogFilter = {
  apps?: string;
  q?: string;
  outcome?: string;
  level?: string;
  type?: string;
  issue?: string;
  since?: number;
  // field=value or field!=value conditions (see LogStats' group fields).
  where?: string[];
  // Response statuses: "404" or a class, "4xx"; comma-separated.
  status?: string;
  min_ms?: number;
  before?: number;
  // oldest | slowest (newest first when unset), paged by offset.
  sort?: string;
  offset?: number;
  limit?: number;
};

function logQuery(f: LogFilter) {
  const p = new URLSearchParams();
  for (const [k, v] of Object.entries(f)) {
    if (Array.isArray(v)) for (const x of v) p.append(k, x);
    else if (v !== undefined && v !== "") p.set(k, String(v));
  }
  const s = p.toString();
  return s ? `?${s}` : "";
}

export const groupFields = {
  path: "Path",
  status: "Status",
  method: "Method",
  host: "Host",
  type: "Invocation type",
  outcome: "Outcome",
  level: "Log level",
  exception: "Exception",
  cell: "Durable Object class",
  client_ip: "Client IP",
  user_agent: "User agent",
  app: "Worker",
} as const;
export type GroupField = keyof typeof groupFields;

// What a chart can show, of the events matching a filter.
export const measures = {
  requests: "Requests",
  invocations: "Invocations (requests, crons, alarms)",
  errors: "Failed invocations",
  error_rate: "Error rate (%)",
  scheduled: "Cron runs and alarms",
  p50: "Duration, median",
  p90: "Duration, p90",
  p95: "Duration, p95",
  p99: "Duration, p99",
  avg: "Duration, average",
} as const;
export type Measure = keyof typeof measures;
export type SeriesLine = { key: string; total: number; events: number; points: number[]; counts: number[] };
export type MetricSeries = {
  since: number;
  until: number;
  bucket_ms: number;
  measure: Measure;
  group_by?: GroupField;
  lines: SeriesLine[];
  other?: SeriesLine;
  compare?: SeriesLine;
  compare_ms?: number;
};
export type SavedView = { id: string; kind: "filter" | "chart"; page: string; name: string; query: string; created_on: string };
export type LogStats = {
  since: number;
  until: number;
  bucket_ms: number;
  buckets: { t: number; events: number; errors: number }[];
  total: { events: number; errors: number };
  group_by?: string;
  groups?: { key: string; events: number; errors: number; p50_ms: number; p90_ms: number; p95_ms: number; p99_ms: number }[];
};

export type KVNamespace = { id: string; title: string; homeflare_worker?: string; homeflare_pool?: string };
export type KVKey = { name: string; expiration?: number; metadata?: unknown };
export type Workflow = {
  id: string;
  name: string;
  script_name: string;
  class_name: string;
  created_on: string;
  modified_on: string;
  /** Crons that each start an instance (pool Workers only). */
  schedules?: { cron: string }[];
};

export type IssueKind = "exception" | "status" | "scan";
export type IssueStatus = "active" | "resolved" | "ignored";
export type Issue = {
  id: string;
  kind: IssueKind;
  title: string;
  frame?: string;
  sample: string;
  count: number;
  first_seen: number;
  last_seen: number;
  trend: number[];
  paths: { path: string; count: number }[];
  types: string[];
  event_id: string;
  status: IssueStatus;
  regressed?: boolean;
  status_at?: number;
  source?: string; // the Worker or service ("@<hostname>") it's from, set by the dashboard
};
export type Issues = { since: number; until: number; bucket_ms: number; issues: Issue[] };

export type D1Database = {
  uuid: string;
  name: string;
  created_at: string;
  homeflare_worker?: string;
  homeflare_pool?: string;
  num_tables?: number;
};
export type D1Result = {
  results: Record<string, unknown>[];
  success: boolean;
  meta: Record<string, unknown>;
};
export type R2Bucket = {
  name: string;
  creation_date: string;
  homeflare_worker?: string;
  homeflare_pool?: string;
};

/** A pool, Homeflare's equivalent of a Cloudflare account: a workerd pool of many Workers, or a Worker's own (celld or workerd). */
export type Pool = {
  id: string;
  name: string;
  runtime: string;
  instances: number;
  /** How many instances are running (workerd pools). */
  running?: number;
  /** A celld pool: the Worker it's named after, in its own celld fleet. */
  worker?: string;
  created_on: string;
  apps: string[];
  d1: string[];
  kv: string[];
  r2: string[];
  /** A workerd pool's instances' systemd units, and where its data is kept. */
  units?: string[];
  bucket?: string;
};

export type UsageMetric = { today: number; month: number; projected: number; max_day: number; top?: { app: string; value: number }[] };
export type UsageVerdict = { tier: string; fits: boolean; worst?: string; percent: number; over?: string[]; cost_usd?: number };
export type UsageTier = {
  name: string;
  plan: string;
  price_usd: number;
  daily?: Record<string, number>;
  monthly?: Record<string, number>;
  unlimited: boolean;
  note?: string;
};
export type UsageReport = {
  month: string;
  today: string;
  days_elapsed: number;
  days_in_month: number;
  tiers_as_of: string;
  tiers: UsageTier[];
  groups: { pool: string; apps: string[]; metrics: Record<string, UsageMetric>; verdicts: UsageVerdict[] }[];
  metered: string;
};
export type R2Object = {
  key: string;
  size: number;
  etag: string;
  last_modified: string;
  http_metadata: Record<string, string>;
  custom_metadata: Record<string, string>;
};
export type R2Listing = {
  objects: R2Object[];
  prefixes: string[];
  cursor: string;
  truncated: boolean;
};
/** One Durable Object's invocations in a range. */
export type DOInvocation = { id: string; requests: number; errors: number; alarms: number; p50_ms: number; p90_ms: number; p99_ms: number; wall_ms: number; last: number };
export type DOQueryResult = { columns: string[]; rows: unknown[][]; rows_read: number; rows_written: number; database_size: number; error?: string };
export type DOKVList = { kv: [string, unknown][]; alarm: number | null; database_size: number | null; error?: string };

export type DONamespace = {
  id: string;
  name: string;
  script: string;
  class: string;
};

async function raw<T>(
  method: string,
  path: string,
  body?: BodyInit,
  contentType?: string,
): Promise<T> {
  const res = await fetch(path, {
    method,
    credentials: "same-origin",
    headers: contentType ? { "Content-Type": contentType } : {},
    body,
  });
  const env = await res.json().catch(() => null);
  if (!res.ok || !env?.success)
    throw new ApiError(
      res.status,
      env?.errors ?? [{ code: 0, message: `Request failed (${res.status})` }],
    );
  return env as T;
}

// door calls a Durable Object's door, which answers its own JSON (an error
// as {error}, or the platform's envelope when the platform refuses).
async function door<T>(method: string, path: string, body?: unknown): Promise<T> {
  const res = await fetch(path, {
    method,
    credentials: "same-origin",
    headers: body === undefined ? {} : { "Content-Type": "application/json" },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  const out = await res.json().catch(() => null);
  if (!res.ok || out?.error || out?.success === false)
    throw new ApiError(res.status, out?.errors ?? [{ code: 0, message: out?.error ?? `Request failed (${res.status})` }]);
  return out as T;
}

const enc = encodeURIComponent;
const encKey = (key: string) => key.split("/").map(enc).join("/");

export type RuntimeNode = {
  id: string;
  address?: string;
  live: boolean;
  verdict: string;
  detail?: string;
  stats?: Record<string, string>;
};
export type RuntimeStore = {
  name: string;
  kind: "durable_object" | "d1" | "r2" | "kv" | "cache" | "other";
  class?: string;
  bytes: number;
  objects: number;
};
export type RuntimeInfo = {
  /** celld (a fleet, data in its bucket), workerd (one process, data in a volume) or pool. */
  runtime?: "celld" | "pool";
  /** The pool, for runtime pool. */
  pool?: string;
  bucket?: string;
  bucket_scope?: string;
  /** workerd: its version and what its volume holds. */
  state?: { version?: string; volume: string; stores: RuntimeStore[] };
  state_error?: string;
  memory_bytes?: number;
  unit: string;
  /** pool: the instances' units. */
  units?: string[];
  runtime_version?: string;
  status?: { app: string; active: boolean; state: string };
  checks?: { check: string; verdict: string; detail?: string }[];
  nodes?: RuntimeNode[];
  diagnose_error?: string;
  durable_objects?: { class: string; instances: number }[];
};
export type StorageInfo = {
  mode: "rustfs" | "bucket";
  endpoint: string;
  region: string;
  bucket: string;
  bucket_per_app: boolean;
  access_key: string;
  apps: { app: string; location: string; bucket: string; prefix?: string }[];
  backup: { bucket?: string; endpoint?: string };
};
export type FleetListing = {
  objects: { key: string; size: number; last_modified: string }[];
  prefixes: string[];
  next?: string;
};

export type SourceFile = {
  path: string;
  size: number;
  text: boolean;
  content?: string;
};
export type FileChange = {
  content: string;
  encoding?: "utf8" | "base64";
} | null;

// scope is the API path for a Worker's, a Service's ("@host") or everyone's
// logs and metrics.
function scope(app: string) {
  if (!app) return "/homeflare/v1";
  if (app.startsWith("@"))
    return `/homeflare/v1/services/${encodeURIComponent(app.slice(1))}`;
  return `/homeflare/v1/apps/${encodeURIComponent(app)}`;
}

export const api = {
  status: () => get<Status>("/homeflare/v1/status"),
  about: () => get<About>("/homeflare/v1/about"),
  session: () => get<{ user: User; via: string }>("/homeflare/v1/session"),
  setup: (body: {
    setup_token: string;
    username: string;
    email?: string;
    password: string;
  }) =>
    request<{ user: User; token: { id: string; name: string; value: string } }>(
      "POST",
      "/homeflare/v1/setup",
      body,
    ).then((r) => r.result),
  login: (username: string, password: string) =>
    request<{ user: User }>("POST", "/homeflare/v1/login", {
      username,
      password,
    }).then((r) => r.result),
  logout: () => request<null>("POST", "/homeflare/v1/logout"),

  apps: () => get<App[]>("/homeflare/v1/apps"),
  app: (name: string) =>
    get<App>(`/homeflare/v1/apps/${encodeURIComponent(name)}`),
  rollback: (name: string, deploymentId: string) =>
    request<{ deployment: Deployment }>(
      "POST",
      `/homeflare/v1/apps/${encodeURIComponent(name)}/deployments/${encodeURIComponent(deploymentId)}/rollback`,
    ),

  /** Homeflare's original account (unlisted): the view of every Worker and pool. */
  account: async (): Promise<Account> => ({ id: (await get<{ account_id: string }>("/homeflare/v1/session")).account_id, name: "Homeflare" }),
  /** Every account: one per pool, and one per Worker outside a pool. */
  accounts: () => get<Account[]>("/client/v4/accounts"),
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
    request<Domain>(
      "PUT",
      `/homeflare/v1/domains/${encodeURIComponent(hostname)}`,
      { app, exposure },
    ),
  deleteDomain: (hostname: string) =>
    request<{ hostname: string }>(
      "DELETE",
      `/homeflare/v1/domains/${encodeURIComponent(hostname)}`,
    ),

  d1List: (acct: string) =>
    get<D1Database[]>(`/client/v4/accounts/${acct}/d1/database`),
  d1Get: (acct: string, id: string) =>
    get<D1Database>(`/client/v4/accounts/${acct}/d1/database/${enc(id)}`),
  d1Query: (acct: string, id: string, sql: string) =>
    request<D1Result[]>(
      "POST",
      `/client/v4/accounts/${acct}/d1/database/${enc(id)}/query`,
      { sql },
    ).then((r) => r.result),

  kvNamespaces: (acct: string) =>
    get<KVNamespace[]>(`/client/v4/accounts/${acct}/storage/kv/namespaces?per_page=1000`),
  kvKeys: async (acct: string, ns: string, prefix: string, cursor?: string) => {
    const q = new URLSearchParams({ limit: "100" });
    if (prefix) q.set("prefix", prefix);
    if (cursor) q.set("cursor", cursor);
    const r = await raw<{ result: KVKey[]; result_info?: { cursor?: string } }>(
      "GET",
      `/client/v4/accounts/${acct}/storage/kv/namespaces/${enc(ns)}/keys?${q}`,
    );
    return { keys: r.result, cursor: r.result_info?.cursor || undefined };
  },
  kvValueURL: (acct: string, ns: string, key: string) =>
    `/client/v4/accounts/${acct}/storage/kv/namespaces/${enc(ns)}/values/${enc(key)}`,
  workflows: (acct: string) => get<Workflow[]>(`/client/v4/accounts/${acct}/workflows`),
  r2Buckets: (acct: string) =>
    get<{ buckets: R2Bucket[] }>(`/client/v4/accounts/${acct}/r2/buckets`).then(
      (r) => r.buckets,
    ),
  r2List: async (
    acct: string,
    bucket: string,
    prefix: string,
    cursor = "",
  ): Promise<R2Listing> => {
    const q = new URLSearchParams({ prefix, delimiter: "/" });
    if (cursor) q.set("cursor", cursor);
    const env = await raw<{
      result: R2Object[];
      result_info: {
        cursor: string;
        is_truncated: boolean;
        delimited: string[];
      };
    }>(
      "GET",
      `/client/v4/accounts/${acct}/r2/buckets/${enc(bucket)}/objects?${q}`,
    );
    return {
      objects: env.result,
      prefixes: env.result_info.delimited ?? [],
      cursor: env.result_info.cursor,
      truncated: env.result_info.is_truncated,
    };
  },
  r2ObjectURL: (acct: string, bucket: string, key: string, download = false) =>
    `/client/v4/accounts/${acct}/r2/buckets/${enc(bucket)}/objects/${encKey(key)}${download ? "?download=1" : ""}`,
  r2Put: (acct: string, bucket: string, key: string, file: Blob) =>
    raw<unknown>(
      "PUT",
      `/client/v4/accounts/${acct}/r2/buckets/${enc(bucket)}/objects/${encKey(key)}`,
      file,
      file.type || "application/octet-stream",
    ),
  r2Delete: (acct: string, bucket: string, key: string) =>
    raw<unknown>(
      "DELETE",
      `/client/v4/accounts/${acct}/r2/buckets/${enc(bucket)}/objects/${encKey(key)}`,
    ),

  doNamespaces: (acct: string) =>
    get<DONamespace[]>(
      `/client/v4/accounts/${acct}/workers/durable_objects/namespaces`,
    ),
  doObjects: (acct: string, id: string) =>
    get<{ id: string; hasStoredData: boolean }[]>(
      `/client/v4/accounts/${acct}/workers/durable_objects/namespaces/${enc(id)}/objects`,
    ),

  doClassInvocations: (app: string, hours = 24) =>
    get<{ class: string; requests: number; alarms: number; errors: number }[]>(`/homeflare/v1/apps/${encodeURIComponent(app)}/durable-objects-invocations?hours=${hours}`),
  doInvocations: (app: string, cls: string, range = "24h") =>
    get<DOInvocation[]>(`/homeflare/v1/apps/${enc(app)}/durable-objects/${enc(cls)}/invocations?${rangeQuery(range)}`),
  doQuery: (app: string, cls: string, id: string, sql: string, limit = 1000) =>
    door<DOQueryResult>("POST", `/homeflare/v1/apps/${enc(app)}/durable-objects/${enc(cls)}/query?id=${enc(id)}`, { sql, limit }),
  doKV: (app: string, cls: string, id: string, start?: string, limit = 100) =>
    door<DOKVList>("GET", `/homeflare/v1/apps/${enc(app)}/durable-objects/${enc(cls)}/kv?id=${enc(id)}&limit=${limit}${start ? `&start=${enc(start)}` : ""}`),
  runtimeInfo: (app: string) =>
    get<RuntimeInfo>(`/homeflare/v1/apps/${encodeURIComponent(app)}/runtime`),
  queues: (info = false) => get<Queue[]>(`/homeflare/v1/queues${info ? "?info=true" : ""}`),
  queue: (name: string) => get<Queue>(`/homeflare/v1/queues/${encodeURIComponent(name)}`),
  queueMessages: (name: string, limit = 20) =>
    get<{ messages: QueueMessage[] }>(`/homeflare/v1/queues/${encodeURIComponent(name)}/messages?limit=${limit}`),
  queueAction: (name: string, action: QueueAction) =>
    request<Record<string, unknown>>("POST", `/homeflare/v1/queues/${encodeURIComponent(name)}/${action}`).then((r) => r.result),
  media: () => get<MediaInfo>("/homeflare/v1/media"),
  ai: () => get<AIInfo>("/homeflare/v1/ai"),
  browser: () => get<BrowserInfo>("/homeflare/v1/browser"),
  putAIProvider: (id: string, body: AIProviderInput) =>
    request<AIInfo>("PUT", `/homeflare/v1/ai/providers/${enc(id)}`, body).then((r) => r.result),
  deleteAIProvider: (id: string) => request<AIInfo>("DELETE", `/homeflare/v1/ai/providers/${enc(id)}`).then((r) => r.result),
  aiProviderModels: (id: string) => get<string[]>(`/homeflare/v1/ai/providers/${enc(id)}/models`),
  putAIRouting: (models: AIModel[], def: string, defaultModel: string) =>
    request<AIInfo>("PUT", "/homeflare/v1/ai/routing", { models, default: def, default_model: defaultModel }).then((r) => r.result),
  tryAI: (model: string, inputs: Record<string, unknown>) =>
    request<AITryResult>("POST", "/homeflare/v1/ai/try", { model, inputs }).then((r) => r.result),
  storage: () => get<StorageInfo>("/homeflare/v1/storage"),
  fleetList: (app: string, prefix: string, token = "") =>
    get<FleetListing>(
      `/homeflare/v1/storage/${encodeURIComponent(app)}/list?prefix=${encodeURIComponent(prefix)}${token ? `&token=${encodeURIComponent(token)}` : ""}`,
    ),
  fleetObjectURL: (app: string, key: string) =>
    `/homeflare/v1/storage/${encodeURIComponent(app)}/object?key=${encodeURIComponent(key)}`,
  source: (app: string) =>
    get<{ deployment: string; source: string; files: SourceFile[] }>(
      `/homeflare/v1/apps/${encodeURIComponent(app)}/source`,
    ),
  putSource: (
    app: string,
    files: Record<string, FileChange>,
    opts: { fresh?: boolean; source?: "editor" | "dashboard"; runtime?: string } = {},
  ) =>
    request<unknown>(
      "PUT",
      `/homeflare/v1/apps/${encodeURIComponent(app)}/source`,
      { files, ...opts },
    ),
  // app "" means every Worker.
  // app is a Worker, "@<hostname>" for a Service, or "" for every Worker.
  metricsOf: (sources: string[], range: string) =>
    get<Metrics>(`/homeflare/v1/metrics?${rangeQuery(range)}&apps=${encodeURIComponent(sources.join(","))}`),
  metrics: (app: string, range: string) =>
    get<Metrics>(`${scope(app)}/metrics?${rangeQuery(range)}`),
  // A Worker's issues, or a service's ("@<hostname>").
  diskUsage: (refresh: boolean) => get<DiskUsage>(`/homeflare/v1/disk-usage${refresh ? "?refresh=1" : ""}`),
  appMetrics: (kind: ProcessKind, name: string) =>
    get<AppMetrics>(`/homeflare/v1/processes/${kind}/${encodeURIComponent(name)}/app-metrics`),
  setAppMetrics: (kind: ProcessKind, name: string, url: string) =>
    request<{ url: string }>("PUT", `/homeflare/v1/processes/${kind}/${encodeURIComponent(name)}/app-metrics`, { url }),
  issues: (app: string, range: string) => get<Issues>(`${scope(app)}/issues?${rangeQuery(range)}`),
  setIssue: (app: string, id: string, status: IssueStatus) =>
    request<null>("PUT", `${scope(app)}/issues/${id}`, { status }),
  logs: (app: string, f: LogFilter) =>
    get<LogEvent[]>(`${scope(app)}/logs${logQuery(f)}`),
  overview: (range: string) =>
    get<Overview>(`/homeflare/v1/overview?${rangeQuery(range)}`),
  allBuilds: () => get<Build[]>("/homeflare/v1/builds"),
  git: (app: string) =>
    get<GitConfig | null>(`/homeflare/v1/apps/${encodeURIComponent(app)}/git`),
  putGit: (app: string, body: GitInput) =>
    request<GitConfig>(
      "PUT",
      `/homeflare/v1/apps/${encodeURIComponent(app)}/git`,
      body,
    ),
  deleteGit: (app: string) =>
    request<null>(
      "DELETE",
      `/homeflare/v1/apps/${encodeURIComponent(app)}/git`,
    ),
  gitAccounts: () => get<GitAccount[]>("/homeflare/v1/git/accounts"),
  addGitAccount: (body: {
    provider: GitProvider;
    base_url?: string;
    token: string;
  }) =>
    request<GitAccount>("POST", "/homeflare/v1/git/accounts", body).then(
      (r) => r.result,
    ),
  removeGitAccount: (id: string) =>
    request<null>("DELETE", `/homeflare/v1/git/accounts/${id}`),
  accountRepos: (id: string) =>
    get<Repo[]>(`/homeflare/v1/git/accounts/${id}/repos`),
  branches: (body: {
    repo: string;
    account_id?: string;
    token?: string;
    app?: string;
  }) =>
    request<{ branches: string[]; default: string }>(
      "POST",
      "/homeflare/v1/git/branches",
      body,
    ).then((r) => r.result),
  appAction: (
    app: string,
    action: "start" | "stop" | "restart" | "archive" | "unarchive",
  ) =>
    request<App>(
      "POST",
      `/homeflare/v1/apps/${encodeURIComponent(app)}/${action}`,
    ).then((r) => r.result),
  pools: () => get<Pool[]>("/homeflare/v1/pools"),
  createPool: (name: string) => request<Pool>("POST", "/homeflare/v1/pools", { name }).then((r) => r.result),
  deletePool: (name: string) => request<unknown>("DELETE", `/homeflare/v1/pools/${encodeURIComponent(name)}`),
  usage: (month?: string) => get<UsageReport>(`/homeflare/v1/usage${month ? `?month=${month}` : ""}`),
  /** Creates a D1 database, KV namespace or R2 bucket in an account (a pool's id: the pool's). */
  createStore: (acct: string, kind: "d1" | "kv" | "r2", name: string) =>
    request<unknown>(
      "POST",
      kind === "d1"
        ? `/client/v4/accounts/${acct}/d1/database`
        : kind === "kv"
          ? `/client/v4/accounts/${acct}/storage/kv/namespaces`
          : `/client/v4/accounts/${acct}/r2/buckets`,
      kind === "kv" ? { title: name } : { name },
    ).then((r) => r.result),
  setRuntime: (app: string, runtime: string) =>
    request<App>(
      "POST",
      `/homeflare/v1/apps/${encodeURIComponent(app)}/runtime`,
      { runtime },
    ).then((r) => r.result),
  convert: (app: string) =>
    request<ConvertJob>("POST", `/homeflare/v1/apps/${encodeURIComponent(app)}/convert`).then((r) => r.result),
  convertJob: (app: string) =>
    request<ConvertJob>("GET", `/homeflare/v1/apps/${encodeURIComponent(app)}/convert`).then((r) => r.result),
  deleteApp: (app: string, withData: boolean) =>
    request<{ objects: number; warnings: string[] }>(
      "DELETE",
      `/homeflare/v1/apps/${encodeURIComponent(app)}${withData ? "?data=true" : ""}`,
    ).then((r) => r.result),
  s3Buckets: () =>
    get<{ buckets: S3Bucket[]; endpoint: string; prefix: string }>(
      "/homeflare/v1/s3/buckets",
    ),
  s3CreateBucket: (name: string) =>
    request<S3Bucket>("POST", "/homeflare/v1/s3/buckets", { name }).then(
      (r) => r.result,
    ),
  s3DeleteBucket: (bucket: string, force: boolean) =>
    request<null>(
      "DELETE",
      `/homeflare/v1/s3/buckets/${encodeURIComponent(bucket)}${force ? "?force=true" : ""}`,
    ),
  s3List: (bucket: string, prefix: string, cursor?: string) =>
    get<{ listing: S3Listing; kind: S3Bucket["kind"]; app?: string }>(
      `/homeflare/v1/s3/buckets/${encodeURIComponent(bucket)}/objects?prefix=${encodeURIComponent(prefix)}${cursor ? `&cursor=${encodeURIComponent(cursor)}` : ""}`,
    ),
  s3ObjectURL: (bucket: string, key: string) =>
    `/homeflare/v1/s3/buckets/${encodeURIComponent(bucket)}/object?key=${encodeURIComponent(key)}`,
  s3Put: async (bucket: string, key: string, file: Blob) => {
    const res = await fetch(
      `/homeflare/v1/s3/buckets/${encodeURIComponent(bucket)}/object?key=${encodeURIComponent(key)}`,
      {
        method: "PUT",
        credentials: "same-origin",
        headers: { "Content-Type": file.type || "application/octet-stream" },
        body: file,
      },
    );
    const env = await res.json().catch(() => ({
      success: false,
      errors: [{ code: 0, message: `Upload failed (${res.status})` }],
    }));
    if (!res.ok || !env.success)
      throw new ApiError(res.status, env.errors ?? []);
  },
  s3Delete: (bucket: string, q: { key?: string; prefix?: string }) =>
    request<{ deleted: number }>(
      "DELETE",
      `/homeflare/v1/s3/buckets/${encodeURIComponent(bucket)}/object?${q.prefix ? `prefix=${encodeURIComponent(q.prefix)}` : `key=${encodeURIComponent(q.key ?? "")}`}`,
    ).then((r) => r.result),
  s3Keys: () => get<S3Key[]>("/homeflare/v1/s3/keys"),
  s3CreateKey: (body: {
    name: string;
    description?: string;
    buckets: string[];
    read_only: boolean;
    expires_in_days?: number;
  }) =>
    request<{ key: S3Key; secret_key: string }>(
      "POST",
      "/homeflare/v1/s3/keys",
      body,
    ).then((r) => r.result),
  s3DeleteKey: (key: string) =>
    request<null>("DELETE", `/homeflare/v1/s3/keys/${encodeURIComponent(key)}`),
  services: () =>
    get<{ services: ServiceHost[]; tunnel: boolean; domain: string }>(
      "/homeflare/v1/services",
    ),
  serviceCandidates: () => get<Candidates>("/homeflare/v1/services/candidates"),
  putService: (name: string, body: ServiceInput) =>
    request<ServiceHost>(
      "PUT",
      `/homeflare/v1/services/${encodeURIComponent(name)}`,
      body,
    ).then((r) => r.result),
  deleteService: (name: string) =>
    request<null>(
      "DELETE",
      `/homeflare/v1/services/${encodeURIComponent(name)}`,
    ),
  rules: () =>
    get<{ rules: Rule[]; hosts: string[]; workers: string[] }>(
      "/homeflare/v1/rules",
    ),
  putRule: (id: string | undefined, body: RuleInput) =>
    request<Rule>(
      id ? "PUT" : "POST",
      id ? `/homeflare/v1/rules/${id}` : "/homeflare/v1/rules",
      body,
    ).then((r) => r.result),
  deleteRule: (id: string) =>
    request<null>("DELETE", `/homeflare/v1/rules/${id}`),
  moveRule: (id: string, up: boolean) =>
    request<Rule[]>("POST", `/homeflare/v1/rules/${id}/move`, { up }),
  publicAPISettings: () => get<PublicAPISettings>("/homeflare/v1/settings/api"),
  putPublicAPISettings: (body: { enabled: boolean; hostname: string }) => request<PublicAPISettings>("PUT", "/homeflare/v1/settings/api", body).then((r) => r.result),
  webhookSettings: () =>
    get<WebhookSettings>("/homeflare/v1/settings/webhooks"),
  putWebhookSettings: (body: { enabled: boolean; hostname: string }) =>
    request<WebhookSettings>(
      "PUT",
      "/homeflare/v1/settings/webhooks",
      body,
    ).then((r) => r.result),
  mcpSettings: () => get<MCPSettings>("/homeflare/v1/settings/mcp"),
  putMCPSettings: (body: { enabled: boolean; hostname: string }) =>
    request<MCPSettings>("PUT", "/homeflare/v1/settings/mcp", body).then((r) => r.result),
  signOutMCPClient: (id: string) =>
    request<MCPSettings>("DELETE", `/homeflare/v1/settings/mcp/clients/${encodeURIComponent(id)}`).then((r) => r.result),
  setupHook: (app: string) =>
    request<GitConfig>(
      "POST",
      `/homeflare/v1/apps/${encodeURIComponent(app)}/git/hook`,
    ).then((r) => r.result),
  removeHook: (app: string) =>
    request<null>(
      "DELETE",
      `/homeflare/v1/apps/${encodeURIComponent(app)}/git/hook`,
    ),
  builds: (app: string) =>
    get<Build[]>(`/homeflare/v1/apps/${encodeURIComponent(app)}/builds`),
  startBuild: (app: string) =>
    request<Build>(
      "POST",
      `/homeflare/v1/apps/${encodeURIComponent(app)}/builds`,
    ),
  cancelBuild: (app: string, id: string) =>
    request<null>(
      "POST",
      `/homeflare/v1/apps/${encodeURIComponent(app)}/builds/${id}/cancel`,
    ),
  buildLogURL: (app: string, id: string, follow = false) =>
    `/homeflare/v1/apps/${encodeURIComponent(app)}/builds/${id}/log${follow ? "?follow=1" : ""}`,
  // A measure over time for a Worker, a service ("@<host>"), several
  // (sources) or all of them (""); query holds measure, group, compare and
  // the Logs filters.
  metricSeries: (app: string, range: string, query: string, sources?: string[]) =>
    get<MetricSeries>(
      `${sources ? "/homeflare/v1" : scope(app)}/metrics/series?${rangeQuery(range)}${sources ? `&apps=${encodeURIComponent(sources.join(","))}` : ""}${query ? `&${query}` : ""}`,
    ),
  views: (page: string) => get<SavedView[]>(`/homeflare/v1/views?page=${encodeURIComponent(page)}`),
  saveView: (v: { kind: SavedView["kind"]; page: string; name: string; query: string }) =>
    request<SavedView>("POST", "/homeflare/v1/views", v),
  deleteView: (id: string) => request<unknown>("DELETE", `/homeflare/v1/views/${id}`),
  logStats: (app: string, f: LogFilter & { until?: number; group?: string }) =>
    get<LogStats>(`${scope(app)}/logs/stats${logQuery(f)}`),
  liveLogsURL: (app: string, f: LogFilter) =>
    `${scope(app)}/logs/live${logQuery(f)}`,

  zones: (refresh = false) =>
    get<ZoneList>(`/homeflare/v1/zones${refresh ? "?refresh=1" : ""}`),
  dns: () => get<DNSOverview>("/homeflare/v1/dns"),
  putDNSSettings: (upstreams: string[], logQueries: boolean) =>
    request<DNSOverview>("PUT", "/homeflare/v1/dns/settings", {
      upstreams,
      log_queries: logQueries,
    }).then((r) => r.result),
  dnsLookup: (name: string, type: string) =>
    get<LookupResult>(
      `/homeflare/v1/dns/lookup?name=${encodeURIComponent(name)}&type=${type}`,
    ),
  dnsZone: (zone: string) =>
    get<ZoneDetail>(`/homeflare/v1/dns/zones/${encodeURIComponent(zone)}`),
  addDNSZone: (name: string, local: boolean, comment = "") =>
    request<unknown>("POST", "/homeflare/v1/dns/zones", {
      name,
      local,
      comment,
    }),
  updateDNSZone: (name: string, local: boolean, comment = "") =>
    request<unknown>(
      "PUT",
      `/homeflare/v1/dns/zones/${encodeURIComponent(name)}`,
      { local, comment },
    ),
  deleteDNSZone: (name: string) =>
    request<unknown>(
      "DELETE",
      `/homeflare/v1/dns/zones/${encodeURIComponent(name)}`,
    ),
  putDNSRecord: (zone: string, id: string | undefined, body: DNSRecordInput) =>
    request<DNSRecord>(
      id ? "PUT" : "POST",
      `/homeflare/v1/dns/zones/${encodeURIComponent(zone)}/records${id ? `/${id}` : ""}`,
      body,
    ).then((r) => r.result),
  deleteDNSRecord: (zone: string, id: string) =>
    request<unknown>(
      "DELETE",
      `/homeflare/v1/dns/zones/${encodeURIComponent(zone)}/records/${id}`,
    ),

  containers: () => get<ManagedContainer[]>("/homeflare/v1/containers"),
  createContainer: (spec: ContainerSpec) =>
    request<{ name: string }>("POST", "/homeflare/v1/containers", spec).then((r) => r.result),
  containerAction: (name: string, action: "start" | "stop" | "restart") =>
    request<unknown>("POST", `/homeflare/v1/containers/${encodeURIComponent(name)}/${action}`),
  deleteContainer: (name: string) =>
    request<unknown>("DELETE", `/homeflare/v1/containers/${encodeURIComponent(name)}`),

  processes: () => get<ProcessList>("/homeflare/v1/processes"),
  processLogs: (kind: ProcessKind, name: string, tail = 300, until?: number) =>
    get<LogLine[]>(
      `${proc(kind, name)}/logs?tail=${tail}${until ? `&until=${until}` : ""}`,
    ),
  processLiveURL: (kind: ProcessKind, name: string) =>
    `${proc(kind, name)}/logs/live`,
  allProcessLogs: (f: { since: number; until?: number; q?: string; processes?: string; limit?: number }) => {
    const p = new URLSearchParams();
    for (const [k, v] of Object.entries(f)) if (v !== undefined && v !== "") p.set(k, String(v));
    return get<(LogLine & { kind: "container" | "unit"; name: string })[]>(`/homeflare/v1/processes/logs?${p}`);
  },
  processInspect: (kind: ProcessKind, name: string) => get<ProcessInspect>(`${proc(kind, name)}/inspect`),
  processAction: (kind: "container" | "unit", name: string, action: ProcessAction) =>
    request<ProcessActionResult>("POST", `${proc(kind, name)}/actions`, { action }).then((r) => r.result),
  processResources: (kind: ProcessKind, name: string, range: string) =>
    get<ResourceSeries>(`${proc(kind, name)}/resources?${rangeQuery(range)}`),
  serviceProcess: (name: string) =>
    get<{
      key: string;
      kind: "container" | "unit";
      name: string;
      auto: boolean;
    } | null>(`/homeflare/v1/services/${encodeURIComponent(name)}/process`),

  putVar: (app: string, name: string, type: Var["type"], value: unknown) =>
    request<Record<string, never>>(
      "PUT",
      `/homeflare/v1/apps/${encodeURIComponent(app)}/vars/${encodeURIComponent(name)}`,
      { type, value },
    ),
  deleteVar: (app: string, name: string) =>
    request<Record<string, never>>(
      "DELETE",
      `/homeflare/v1/apps/${encodeURIComponent(app)}/vars/${encodeURIComponent(name)}`,
    ),

  tokens: () => get<Token[]>("/client/v4/user/tokens"),
  permissionGroups: () =>
    get<PermissionGroup[]>("/client/v4/user/tokens/permission_groups"),
  createToken: (name: string, groupIds: string[], expiresOn?: string, resources?: Record<string, string>) =>
    request<Token>("POST", "/client/v4/user/tokens", {
      name,
      policies: [
        { effect: "allow", permission_groups: groupIds.map((id) => ({ id })), resources },
      ],
      expires_on: expiresOn || undefined,
    }).then((r) => r.result),
  deleteToken: (id: string) =>
    request<{ id: string }>("DELETE", `/client/v4/user/tokens/${id}`),
};

/**
 * The addresses that serve a Worker, best first: its default domain when
 * that's on, then its custom domains (active ones before any with an error).
 */
export function appUrls(app: App): string[] {
  const domains = [...app.domains].sort((a, b) => Number(a.status !== "active") - Number(b.status !== "active"));
  return [...(app.default_domain ? [app.url] : []), ...domains.map((d) => `https://${d.name}`)];
}
