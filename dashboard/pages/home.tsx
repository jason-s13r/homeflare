import { TierUsage } from "../components/tier-usage";
import { useMemo, useState } from "react";
import { Link, useLocation } from "wouter";
import { Badge, Banner, Button, LayerCard, Select } from "@cloudflare/kumo";
import {
  ArrowClockwiseIcon,
  ArrowDownRightIcon,
  ArrowUpRightIcon,
  CaretRightIcon,
  ClockCounterClockwiseIcon,
  CodeIcon,
  GlobeIcon,
  MagnifyingGlassIcon,
  PlugsConnectedIcon,
  WarningIcon,
} from "@phosphor-icons/react";
import { api, type App, type Metrics, type Overview, type Process } from "../api";
import { ago, podPath, useLoad, workerPath } from "../lib";
import { groupProcesses, isUp } from "../components/process-groups";
import { GroupIcon } from "../components/group-icon";
import { formatBytes, formatCPU } from "../components/process-views";
import {
  change,
  formatMs,
  seriesColors,
  Sparkline,
} from "../components/charts";
import { useRecents } from "../components/recents";
import { SystemTree } from "../components/system-tree";
import { RuntimeBadge } from "../components/runtime-badge";
import { ranges } from "./worker-metrics";
import { BuildStatusBadge } from "./worker-builds";

// Places the search box can jump to.
const pages: { title: string; section: string; path: string }[] = [
  { title: "Workers", section: "Compute", path: "/workers" },
  { title: "Create a Worker", section: "Compute", path: "/workers/new" },
  { title: "Builds", section: "Compute", path: "/builds" },
  { title: "Durable Objects", section: "Compute", path: "/durable-objects" },
  { title: "Logs", section: "Observability", path: "/logs" },
  { title: "Analytics", section: "Observability", path: "/analytics" },
  { title: "Pods", section: "This machine", path: "/pods" },
  { title: "Processes", section: "This machine", path: "/processes" },
  { title: "Homeflare system", section: "This machine", path: "/system" },
  { title: "Disk usage", section: "This machine", path: "/disk" },
  { title: "KV namespaces", section: "Storage", path: "/kv" },
  { title: "Workflows", section: "Compute", path: "/workflows" },
  { title: "Bindings", section: "Compute", path: "/bindings" },
  { title: "Domains", section: "Networking", path: "/domains" },
  { title: "DNS", section: "Networking", path: "/dns" },
  { title: "Services", section: "Networking", path: "/services" },
  { title: "Routes", section: "Networking", path: "/routes" },
  { title: "D1 SQL databases", section: "Storage", path: "/d1" },
  { title: "R2 object storage", section: "Storage", path: "/r2" },
  { title: "S3 storage", section: "Storage", path: "/s3" },
  { title: "Fleet storage", section: "Storage", path: "/storage" },
  { title: "Git accounts", section: "Manage account", path: "/git-accounts" },
  { title: "API Tokens", section: "Manage account", path: "/tokens" },
];

