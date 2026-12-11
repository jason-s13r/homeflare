import { useState, type ReactNode } from "react";
import { Link } from "wouter";
import { Badge } from "@cloudflare/kumo";
import {
  CaretDownIcon,
  EnvelopeSimpleIcon,
  FlowArrowIcon,
  GaugeIcon,
  CaretUpIcon,
  ClockIcon,
  CodeIcon,
  CubeIcon,
  DatabaseIcon,
  FilmStripIcon,
  GlobeHemisphereWestIcon,
  HardDrivesIcon,
  HouseIcon,
  CpuIcon,
  KeyIcon,
  LockKeyIcon,
  PackageIcon,
  StackIcon,
  TagIcon,
} from "@phosphor-icons/react";
import { api, type App, type RuntimeInfo, type RuntimeStore } from "../api";
import { ago, short, useLoad, workerPath } from "../lib";
import { bytes } from "../pages/r2";
import { Canvas } from "./canvas";

export const bindingKinds: Record<string, { label: string; icon: React.ElementType; href?: (target: string, id?: string) => string }> = {
  d1: { label: "D1 database", icon: DatabaseIcon, href: () => "/d1" },
  r2_bucket: { label: "R2 bucket", icon: PackageIcon, href: (t) => `/r2/${t}` },
  kv_namespace: { label: "KV namespace", icon: KeyIcon, href: (_, id) => (id ? `/kv/${id}` : "/kv") },
  durable_object_namespace: { label: "Durable Object", icon: CubeIcon, href: () => "/durable-objects" },
  queue: { label: "Queue", icon: StackIcon, href: (t) => `/queues/${encodeURIComponent(t)}` },
  media: { label: "Media Transformations", icon: FilmStripIcon, href: () => "/media" },
  workflow: { label: "Workflow", icon: FlowArrowIcon, href: () => "/workflows" },
  service: { label: "Service binding", icon: CodeIcon, href: (t) => workerPath(t) },
  // No page of their own: the Bindings page lists every Worker's.
  ratelimit: { label: "Rate limit", icon: GaugeIcon, href: () => "/bindings?type=ratelimit" },
  send_email: { label: "Email sending", icon: EnvelopeSimpleIcon, href: () => "/bindings?type=send_email" },
  assets: { label: "Static assets", icon: PackageIcon, href: () => "/bindings?type=assets" },
  version_metadata: { label: "Version metadata", icon: TagIcon, href: () => "/bindings?type=version_metadata" },
  secrets_store_secret: { label: "Secrets Store secret", icon: LockKeyIcon, href: () => "/bindings?type=secrets_store_secret" },
  worker_loader: { label: "Worker Loader", icon: CodeIcon, href: () => "/bindings?type=worker_loader" },
};

// Where the connector lines meet a node: the middle of its header row.
export const HEADER_Y = "top-[1.375rem]";

/**
 * A Worker at a glance, as Cloudflare's Overview draws it: what reaches it
 * (domains, cron triggers, queues) on the left, the Worker in the middle,
 * what it reaches (its bindings) on the right, joined by lines. Below the
 * Worker, the Homeflare side: the celld fleet it runs as and the storage
 * that fleet keeps its data in, or on workerd its process and data volume. Always the same layout, on a pannable,
 * zoomable canvas, so a phone shows it the way a desktop does.
 */
