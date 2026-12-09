import { useState, type ReactNode } from "react";
import { Link } from "wouter";
import { Badge } from "@cloudflare/kumo";
import {
  CaretDownIcon,
  CaretUpIcon,
  ClockIcon,
  CodeIcon,
  CubeIcon,
  DatabaseIcon,
  FilmStripIcon,
  GlobeHemisphereWestIcon,
  HouseIcon,
  KeyIcon,
  LockKeyIcon,
  PackageIcon,
  StackIcon,
  TagIcon,
} from "@phosphor-icons/react";
import type { App } from "../api";
import { ago, short, workerPath } from "../lib";

export const bindingKinds: Record<string, { label: string; icon: React.ElementType; href?: (target: string) => string }> = {
  d1: { label: "D1 database", icon: DatabaseIcon, href: () => "/d1" },
  r2_bucket: { label: "R2 bucket", icon: PackageIcon, href: (t) => `/r2/${t}` },
  kv_namespace: { label: "KV namespace", icon: KeyIcon },
  durable_object_namespace: { label: "Durable Object", icon: CubeIcon, href: () => "/durable-objects" },
  queue: { label: "Queue", icon: StackIcon, href: (t) => `/queues/${encodeURIComponent(t)}` },
  media: { label: "Media Transformations", icon: FilmStripIcon, href: () => "/media" },
  workflow: { label: "Workflow", icon: StackIcon },
  assets: { label: "Static assets", icon: PackageIcon },
  version_metadata: { label: "Version metadata", icon: TagIcon },
};

// Where the connector lines meet a node: the middle of its header row.
const HEADER_Y = "top-[1.375rem]";

/**
 * A Worker at a glance, as Cloudflare's Overview draws it: what reaches it
 * (domains, cron triggers, queues) on the left, the Worker in the middle,
 * what it reaches (its bindings) on the right, joined by lines. On a phone
 * the three columns stack, joined by short downward lines.
 */
export function WorkerDiagram({ app }: { app: App }) {
  const domains = [
    ...(app.default_domain ? [{ key: "default", name: app.url.replace(/^https:\/\//, ""), public: false }] : []),
    ...app.domains.map((d) => ({ key: d.id, name: d.name, public: d.exposure === "public" })),
  ];
  const inputs: { key: string; node: ReactNode }[] = [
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
  ];

  // Bindings grouped by kind, in the order Cloudflare lists them.
  const groups = new Map<string, App["bindings"]>();
  for (const b of app.bindings) groups.set(b.type, [...(groups.get(b.type) ?? []), b]);

  return (
    <div className="rounded-lg bg-kumo-tint/40 p-4 ring ring-kumo-line md:p-6">
      <div className="grid items-start gap-y-0 lg:grid-cols-[minmax(0,1fr)_2.5rem_minmax(0,1fr)_2.5rem_minmax(0,1fr)]">
        {/* What reaches the Worker, each joined to one rail. */}
        <div className="flex flex-col gap-3">
          {inputs.map((n, i) => (
            <div key={n.key} className="relative">
              {n.node}
              <span aria-hidden className={`absolute left-full hidden w-5 border-t border-kumo-line lg:block ${HEADER_Y}`} />
              {i < inputs.length - 1 && (
                <span aria-hidden className={`absolute left-[calc(100%+1.25rem)] hidden h-[calc(100%+0.75rem)] border-l border-kumo-line lg:block ${HEADER_Y}`} />
              )}
            </div>
          ))}
        </div>
        <Arrow />
        <WorkerNode app={app} />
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
                        <Link href={kind.href(b.target)} className="truncate text-kumo-link hover:underline">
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
    </div>
  );
}

// A line with an arrowhead: across between columns, down between stacked ones.
function Arrow() {
  return (
    <div aria-hidden className="relative h-6 lg:h-auto lg:self-stretch">
      <span className="absolute left-1/2 top-0 h-full border-l border-kumo-line lg:hidden" />
      <span className="absolute bottom-0 left-1/2 -translate-x-1/2 translate-y-1/2 text-[0.6rem] leading-none text-kumo-subtle lg:hidden">▼</span>
      <span className={`absolute inset-x-0 hidden border-t border-kumo-line lg:block ${HEADER_Y}`} />
      <span className={`absolute right-0 hidden -translate-y-1/2 text-[0.6rem] leading-none text-kumo-subtle lg:block ${HEADER_Y}`}>▶</span>
    </div>
  );
}

// A diagram box: a header with a count, opening to list its items. Empty
// ones stay shut; long ones start shut.
function Node(props: { title: string; count: number; href?: string; children: ReactNode }) {
  const [open, setOpen] = useState(props.count > 0 && props.count <= 8);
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

function Item(props: { icon: React.ElementType; label?: string; children: ReactNode }) {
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
    <div className="overflow-hidden rounded-lg bg-kumo-base shadow-sm ring ring-kumo-line">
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