export function HomePage() {
  const apps = useLoad(api.apps);
  const services = useLoad(api.services);
  const [range, setRange] = useState("24h");
  const overview = useLoad(() => api.overview(range), [range]);
  const recents = useRecents();
  const procs = useLoad(api.processes);
  const machine = useMemo(() => {
    const d = procs.data;
    if (!d) return undefined;
    const { groups } = groupProcesses(d.processes, d.quadlets);
    // Trouble: a Worker's runtime or a service's process that isn't
    // running, or anything failed or restarting. Containers that ran to
    // completion (exited one-off jobs) aren't trouble.
    const failing = (p: Process) => p.state === "failed" || p.state === "restarting" || p.state === "dead";
    const trouble: { key: string; href: string; label: string; why: string }[] = [];
    for (const p of d.processes) {
      if (p.worker && !isUp(p)) trouble.push({ key: p.key, href: workerPath(p.worker, "runtime"), label: `Worker ${p.worker}`, why: `runtime ${p.state}` });
      else if (p.services.length && !isUp(p)) trouble.push({ key: p.key, href: `/processes/${p.kind}/${encodeURIComponent(p.name)}`, label: p.services[0], why: `${p.name} ${p.state}` });
      else if (failing(p)) trouble.push({ key: p.key, href: `/processes/${p.kind}/${encodeURIComponent(p.name)}`, label: p.name, why: p.state });
    }
    const sorted = groups
      .filter((g) => g.members.length > 0)
      .map((g) => ({ g, up: g.members.filter(isUp).length }))
      .sort((a, b) => (a.up === a.g.members.length ? 1 : 0) - (b.up === b.g.members.length ? 1 : 0) || a.g.name.localeCompare(b.g.name));
    const running = d.processes.filter((p) => p.kind === "container" && isUp(p)).length;
    const containers = d.processes.filter((p) => p.kind === "container").length;
    const busiest = [...d.processes].filter((p) => p.sample && p.sample.cpu >= 0).sort((a, b) => b.sample!.cpu - a.sample!.cpu)[0];
    return { groups: sorted, trouble, running, containers, busiest, host: d.host };
  }, [procs.data]);

  const workers = useMemo(
    () =>
      (apps.data ?? [])
        .filter((a) => (a.current || a.git) && !a.archived)
        .sort((a, b) =>
          (b.current?.created_on ?? "").localeCompare(
            a.current?.created_on ?? "",
          ),
        ),
    [apps.data],
  );
  const hostnames = useMemo(() => {
    const list: {
      name: string;
      kind: "worker" | "service";
      target: string;
      href: string;
    }[] = [];
    for (const s of services.data?.services ?? [])
      list.push({
        name: s.name,
        kind: "service",
        target: s.upstream,
        href: "/services",
      });
    return list;
  }, [services.data]);

  return (
    <div className="mx-auto max-w-6xl">
      <h1 className="mt-4 text-center text-2xl font-semibold md:mt-10 md:text-3xl">
        What are we building today?
      </h1>
      <Search workers={workers} hostnames={hostnames} />

      {machine && machine.trouble.length > 0 && (
        <LayerCard className="mt-8 p-0">
          <div className="flex items-center gap-2 border-b border-kumo-line px-4 py-2 text-sm font-medium text-kumo-danger">
            <WarningIcon /> Needs attention
          </div>
          <div className="divide-y divide-kumo-line">
            {machine.trouble.slice(0, 6).map((t) => (
              <Link key={t.key} href={t.href} className="flex items-center gap-3 px-4 py-2 text-sm hover:bg-kumo-tint">
                <span className="size-2 shrink-0 rounded-full bg-kumo-danger" />
                <span className="truncate font-medium">{t.label}</span>
                <span className="ml-auto shrink-0 text-xs text-kumo-subtle">{t.why}</span>
              </Link>
            ))}
          </div>
        </LayerCard>
      )}

      <div className="mt-8 grid gap-6 md:grid-cols-2 lg:grid-cols-4">
        <Column title="Workers" count={workers.length} href="/workers">
          {workers.slice(0, 5).map((a) => (
            <Row
              key={a.name}
              href={`/workers/${a.name}`}
              icon={<CodeIcon />}
              label={a.name}
              sub={a.runtime_name === "pool" ? `pool ${a.pool ?? "default"}` : "celld"}
              right={<RuntimeBadge runtime={a.runtime} app={a} />}
            />
          ))}
          {apps.data && workers.length === 0 && (
            <Placeholder href="/workers/new" text="Create your first Worker" />
          )}
        </Column>
        <Column title="Services" count={hostnames.length} href="/services">
          {hostnames.slice(0, 5).map((h) => (
            <Row
              key={h.name}
              href={h.href}
              icon={<PlugsConnectedIcon />}
              label={h.name}
              sub={h.target}
            />
          ))}
          {services.data && hostnames.length === 0 && (
            <Placeholder
              href="/services"
              text="Give an app on your network a hostname"
            />
          )}
        </Column>
        <Column title="Pods" count={machine?.groups.length} href="/pods">
          {machine?.groups.slice(0, 5).map(({ g, up }) => (
            <Row
              key={`${g.kind}:${g.name}`}
              href={g.name === "homeflare" ? "/system" : podPath(g.name)}
              icon={<GroupIcon g={g} />}
              label={g.name === "homeflare" ? "Homeflare" : g.name}
              right={
                <Badge variant={up === g.members.length ? "green" : up ? "orange" : "red"}>
                  {up}/{g.members.length}
                </Badge>
              }
            />
          ))}
          {machine && machine.groups.length === 0 && <Placeholder href="/processes" text="See what runs on this machine" />}
        </Column>
        <Column title="Recents">
          {recents.slice(0, 5).map((r) => (
            <Row
              key={r.path}
              href={r.path}
              icon={<ClockCounterClockwiseIcon />}
              label={
                <>
                  <span className="text-kumo-subtle">{r.section} / </span>
                  {r.title}
                </>
              }
            />
          ))}
          {recents.length === 0 && (
            <p className="py-3 text-sm text-kumo-subtle">
              Pages you open show up here.
            </p>
          )}
        </Column>
      </div>

      {procs.data && (
        <>
          <h2 className="mt-10 mb-3 text-lg font-semibold">Homeflare</h2>
          <SystemTree procs={procs.data} />
        </>
      )}
      <div className="mt-10 flex items-center justify-between gap-3">
        <h2 className="text-lg font-semibold">Analytics</h2>
        <div className="flex items-center gap-2">
          <Select
            aria-label="Time range"
            className="w-40"
            items={ranges}
            value={range}
            onValueChange={(v) => setRange(String(v))}
          />
          <Button
            variant="ghost"
            shape="square"
            aria-label="Refresh"
            icon={ArrowClockwiseIcon}
            onClick={overview.reload}
          />
        </div>
      </div>
      {overview.error && (
        <Banner variant="error">{overview.error.message}</Banner>
      )}
      {overview.data && <Analytics o={overview.data} />}
      <div className="mt-6">
        <TierUsage all title="Workers Free usage, all of Homeflare" />
      </div>
      {machine && <Machine m={machine} />}
      {overview.data && <Activity o={overview.data} />}
    </div>
  );
}