export function WorkerDiagram({ app }: { app: App }) {
  const rt = useLoad(() => api.runtimeInfo(app.name), [app.name]);
  const domains = [
    ...(app.default_domain ? [{ key: "default", name: app.url.replace(/^https:\/\//, ""), public: false }] : []),
    ...app.domains.map((d) => ({ key: d.id, name: d.name, public: d.exposure === "public" })),
  ];
  // Domains always; cron triggers and queues only when the Worker has some.
  const inputs: { key: string; node: ReactNode; empty?: boolean }[] = [
    {
      key: "domains",
      node: (
        <Node title="Domains" count={domains.length} href={workerPath(app.name, "domains")}>
          {domains.map((d) => (
            <Item key={d.key} icon={d.public ? GlobeHemisphereWestIcon : HouseIcon} label={d.public ? "Public" : "Internal"}>
              <a href={`https://${d.name}`} target="_blank" rel="noreferrer" className="truncate text-kumo-link hover:underline">
                {d.name}
              </a>
            </Item>
          ))}
        </Node>
      ),
    },
    {
      key: "crons",
      empty: app.crons.length === 0,
      node: (
        <Node title="Cron triggers" count={app.crons.length}>
          {app.crons.map((c) => (
            <Item key={c} icon={ClockIcon}>
              <code className="font-mono">{c}</code>
            </Item>
          ))}
        </Node>
      ),
    },
    {
      key: "queues",
      empty: app.consumes.length === 0,
      node: (
        <Node title="Queues" count={app.consumes.length}>
          {app.consumes.map((q) => (
            <Item key={q} icon={StackIcon} label="Consumer">
              <Link href={`/queues/${encodeURIComponent(q)}`} className="truncate text-kumo-link hover:underline">
                {q}
              </Link>
            </Item>
          ))}
        </Node>
      ),
    },
  ].filter((n) => !n.empty);

  // Bindings grouped by kind, in the order Cloudflare lists them.
  const groups = new Map<string, App["bindings"]>();
  for (const b of app.bindings) groups.set(b.type, [...(groups.get(b.type) ?? []), b]);

  return (
    <Canvas label={`${app.name}: what reaches it, what it reaches, and where it runs`}>
      <div className="grid grid-cols-[17rem_2.5rem_19rem_2.5rem_19rem] items-start gap-y-0">
        {/* What reaches the Worker, each joined to one rail. */}
        <div className="flex flex-col gap-3">
          {inputs.map((n, i) => (
            <div key={n.key} className="relative">
              {n.node}
              <span aria-hidden className={`absolute left-full w-5 border-t border-kumo-line ${HEADER_Y}`} />
              {i < inputs.length - 1 && (
                <span aria-hidden className={`absolute left-[calc(100%+1.25rem)] h-[calc(100%+0.75rem)] border-l border-kumo-line ${HEADER_Y}`} />
              )}
            </div>
          ))}
        </div>
        <Arrow />
        {/* The Worker, the fleet it runs as, and where that keeps its data,
            straight down the middle: a long column either side can't push
            them away. */}
        <div className="flex flex-col">
          <WorkerNode app={app} />
          <Down />
          {(rt.data?.runtime ?? app.runtime_name) === "pool" ? (
            <>
              <PoolNode app={app} rt={rt.data} />
            </>
          ) : (rt.data?.runtime ?? app.runtime_name) === "workerd" ? (
            <>
              <WorkerdNode app={app} rt={rt.data} />
              <Down dashed />
              <VolumeNode app={app} rt={rt.data} />
            </>
          ) : (
            <>
              <FleetNode app={app} rt={rt.data} error={rt.error} />
              <Down dashed />
              <StorageNode app={app} rt={rt.data} />
            </>
          )}
        </div>
        <Arrow />
        <Node title="Bindings" count={app.bindings.length} href={workerPath(app.name, "settings")}>
          {[...groups].map(([type, list]) => {
            const kind = bindingKinds[type] ?? { label: type, icon: StackIcon };
            const Icon = kind.icon;
            return (
              <div key={type} className="px-3 py-2">
                <div className="mb-1 text-xs text-kumo-subtle">{kind.label}</div>
                {list.map((b) => (
                  <div key={b.name} className="grid grid-cols-[minmax(0,1fr)_auto_minmax(0,1fr)] items-center gap-2 py-0.5 text-sm">
                    <code className="truncate font-mono">{b.name}</code>
                    <span aria-hidden className="text-kumo-subtle">→</span>
                    <span className="flex min-w-0 items-center gap-1">
                      <Icon className="shrink-0 text-kumo-subtle" />
                      {b.target && kind.href ? (
                        <Link href={kind.href(b.target, b.id)} className="truncate text-kumo-link hover:underline">
                          {b.target}
                        </Link>
                      ) : (
                        <span className="truncate">{b.target ?? "—"}</span>
                      )}
                    </span>
                  </div>
                ))}
              </div>
            );
          })}
        </Node>
      </div>
    </Canvas>
  );
}

// A line across to the next column, with an arrowhead.
export function Arrow() {
  return (
    <div aria-hidden className="relative self-stretch">
      <span className={`absolute inset-x-0 border-t border-kumo-line ${HEADER_Y}`} />
      <span className={`absolute right-0 -translate-y-1/2 border-y-[4px] border-l-[6px] border-y-transparent border-l-kumo-subtle ${HEADER_Y}`} />
    </div>
  );
}

// A line down to the box below, with an arrowhead.
export function Down({ dashed }: { dashed?: boolean }) {
  return (
    <div aria-hidden className="relative h-8">
      <span className={`absolute left-1/2 top-0 h-full border-l border-kumo-line ${dashed ? "border-dashed" : ""}`} />
      <span className="absolute bottom-0 left-1/2 -translate-x-1/2 border-x-[4px] border-t-[6px] border-x-transparent border-t-kumo-subtle" />
    </div>
  );
}

// A diagram box: a header with a count, opening to list its items. Each
// starts open (the canvas has room); empty ones stay shut.
export function Node(props: { title: string; count: number; href?: string; children: ReactNode }) {
  const [open, setOpen] = useState(props.count > 0);
  const Caret = open ? CaretUpIcon : CaretDownIcon;
  return (
    <div className="overflow-hidden rounded-lg bg-kumo-base shadow-xs ring ring-kumo-line">
      <button
        type="button"
        disabled={props.count === 0}
        onClick={() => setOpen(!open)}
        className="flex h-11 w-full items-center gap-2 px-3 text-left font-medium enabled:hover:bg-kumo-tint"
        aria-expanded={open}
      >
        <span className="truncate">{props.title}</span>
        <Badge variant={props.count ? "neutral" : "outline"}>{props.count}</Badge>
        {props.count > 0 && <Caret className="ml-auto shrink-0 text-kumo-subtle" />}
      </button>
      {open && <div className="divide-y divide-kumo-line border-t border-kumo-line">{props.children}</div>}
      {open && props.href && (
        <div className="border-t border-kumo-line px-3 py-1.5 text-right text-xs">
          <Link href={props.href} className="text-kumo-link hover:underline">
            Manage
          </Link>
        </div>
      )}
    </div>
  );
}

export function Item(props: { icon: React.ElementType; label?: string; children: ReactNode }) {
  const Icon = props.icon;
  return (
    <div className="flex min-w-0 items-center gap-2 px-3 py-2 text-sm">
      <Icon className="shrink-0 text-kumo-subtle" />
      <span className="flex min-w-0 flex-1">{props.children}</span>
      {props.label && <span className="shrink-0 text-xs text-kumo-subtle">{props.label}</span>}
    </div>
  );
}

// The Worker itself: whether it runs, what's deployed, its config at a glance.
function WorkerNode({ app }: { app: App }) {
  const cur = app.current;
  const [state, dot] = app.archived
    ? ["Archived", "bg-kumo-inactive"]
    : !cur
      ? ["Not deployed", "bg-kumo-inactive"]
      : app.stopped
        ? ["Stopped", "bg-kumo-warning"]
        : app.runtime?.active
          ? ["Running", "bg-kumo-success"]
          : [app.runtime?.state ?? "Unknown", "bg-kumo-danger"];
  const row = (label: string, value: ReactNode) => (
    <div className="flex items-center justify-between gap-3 py-1 text-sm">
      <span className="text-kumo-subtle">{label}</span>
      <span className="min-w-0 truncate text-right">{value}</span>
    </div>
  );
  return (
    <div data-focus className="overflow-hidden rounded-lg bg-kumo-base shadow-sm ring ring-kumo-line">
      <div className="flex h-11 items-center gap-2 border-b border-kumo-line px-3 font-medium">
        <CodeIcon className="shrink-0" />
        <span className="truncate">{app.name}</span>
        <span className="ml-auto flex items-center gap-1.5 text-xs font-normal text-kumo-subtle">
          <span className={`size-2 rounded-full ${dot}`} />
          {state}
        </span>
      </div>
      <div className="px-3 py-2">
        {cur && row("Deployment", <Link href={workerPath(app.name, "deployments")} className="font-mono text-kumo-link hover:underline">{short(cur.id)}</Link>)}
        {cur && row("Deployed", ago(cur.created_on))}
        {row("Source", cur?.git ? "git" : (cur?.source ?? "—"))}
        {row(
          "Variables",
          <Link href={workerPath(app.name, "settings")} className="text-kumo-link hover:underline">
            {app.vars.length} · <LockKeyIcon className="inline" /> {app.secrets.length}
          </Link>,
        )}
        {row(
          "Observability",
          <span className="flex gap-2">
            <Link href={workerPath(app.name, "logs")} className="text-kumo-link hover:underline">Logs</Link>
            <Link href={workerPath(app.name, "metrics")} className="text-kumo-link hover:underline">Metrics</Link>
            <Link href={workerPath(app.name, "runtime")} className="text-kumo-link hover:underline">Runtime</Link>
          </span>,
        )}
      </div>
    </div>
  );
}

// The celld fleet the Worker runs as: its nodes, and its cells (Durable
// Objects, D1 databases and KV namespaces each live in one) drawn as a grid
// of squares, filled while held in memory. From celld diagnose, so it loads
// a moment after the rest. Beside it, the storage the fleet keeps its data in.
function FleetNode({ app, rt, error }: { app: App; rt?: RuntimeInfo; error?: Error }) {
  const live = (rt?.nodes ?? []).filter((n) => n.live);
  const sum = (k: string) => live.reduce((a, n) => a + (Number(n.stats?.[k]) || 0), 0);
  const owned = sum("owned_cells");
  const resident = sum("resident_cells");
  const rss = sum("rss_bytes");
  const instances = (rt?.durable_objects ?? []).reduce((a, d) => a + d.instances, 0);
  // Every cell the app has is in its bucket; the ones in memory are active.
  // Up to 200, a square per cell; past that, a 5 × 20 waffle of 1% squares.
  // Any cell in memory fills at least one.
  const total = Math.max(instances, owned, resident);
  const perCell = total <= 200;
  const squares = perCell ? total : 100;
  const filled = perCell ? resident : total ? Math.max(resident ? 1 : 0, Math.round((resident / total) * 100)) : 0;
  return (
    <div className="relative">
      <div className="overflow-hidden rounded-lg bg-kumo-base shadow-xs ring ring-kumo-line">
        <Link href={workerPath(app.name, "runtime")} className="flex h-11 items-center gap-2 border-b border-kumo-line px-3 font-medium hover:bg-kumo-tint">
          <CpuIcon className="shrink-0" />
          celld fleet
          <Badge variant={live.length ? "neutral" : "outline"}>{rt ? `${live.length} node${live.length === 1 ? "" : "s"}` : "…"}</Badge>
        </Link>
        <div className="px-3 py-2 text-sm">
          {error && <p className="text-kumo-danger">{error.message}</p>}
          {!rt && !error && <p className="text-kumo-subtle">Asking celld…</p>}
          {rt && (
            <>
              <div className="flex justify-between py-0.5">
                <span className="text-kumo-subtle">Cells</span>
                <span className="tabular-nums">
                  {resident} in memory of {total}
                </span>
              </div>
              <div
                className="my-1.5 grid w-max grid-cols-[repeat(20,0.625rem)] auto-rows-[0.625rem] gap-[3px]"
                title={
                  total
                    ? `${resident} of ${total} cells in memory (green); the rest are in storage, idle (grey)${perCell ? "" : ". Each square is 1% of them"}`
                    : "No cells yet"
                }
              >
                {Array.from({ length: squares }, (_, i) => (
                  <span key={i} className={`rounded-[2px] ${i < filled ? "bg-(--hf-accent)" : "bg-kumo-fill ring ring-kumo-hairline"}`} />
                ))}
              </div>
              <div className="flex justify-between py-0.5">
                <span className="text-kumo-subtle">Durable Objects</span>
                <Link href="/durable-objects" className="tabular-nums text-kumo-link hover:underline">
                  {instances.toLocaleString()}
                </Link>
              </div>
              <div className="flex justify-between py-0.5">
                <span className="text-kumo-subtle">Memory</span>
                <span className="tabular-nums">{rss ? bytes(rss) : "—"}</span>
              </div>
            </>
          )}
        </div>
      </div>
    </div>
  );
}

// The bucket (or folder of one) the fleet keeps its data in.
function StorageNode({ app, rt }: { app: App; rt?: RuntimeInfo }) {
  return (
    <div>
      <div className="overflow-hidden rounded-lg bg-kumo-base shadow-xs ring ring-kumo-line">
        <Link href={`/storage?app=${encodeURIComponent(app.name)}`} className="flex h-11 items-center gap-2 border-b border-kumo-line px-3 font-medium hover:bg-kumo-tint">
          <HardDrivesIcon className="shrink-0" />
          Fleet storage
        </Link>
        <div className="px-3 py-2 text-sm">
          {rt ? (
            <>
              <code className="block truncate font-mono text-xs" title={rt.bucket}>{rt.bucket}</code>
              <span className="text-xs text-kumo-subtle">{rt.bucket_scope}</span>
            </>
          ) : (
            <span className="text-kumo-subtle">…</span>
          )}
        </div>
      </div>
    </div>
  );
}

// A store in a workerd app's data volume, named for people.
export function storeLabel(s: RuntimeStore): string {
  switch (s.kind) {
    case "durable_object":
      return `Durable Object ${s.class}`;
    case "d1":
      return "D1 databases";
    case "r2":
      return "R2 objects";
    case "kv":
      return "KV namespaces";
    case "cache":
      return "Cache API";
    default:
      return s.name;
  }
}

// The workerd pool the Worker runs in (in place of a fleet of its own).
function PoolNode({ app, rt }: { app: App; rt?: RuntimeInfo }) {
  const pool = rt?.pool ?? app.pool ?? "default";
  const units = rt?.units ?? [];
  return (
    <div className="overflow-hidden rounded-lg bg-kumo-base shadow-xs ring ring-kumo-line">
      <Link href={`/pools#${encodeURIComponent(pool)}`} className="flex h-11 items-center gap-2 border-b border-kumo-line px-3 font-medium hover:bg-kumo-tint">
        <CpuIcon className="shrink-0" />
        workerd pool
        <Badge variant="neutral">{pool}</Badge>
      </Link>
      <div className="px-3 py-2 text-sm">
        <div className="flex justify-between py-0.5">
          <span className="text-kumo-subtle">Instances</span>
          <span className="tabular-nums">{units.length || "…"}</span>
        </div>
        <div className="flex justify-between py-0.5">
          <span className="text-kumo-subtle">State</span>
          <span>{rt?.status?.state ?? "…"}</span>
        </div>
        <div className="flex justify-between py-0.5">
          <span className="text-kumo-subtle">Durable Objects</span>
          <span className="tabular-nums">{(rt?.durable_objects ?? []).reduce((a, d) => a + d.instances, 0).toLocaleString()}</span>
        </div>
      </div>
    </div>
  );
}

// The workerd process the Worker runs as (in place of a celld fleet).
function WorkerdNode({ app, rt }: { app: App; rt?: RuntimeInfo }) {
  const stores = rt?.state?.stores ?? [];
  const objects = stores.filter((s) => s.kind === "durable_object").reduce((a, s) => a + s.objects, 0);
  const databases = stores.find((s) => s.kind === "d1")?.objects ?? 0;
  return (
    <div className="overflow-hidden rounded-lg bg-kumo-base shadow-xs ring ring-kumo-line">
      <Link href={workerPath(app.name, "runtime")} className="flex h-11 items-center gap-2 border-b border-kumo-line px-3 font-medium hover:bg-kumo-tint">
        <CpuIcon className="shrink-0" />
        workerd
        {rt?.state?.version && <Badge variant="neutral">{rt.state.version}</Badge>}
      </Link>
      <div className="px-3 py-2 text-sm">
        {rt?.state_error && <p className="text-kumo-danger">{rt.state_error}</p>}
        <div className="flex justify-between py-0.5">
          <span className="text-kumo-subtle">Process</span>
          <span>{rt?.status?.state ?? "…"}</span>
        </div>
        <div className="flex justify-between py-0.5">
          <span className="text-kumo-subtle">Durable Objects</span>
          <span className="tabular-nums">{objects.toLocaleString()}</span>
        </div>
        <div className="flex justify-between py-0.5">
          <span className="text-kumo-subtle">D1 databases</span>
          <span className="tabular-nums">{databases.toLocaleString()}</span>
        </div>
        <div className="flex justify-between py-0.5">
          <span className="text-kumo-subtle">Memory</span>
          <span className="tabular-nums">{rt?.memory_bytes ? bytes(rt.memory_bytes) : "—"}</span>
        </div>
      </div>
    </div>
  );
}

// The volume a workerd app keeps its data in, and what's in it.
function VolumeNode({ app, rt }: { app: App; rt?: RuntimeInfo }) {
  const stores = (rt?.state?.stores ?? []).filter((s) => s.kind !== "cache" || s.bytes > 0);
  const total = stores.reduce((a, s) => a + s.bytes, 0);
  return (
    <div className="overflow-hidden rounded-lg bg-kumo-base shadow-xs ring ring-kumo-line">
      <Link href={workerPath(app.name, "runtime")} className="flex h-11 items-center gap-2 border-b border-kumo-line px-3 font-medium hover:bg-kumo-tint">
        <HardDrivesIcon className="shrink-0" />
        Data volume
        {stores.length > 0 && <Badge variant="outline">{bytes(total)}</Badge>}
      </Link>
      <div className="px-3 py-2 text-sm">
        <code className="block truncate font-mono text-xs">{rt?.state?.volume ?? `homeflare-workerd-${app.name}`}</code>
        <span className="text-xs text-kumo-subtle">on this machine</span>
        {stores.map((s) => (
          <div key={s.name} className="flex justify-between gap-2 py-0.5">
            <span className="truncate text-kumo-subtle">{storeLabel(s)}</span>
            <span className="shrink-0 tabular-nums">{bytes(s.bytes)}</span>
          </div>
        ))}
      </div>
    </div>
  );
}