function Search({
  workers,
  hostnames,
}: {
  workers: App[];
  hostnames: { name: string; href: string }[];
}) {
  const [q, setQ] = useState("");
  const [, navigate] = useLocation();
  const needle = q.trim().toLowerCase();
  const results = needle
    ? [
        ...workers
          .filter((a) => a.name.includes(needle))
          .map((a) => ({
            title: a.name,
            section: "Worker",
            path: `/workers/${a.name}`,
          })),
        ...hostnames
          .filter((h) => h.name.includes(needle))
          .map((h) => ({ title: h.name, section: "Service", path: h.href })),
        ...pages
          .filter((p) => p.title.toLowerCase().includes(needle))
          .map((p) => ({ ...p })),
      ].slice(0, 8)
    : [];
  return (
    <div className="relative mx-auto mt-6 max-w-3xl">
      <form
        onSubmit={(e) => {
          e.preventDefault();
          if (results[0]) navigate(results[0].path);
        }}
        className="flex items-center gap-2 rounded-xl border border-kumo-line bg-kumo-base px-4 shadow-sm focus-within:ring-2 focus-within:ring-kumo-brand"
      >
        <MagnifyingGlassIcon className="text-kumo-subtle" />
        <input
          aria-label="Search"
          className="w-full bg-transparent py-3 outline-none"
          placeholder="Search Workers, services and pages"
          value={q}
          onChange={(e) => setQ(e.target.value)}
        />
      </form>
      {results.length > 0 && (
        <ul className="absolute z-10 mt-1 w-full overflow-hidden rounded-xl border border-kumo-line bg-kumo-base shadow-lg">
          {results.map((r) => (
            <li key={r.section + r.path + r.title}>
              <Link
                href={r.path}
                className="flex items-center justify-between px-4 py-2.5 text-sm hover:bg-kumo-tint"
              >
                <span className="font-medium">{r.title}</span>
                <span className="text-xs text-kumo-subtle">{r.section}</span>
              </Link>
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}

function Column({
  title,
  count,
  href,
  children,
}: {
  title: string;
  count?: number;
  href?: string;
  children: React.ReactNode;
}) {
  return (
    <div>
      <div className="flex items-center gap-2 border-b border-kumo-line pb-2 text-sm text-kumo-subtle">
        {href ? (
          <Link
            href={href}
            className="flex items-center gap-2 hover:text-kumo-default"
          >
            {title}
            {count !== undefined && <Badge variant="secondary">{count}</Badge>}
            <CaretRightIcon />
          </Link>
        ) : (
          title
        )}
      </div>
      <div className="divide-y divide-kumo-line">{children}</div>
    </div>
  );
}

function Row({
  href,
  icon,
  label,
  sub,
  right,
}: {
  href: string;
  icon: React.ReactNode;
  label: React.ReactNode;
  sub?: string;
  right?: React.ReactNode;
}) {
  return (
    <Link
      href={href}
      className="flex items-center gap-3 py-3 hover:bg-kumo-tint"
    >
      <span className="text-kumo-subtle">{icon}</span>
      <span className="min-w-0 flex-1">
        <span className="block truncate font-medium">{label}</span>
        {sub && (
          <span className="block truncate font-mono text-xs text-kumo-subtle">
            {sub}
          </span>
        )}
      </span>
      {right}
      <CaretRightIcon className="text-kumo-subtle" />
    </Link>
  );
}

function Placeholder({ href, text }: { href: string; text: string }) {
  return (
    <Link
      href={href}
      className="block py-3 text-sm text-kumo-link hover:underline"
    >
      {text}
    </Link>
  );
}

function Delta({
  now,
  before,
  goodWhenUp = true,
}: {
  now: number;
  before: number;
  goodWhenUp?: boolean;
}) {
  const d = change(now, before);
  if (!d) return null;
  const good = d.up === goodWhenUp;
  return (
    <span
      className={`inline-flex items-center text-sm tabular-nums ${good ? "text-kumo-success" : "text-kumo-danger"}`}
    >
      {d.up ? <ArrowUpRightIcon /> : <ArrowDownRightIcon />}
      {d.text}
    </span>
  );
}

function Tile({
  title,
  value,
  delta,
  children,
  className = "",
}: {
  title: string;
  value: string;
  delta?: React.ReactNode;
  children?: React.ReactNode;
  className?: string;
}) {
  return (
    <LayerCard className={`p-4 ${className}`}>
      <div className="text-sm text-kumo-subtle">{title}</div>
      <div className="mt-1 flex items-baseline gap-2">
        <span className="text-2xl font-semibold tabular-nums">{value}</span>
        {delta}
      </div>
      {children && <div className="mt-3">{children}</div>}
    </LayerCard>
  );
}

function compact(n: number) {
  return n >= 10000 ? `${(n / 1000).toFixed(1)}k` : n.toLocaleString();
}

function Analytics({ o }: { o: Overview }) {
  const m = o.metrics;
  const series = (k: keyof Metrics["buckets"][number]) =>
    (m?.buckets ?? []).map((b) => [b.t, b[k] as number] as [number, number]);
  const errorRate = (x: {
    errors: number;
    requests: number;
    scheduled: number;
  }) =>
    x.requests + x.scheduled
      ? (x.errors / (x.requests + x.scheduled)) * 100
      : 0;
  const w = o.workers;
  return (
    <div className="mt-3 grid gap-3 md:grid-cols-2 lg:grid-cols-4">
      <Tile
        className="md:col-span-2"
        title="Requests"
        value={compact(m?.totals.requests ?? 0)}
        delta={
          m && <Delta now={m.totals.requests} before={m.previous.requests} />
        }
      >
        <Sparkline
          data={series("requests")}
          color={seriesColors.p50}
          height={140}
          label="Requests over time, all Workers"
        />
      </Tile>
      <Tile title="Workers" value={String(w.total)}>
        <dl className="grid grid-cols-2 gap-y-1 text-sm">
          <dt className="text-kumo-subtle">Running</dt>
          <dd className="text-right tabular-nums">{w.running}</dd>
          {w.starting > 0 && (
            <>
              <dt className="text-kumo-subtle">Starting</dt>
              <dd className="text-right tabular-nums">{w.starting}</dd>
            </>
          )}
          <dt className={w.failed ? "text-kumo-danger" : "text-kumo-subtle"}>
            Failed
          </dt>
          <dd
            className={`text-right tabular-nums ${w.failed ? "text-kumo-danger" : ""}`}
          >
            {w.failed}
          </dd>
          <dt className="text-kumo-subtle">Stopped</dt>
          <dd className="text-right tabular-nums">{w.stopped}</dd>
          <dt className="text-kumo-subtle">Archived</dt>
          <dd className="text-right tabular-nums">{w.archived}</dd>
          {w.unknown > 0 && (
            <>
              <dt className="text-kumo-subtle">Unknown</dt>
              <dd className="text-right tabular-nums">{w.unknown}</dd>
            </>
          )}
        </dl>
      </Tile>
      <Tile title="Platform" value={`${o.counts.domains + o.counts.services}`}>
        <dl className="grid grid-cols-2 gap-y-1 text-sm">
          <dt className="text-kumo-subtle">Custom domains</dt>
          <dd className="text-right tabular-nums">{o.counts.domains}</dd>
          <dt className="text-kumo-subtle">Services</dt>
          <dd className="text-right tabular-nums">{o.counts.services}</dd>
          <dt className="text-kumo-subtle">Routes</dt>
          <dd className="text-right tabular-nums">{o.counts.rules}</dd>
          <dt className="text-kumo-subtle">D1 / R2 / KV</dt>
          <dd className="text-right tabular-nums">
            {o.counts.d1} / {o.counts.r2} / {o.counts.kv}
          </dd>
        </dl>
      </Tile>
      <Tile
        title="Error rate"
        value={`${errorRate(m?.totals ?? { errors: 0, requests: 0, scheduled: 0 }).toFixed(1)}%`}
        delta={
          m && (
            <Delta
              now={errorRate(m.totals)}
              before={errorRate(m.previous)}
              goodWhenUp={false}
            />
          )
        }
      >
        <Sparkline
          data={series("errors")}
          color={seriesColors.errors}
          bars
          label="Exceptions over time"
        />
      </Tile>
      <Tile
        title="Duration p99"
        value={formatMs(m?.totals.p99_ms ?? 0)}
        delta={
          m && (
            <Delta
              now={m.totals.p99_ms}
              before={m.previous.p99_ms}
              goodWhenUp={false}
            />
          )
        }
      >
        <Sparkline
          data={series("p99_ms")}
          color={seriesColors.p99}
          format={formatMs}
          label="99th percentile request duration"
        />
      </Tile>
      <Tile
        title="Cron runs and alarms"
        value={compact(m?.totals.scheduled ?? 0)}
        delta={
          m && <Delta now={m.totals.scheduled} before={m.previous.scheduled} />
        }
      >
        <Sparkline
          data={series("scheduled")}
          color={seriesColors.scheduled}
          bars
          label="Cron runs and alarms over time"
        />
      </Tile>
      <Tile
        title="Build minutes"
        value={o.builds.minutes.toFixed(1)}
        delta={
          <Delta
            now={o.builds.minutes}
            before={o.builds.previous_minutes}
            goodWhenUp={false}
          />
        }
      >
        <p className="text-sm text-kumo-subtle">
          {o.builds.count} build{o.builds.count === 1 ? "" : "s"}
          {o.builds.failed > 0 && (
            <span className="text-kumo-danger">, {o.builds.failed} failed</span>
          )}
        </p>
      </Tile>
    </div>
  );
}

function Activity({ o }: { o: Overview }) {
  const top = Object.entries(o.metrics?.apps ?? {})
    .sort((a, b) => b[1].requests - a[1].requests)
    .slice(0, 6);
  return (
    <div className="mt-6 grid gap-3 lg:grid-cols-3">
      <LayerCard className="p-0">
        <LayerCard.Secondary className="flex items-center justify-between">
          <span className="font-medium">Busiest Workers</span>
          <Link
            href="/analytics"
            className="text-sm text-kumo-link hover:underline"
          >
            Analytics
          </Link>
        </LayerCard.Secondary>
        <LayerCard.Primary className="p-0">
          {top.length === 0 && (
            <p className="p-4 text-sm text-kumo-subtle">
              No requests in this range.
            </p>
          )}
          <ul className="divide-y divide-kumo-line">
            {top.map(([app, t]) => (
              <li key={app}>
                <Link
                  href={workerPath(app, "metrics")}
                  className="flex items-center justify-between gap-3 px-4 py-2.5 text-sm hover:bg-kumo-tint"
                >
                  <span className="truncate font-medium">{app}</span>
                  <span className="whitespace-nowrap tabular-nums text-kumo-subtle">
                    {t.requests.toLocaleString()} req
                    {t.errors > 0 && (
                      <span className="text-kumo-danger">
                        {" "}
                        · {t.errors} err
                      </span>
                    )}
                  </span>
                </Link>
              </li>
            ))}
          </ul>
        </LayerCard.Primary>
      </LayerCard>
      <LayerCard className="p-0">
        <LayerCard.Secondary className="font-medium">
          Recent deployments
        </LayerCard.Secondary>
        <LayerCard.Primary className="p-0">
          {o.recent_deployments.length === 0 && (
            <p className="p-4 text-sm text-kumo-subtle">
              Nothing deployed yet.
            </p>
          )}
          <ul className="divide-y divide-kumo-line">
            {o.recent_deployments.map((d) => (
              <li key={d.app + d.id}>
                <Link
                  href={workerPath(d.app, "deployments")}
                  className="flex items-center justify-between gap-3 px-4 py-2.5 text-sm hover:bg-kumo-tint"
                >
                  <span className="min-w-0">
                    <span className="block truncate font-medium">{d.app}</span>
                    <span className="block truncate text-xs text-kumo-subtle">
                      {d.git
                        ? `${d.git.commit.slice(0, 7)} ${d.git.message ?? ""}`
                        : (d.source ?? "upload")}
                    </span>
                  </span>
                  <span className="whitespace-nowrap text-xs text-kumo-subtle">
                    {ago(d.created_on)}
                  </span>
                </Link>
              </li>
            ))}
          </ul>
        </LayerCard.Primary>
      </LayerCard>
      <LayerCard className="p-0">
        <LayerCard.Secondary className="flex items-center justify-between">
          <span className="font-medium">Recent builds</span>
          <Link
            href="/builds"
            className="text-sm text-kumo-link hover:underline"
          >
            All builds
          </Link>
        </LayerCard.Secondary>
        <LayerCard.Primary className="p-0">
          {o.recent_builds.length === 0 && (
            <p className="p-4 text-sm text-kumo-subtle">
              No git builds yet. <GlobeIcon className="inline" /> Connect a
              repository from a Worker's Deployments tab.
            </p>
          )}
          <ul className="divide-y divide-kumo-line">
            {o.recent_builds.map((b) => (
              <li key={b.id}>
                <Link
                  href={workerPath(b.app, "deployments")}
                  className="flex items-center justify-between gap-3 px-4 py-2.5 text-sm hover:bg-kumo-tint"
                >
                  <span className="min-w-0">
                    <span className="block truncate font-medium">{b.app}</span>
                    <span className="block truncate text-xs text-kumo-subtle">
                      {b.commit ? b.commit.slice(0, 7) : b.branch} {b.message}
                    </span>
                  </span>
                  <BuildStatusBadge status={b.status} />
                </Link>
              </li>
            ))}
          </ul>
        </LayerCard.Primary>
      </LayerCard>
    </div>
  );
}

// This machine: what Workers' numbers leave out.
function Machine({
  m,
}: {
  m: {
    running: number;
    containers: number;
    busiest?: Process;
    host: { info?: { cpus: number; mem_total: number; mem_free: number; mem_available?: number; uptime: string }; sample?: { cpu: number; mem: number } };
  };
}) {
  const info = m.host.info;
  const du = useLoad(() => api.diskUsage(false));
  const disk = du.data?.snapshot?.disk;
  const cpu = m.host.sample && m.host.sample.cpu >= 0 && info ? m.host.sample.cpu / info.cpus : undefined;
  // In use: not what's free, but what can't be had back (the kernel's
  // file cache is given up on demand).
  const used = info ? info.mem_total - (info.mem_available || info.mem_free) : undefined;
  return (
    <>
      <div className="mt-8 flex items-center justify-between">
        <h2 className="text-lg font-semibold">This machine</h2>
        <Link href="/processes" className="text-sm text-kumo-link hover:underline">
          Processes
        </Link>
      </div>
      <div className="mt-3 grid grid-cols-2 gap-3 lg:grid-cols-5">
        <Stat label={info ? `CPU (${info.cpus} cores)` : "CPU"} value={cpu === undefined ? "—" : formatCPU(cpu)} />
        <Stat
          label="Memory"
          value={used === undefined ? "—" : formatBytes(used)}
          sub={info ? `of ${formatBytes(info.mem_total)}` : undefined}
        />
        <Stat
          label="Disk"
          value={disk ? `${Math.round((disk.used / disk.total) * 100)}% used` : "—"}
          sub={disk ? `${formatBytes(disk.free)} free` : undefined}
          href="/disk"
        />
        <Stat label="Containers running" value={`${m.running}`} sub={`of ${m.containers}`} />
        <Stat
          label="Busiest (of one core)"
          value={m.busiest ? formatCPU(m.busiest.sample!.cpu) : "—"}
          sub={m.busiest?.name}
          href={m.busiest ? `/processes/${m.busiest.kind}/${encodeURIComponent(m.busiest.name)}` : undefined}
        />
      </div>
    </>
  );
}

function Stat({ label, value, sub, href }: { label: string; value: string; sub?: string; href?: string }) {
  const body = (
    <>
      <div className="text-xs text-kumo-subtle">{label}</div>
      <div className="mt-1 text-xl font-semibold tabular-nums">{value}</div>
      {sub && <div className="truncate text-xs text-kumo-subtle">{sub}</div>}
    </>
  );
  const cls = "block rounded-lg bg-kumo-base p-3 ring ring-kumo-line";
  return href ? (
    <Link href={href} className={`${cls} hover:bg-kumo-tint`}>
      {body}
    </Link>
  ) : (
    <div className={cls}>{body}</div>
  );
}
