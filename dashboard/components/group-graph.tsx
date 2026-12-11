import { useLayoutEffect, useRef, useState, type CSSProperties, type ReactNode } from "react";
import { Link } from "wouter";
import {
  CirclesThreeIcon,
  CloudIcon,
  CodeIcon,
  FolderIcon,
  GearSixIcon,
  GlobeHemisphereWestIcon,
  HardDriveIcon,
  HardDrivesIcon,
  HouseIcon,
  NetworkIcon,
  PlugIcon,
  ShippingContainerIcon,
  TextTIcon,
} from "@phosphor-icons/react";
import { api, type Pool, type Process, type ServiceHost } from "../api";
import { useLoad } from "../lib";
import { Canvas } from "./canvas";
import { isUp, shownNetworks, type ProcessGroup } from "./process-groups";

type ContainerInfo = NonNullable<Awaited<ReturnType<typeof api.processInspect>>["container"]>;
type Mount = ContainerInfo["mounts"][number];

// Names every image sets: not worth listing or calling shared.
const baseEnv = new Set(["PATH", "HOME", "HOSTNAME", "TERM", "container", "LANG", "LC_ALL"]);
const mountSource = (m: Mount) => (m.type === "volume" ? `volume ${m.name}` : m.source);
// Homeflare's own wiring, which Caddy's config holds but the API doesn't:
// the platform listens on 8787 in the pod, each Worker's runtime on 8080.
const PLATFORM_PORT = "8787/tcp";
const RUNTIME_PORT = "8080/tcp";

type Edge = { from: string; to: string; label?: string; title?: string; faint?: boolean };

const portOf = (upstream: string) => /:(\d+)$/.exec(upstream.replace(/^\w+:\/\//, "").replace(/\/.*$/, ""))?.[1];

/**
 * A pod (or containers sharing a network) as a graph. Traffic flows left to
 * right: from Cloudflare and the host's published ports, through the edge
 * (cloudflared, Caddy), to each container, with links labelled by port.
 * Each container's storage and environment hang off it as their own nodes;
 * storage that several containers mount is a node of its own on the far
 * right, linked to each mount of it.
 */
// A pool instance's container: homeflare-pool-<pool>-<n>.
const poolOf = (m: Process) => (m.homeflare ? /^homeflare-pool-(.+)-\d+$/.exec(m.name)?.[1] : undefined);
const isRuntime = (m: Process) => !!m.worker && m.name.startsWith("homeflare-runtime-");

// What a row of the diagram holds: a container, or (at a glance) a pool's
// instances or the celld runtimes, each drawn as one box.
type RowItem =
  | { kind: "member"; id: string; m: Process }
  | { kind: "pool"; id: string; name: string; members: Process[]; pool?: Pool }
  | { kind: "runtimes"; id: string; members: Process[] }
  | { kind: "support"; id: string; members: Process[] };

export function GroupDiagram({ group }: { group: ProcessGroup }) {
  // At a glance: one box per pool and one for the celld runtimes, no
  // storage or environment. Details: every container and what it mounts.
  const [details, setDetails] = useState(false);
  const pools = useLoad(api.pools);
  const containers = group.members.filter((m) => m.kind === "container");
  const key = containers.map((c) => c.name).join(",");
  const info = useLoad(
    () => Promise.all(containers.map((c) => api.processInspect("container", c.name).then((d) => d.container).catch(() => undefined))),
    [key],
  );
  const svcs = useLoad(api.services);
  if (!info.data || !svcs.data) return <div className="h-64 animate-pulse rounded-lg bg-kumo-tint/40" />;

  const byName = new Map(info.data.filter(Boolean).map((c) => [c!.name, c!]));
  const services = svcs.data.services;
  const members = group.members.filter((m) => !m.name.endsWith("-infra"));
  const tunnel = members.find((m) => /cloudflared/.test(m.name + (m.image ?? "")));
  const proxy = members.find((m) => /caddy/.test(m.name + (m.image ?? "")));
  const front = [tunnel, proxy].filter(Boolean) as Process[];
  const rank = (m: Process) => (m.homeflare && m.name.endsWith("-platform") ? 0 : m.worker ? 1 : 2);
  const back = members.filter((m) => !front.includes(m)).sort((a, b) => rank(a) - rank(b) || a.name.localeCompare(b.name));
  const items: RowItem[] = [];
  if (details) for (const m of back) items.push({ kind: "member", id: `n:${m.name}`, m });
  else {
    const runtimes = back.filter(isRuntime);
    for (const m of back) {
      const pool = poolOf(m);
      if (pool) {
        const it = items.find((x) => x.kind === "pool" && x.name === pool);
        if (it?.kind === "pool") it.members.push(m);
        else items.push({ kind: "pool", id: `pool:${pool}`, name: pool, members: [m], pool: pools.data?.find((p) => p.name === pool) });
      } else if (isRuntime(m)) {
        if (m === runtimes[0]) items.push({ kind: "runtimes", id: "runtimes", members: runtimes });
      } else items.push({ kind: "member", id: `n:${m.name}`, m });
    }
    // What nothing routes to (DNS, storage, the registry, ...) as one box.
    const routedTo = (m: Process) =>
      !!m.worker || (m.homeflare && m.name.endsWith("-platform")) || services.some((x) => m.services.includes(x.name));
    const support = items.flatMap((x) => (x.kind === "member" && !routedTo(x.m) ? [x.m] : []));
    if (support.length > 1) {
      for (const m of support) items.splice(items.findIndex((x) => x.kind === "member" && x.m === m), 1);
      items.push({ kind: "support", id: "support", members: support });
    }
  }

  // Storage by source: shared when more than one member mounts it.
  const users = new Map<string, Set<string>>();
  const envUsers = new Map<string, number>();
  for (const c of byName.values()) {
    for (const m of c.mounts) users.set(mountSource(m), (users.get(mountSource(m)) ?? new Set()).add(c.name));
    for (const n of new Set(c.env)) if (!baseEnv.has(n)) envUsers.set(n, (envUsers.get(n) ?? 0) + 1);
  }
  const shared = (m: Mount) => (users.get(mountSource(m))?.size ?? 0) > 1;
  const sharedEnv = (n: string) => (envUsers.get(n) ?? 0) > 1;

  const edges: Edge[] = [];
  const add = (e: Edge) => {
    const same = edges.find((x) => x.from === e.from && x.to === e.to);
    if (!same) edges.push(e);
    else if (e.label && !same.label?.split(", ").includes(e.label)) same.label = same.label ? `${same.label}, ${e.label}` : e.label;
  };

  // Cloudflare's tunnel into cloudflared, and on to Caddy.
  const publicHosts = services.filter((s) => s.exposure === "public");
  if (tunnel) {
    add({ from: "cloudflare", to: `n:${tunnel.name}`, label: "tunnel" });
    if (proxy) add({ from: `n:${tunnel.name}`, to: `n:${proxy.name}`, label: "ingress" });
  }
  // Published ports, from the host to whoever publishes them.
  const ports: { id: string; host: string; to: string; member: string }[] = [];
  for (const m of members) {
    const c = byName.get(m.name);
    for (const p of c?.ports ?? []) {
      const host = `${p.host_ip && p.host_ip !== "0.0.0.0" ? p.host_ip : ""}:${p.host_port}/${p.container_port.split("/")[1] ?? "tcp"}`;
      const id = `port:${host}:${p.container_port}`;
      if (ports.some((x) => x.id === id)) continue;
      ports.push({ id, host, to: p.container_port, member: m.name });
      add({ from: id, to: `n:${m.name}`, label: p.container_port });
    }
  }
  // Caddy to what it proxies: the platform, Worker runtimes, services.
  const outside: ServiceHost[] = [];
  if (proxy) {
    for (const it of items) {
      if (it.kind === "support") continue;
      if (it.kind !== "member") {
        add({ from: `n:${proxy.name}`, to: it.id, label: `:${RUNTIME_PORT}` });
        continue;
      }
      const m = it.m;
      const routed = services.filter((s) => m.services.includes(s.name));
      for (const s of routed) {
        const port = portOf(s.upstream);
        add({ from: `n:${proxy.name}`, to: `n:${m.name}`, label: port ? `:${port}/tcp` : undefined, title: s.name });
      }
      if (m.worker) add({ from: `n:${proxy.name}`, to: `n:${m.name}`, label: `:${RUNTIME_PORT}` });
      else if (m.homeflare && m.name.endsWith("-platform")) add({ from: `n:${proxy.name}`, to: `n:${m.name}`, label: `:${PLATFORM_PORT}` });
    }
    for (const s of services) if (s.upstream && !members.some((m) => m.services.includes(s.name))) outside.push(s);
    if (outside.length) add({ from: `n:${proxy.name}`, to: "outside", label: "host.containers.internal" });
  }
  // Each member to its storage and environment, and shared mounts on.
  const sharedRow = new Map<string, number>(); // shared source → the row it sits by
  items.forEach((it, row) => {
    if (!details || it.kind !== "member") return;
    const m = it.m;
    const c = byName.get(m.name);
    if (!c) return;
    if (c.mounts.length) add({ from: `n:${m.name}`, to: `st:${m.name}`, faint: true });
    if (c.env.some((n) => !baseEnv.has(n))) add({ from: `n:${m.name}`, to: `env:${m.name}`, faint: true });
    for (const mt of c.mounts)
      if (shared(mt)) {
        if (!sharedRow.has(mountSource(mt))) sharedRow.set(mountSource(mt), row);
        add({ from: `mnt:${m.name}:${mt.destination}`, to: `src:${mountSource(mt)}`, faint: true });
      }
  });
  for (const m of details ? front : []) {
    const c = byName.get(m.name);
    if (!c) continue;
    if (c.mounts.length) add({ from: `n:${m.name}`, to: `st:${m.name}`, faint: true });
    for (const mt of c.mounts)
      if (shared(mt)) {
        if (!sharedRow.has(mountSource(mt))) sharedRow.set(mountSource(mt), 0);
        add({ from: `mnt:${m.name}:${mt.destination}`, to: `src:${mountSource(mt)}`, faint: true });
      }
  }
  const rows = Math.max(1, items.length + (outside.length ? 1 : 0));
  const span: CSSProperties = { gridRow: `1 / span ${rows}` };
  const sharedByRow = new Map<number, string[]>();
  for (const [src, row] of sharedRow) sharedByRow.set(row, [...(sharedByRow.get(row) ?? []), src]);
  const up = group.members.filter(isUp).length;

  return (
    <Canvas
      label={`${group.kind} ${group.name}: how its containers connect, and what they use`}
      actions={
        <button type="button" onClick={() => setDetails(!details)} className="rounded-md px-2 py-1 text-sm text-kumo-link hover:bg-kumo-tint/50" aria-pressed={details}>
          {details ? "At a glance" : "Details"}
        </button>
      }
    >
      <Graph edges={edges}>
        <div className={`grid gap-x-24 gap-y-6 ${details ? "grid-cols-[13rem_17rem_18rem_17rem_17rem]" : "grid-cols-[13rem_17rem_18rem]"}`}>
          {/* Column 1: where traffic comes from. */}
          <div className="flex flex-col gap-6" style={{ ...span, gridColumn: 1 }}>
            <div className="px-1 text-sm text-kumo-subtle">
              <span className="font-medium text-kumo-default">{group.name}</span> · {up} of {group.members.length} up
              {shownNetworks(group.networks).length > 0 && (
                <div className="mt-1 flex flex-wrap gap-x-2 text-xs">
                  {shownNetworks(group.networks).map((n) => (
                    <span key={n} className="flex items-center gap-1">
                      <NetworkIcon /> {n}
                    </span>
                  ))}
                </div>
              )}
            </div>
            {tunnel && (
              <Box id="cloudflare" icon={CloudIcon} title="Cloudflare" note={`${publicHosts.length} public`}>
                {publicHosts.slice(0, 6).map((s) => (
                  <Line key={s.name} icon={GlobeHemisphereWestIcon}>
                    <Link href={`/services/${encodeURIComponent(s.name)}`} className="truncate text-kumo-link hover:underline">
                      {s.name}
                    </Link>
                  </Line>
                ))}
                {publicHosts.length > 6 && <Line>+{publicHosts.length - 6} more</Line>}
              </Box>
            )}
            {ports.length > 0 && (
              <Box id="host" icon={HardDrivesIcon} title="This machine's ports">
                {ports.map((p) => (
                  <Line key={p.id} id={p.id} icon={PlugIcon}>
                    <span className="font-mono">{p.host}</span>
                  </Line>
                ))}
              </Box>
            )}
          </div>

          {/* Column 2: the edge, with its storage below it. */}
          <div className="flex flex-col gap-6 pt-12" style={{ ...span, gridColumn: 2 }}>
            {front.map((m) => (
              <div key={m.key} data-focus={m === proxy || undefined} className="flex flex-col gap-4">
                <MemberBox m={m} c={byName.get(m.name)} />
                {details && !!byName.get(m.name)?.mounts.length && <StorageBox m={m} c={byName.get(m.name)!} shared={shared} />}
              </div>
            ))}
          </div>

          {/* Columns 3–5: one row per container: it, its storage and env, shared storage. */}
          {items.map((it, row) => {
            if (it.kind === "pool")
              return (
                <div key={it.id} style={{ gridColumn: 3, gridRow: row + 1 }}>
                  <PoolBox it={it} />
                </div>
              );
            if (it.kind === "support")
              return (
                <div key={it.id} style={{ gridColumn: 3, gridRow: row + (outside.length ? 2 : 1) }}>
                  <SupportBox members={it.members} />
                </div>
              );
            if (it.kind === "runtimes")
              return (
                <div key={it.id} style={{ gridColumn: 3, gridRow: row + 1 }}>
                  <RuntimesBox members={it.members} />
                </div>
              );
            const m = it.m;
            if (!details)
              return (
                <div key={it.id} style={{ gridColumn: 3, gridRow: row + 1 }}>
                  <MemberBox m={m} c={byName.get(m.name)} where={group.attached.get(m.key)} hosts={services.filter((s) => m.services.includes(s.name))} />
                </div>
              );
            const c = byName.get(m.name);
            const env = (c?.env ?? []).filter((n) => !baseEnv.has(n));
            return (
              <Row key={m.key} row={row}>
                <div style={{ gridColumn: 3, gridRow: row + 1 }}>
                  <MemberBox m={m} c={c} where={group.attached.get(m.key)} hosts={services.filter((s) => m.services.includes(s.name))} />
                </div>
                <div className="flex flex-col gap-4" style={{ gridColumn: 4, gridRow: row + 1 }}>
                  {c && c.mounts.length > 0 && <StorageBox m={m} c={c} shared={shared} />}
                  {env.length > 0 && <EnvBox m={m} env={env} shared={sharedEnv} />}
                </div>
                <div className="flex flex-col gap-4" style={{ gridColumn: 5, gridRow: row + 1 }}>
                  {(sharedByRow.get(row) ?? []).map((src) => (
                    <Box
                      key={src}
                      id={`src:${src}`}
                      icon={src.startsWith("volume ") ? HardDriveIcon : FolderIcon}
                      title={shortPath(src)}
                      full={src}
                      note={`${src.startsWith("volume ") ? "volume · " : ""}shared by ${users.get(src)?.size}`}
                      mono
                    />
                  ))}
                </div>
              </Row>
            );
          })}
          {outside.length > 0 && (
            <div style={{ gridColumn: 3, gridRow: items.length + (items.at(-1)?.kind === "support" ? 0 : 1) }}>
              <Box id="outside" icon={HouseIcon} title="Services outside" note={`${outside.length} hostnames`}>
                {outside.map((s) => (
                  <Line key={s.name} icon={s.exposure === "public" ? GlobeHemisphereWestIcon : HouseIcon} note={portOf(s.upstream) && `:${portOf(s.upstream)}`}>
                    <Link href={`/services/${encodeURIComponent(s.name)}`} className="truncate text-kumo-link hover:underline">
                      {s.name}
                    </Link>
                  </Line>
                ))}
              </Box>
            </div>
          )}
        </div>
      </Graph>
    </Canvas>
  );
}

// PoolBox: a workerd pool's instances as one box, with its Workers.
function PoolBox({ it }: { it: Extract<RowItem, { kind: "pool" }> }) {
  const up = it.members.filter(isUp).length;
  const apps = it.pool?.apps ?? [];
  return (
    <div className={`overflow-hidden rounded-lg bg-kumo-base shadow-sm ring ring-kumo-line ${up ? "" : "opacity-70"}`}>
      <Link href={`/pools#${encodeURIComponent(it.name)}`} data-anchor={it.id} className="flex h-10 items-center gap-2 border-b border-kumo-line px-3 hover:bg-kumo-tint/50">
        <span className={`size-2 shrink-0 rounded-full ${up === it.members.length ? "bg-kumo-success" : up ? "bg-kumo-warning" : "bg-kumo-danger"}`} />
        <CirclesThreeIcon className="shrink-0 text-kumo-subtle" />
        <span className="truncate text-sm font-medium text-kumo-link">Pool {it.name}</span>
        <span className="ml-auto shrink-0 text-xs text-kumo-subtle">
          {up}/{it.members.length} workerd
        </span>
      </Link>
      <div className="space-y-0.5 px-3 py-2 text-xs">
        {apps.length === 0 && <div className="text-kumo-subtle">No Workers</div>}
        {apps.map((a) => (
          <div key={a} className="flex items-center gap-1.5">
            <CodeIcon className="shrink-0 text-kumo-subtle" />
            <Link href={`/workers/${encodeURIComponent(a)}`} className="truncate text-kumo-link hover:underline">
              {a}
            </Link>
          </div>
        ))}
      </div>
    </div>
  );
}

// RuntimesBox: the celld runtimes, one per Worker, as one box.
function RuntimesBox({ members }: { members: Process[] }) {
  const up = members.filter(isUp).length;
  return (
    <div className="overflow-hidden rounded-lg bg-kumo-base shadow-sm ring ring-kumo-line">
      <div data-anchor="runtimes" className="flex h-10 items-center gap-2 border-b border-kumo-line px-3">
        <span className={`size-2 shrink-0 rounded-full ${up === members.length ? "bg-kumo-success" : up ? "bg-kumo-warning" : "bg-kumo-danger"}`} />
        <ShippingContainerIcon className="shrink-0 text-kumo-subtle" />
        <span className="truncate text-sm font-medium">celld runtimes</span>
        <span className="ml-auto shrink-0 text-xs text-kumo-subtle">
          {up}/{members.length} up
        </span>
      </div>
      <div className="space-y-0.5 px-3 py-2 text-xs">
        {members.map((m) => (
          <div key={m.key} className="flex items-center gap-1.5">
            <span className={`size-1.5 shrink-0 rounded-full ${isUp(m) ? "bg-kumo-success" : "bg-kumo-danger"}`} />
            <Link href={`/workers/${encodeURIComponent(m.worker!)}`} className="truncate text-kumo-link hover:underline">
              {m.worker}
            </Link>
            <Link href={`/processes/${m.kind}/${encodeURIComponent(m.name)}`} className="ml-auto shrink-0 text-kumo-subtle hover:underline">
              container
            </Link>
          </div>
        ))}
      </div>
    </div>
  );
}

// SupportBox: containers nothing routes to, one line each.
function SupportBox({ members }: { members: Process[] }) {
  const up = members.filter(isUp).length;
  return (
    <div className="overflow-hidden rounded-lg bg-kumo-base shadow-sm ring ring-kumo-line">
      <div data-anchor="support" className="flex h-10 items-center gap-2 border-b border-kumo-line px-3">
        <span className={`size-2 shrink-0 rounded-full ${up === members.length ? "bg-kumo-success" : up ? "bg-kumo-warning" : "bg-kumo-danger"}`} />
        <GearSixIcon className="shrink-0 text-kumo-subtle" />
        <span className="truncate text-sm font-medium">Supporting containers</span>
        <span className="ml-auto shrink-0 text-xs text-kumo-subtle">
          {up}/{members.length} up
        </span>
      </div>
      <div className="space-y-0.5 px-3 py-2 text-xs">
        {members.map((m) => (
          <div key={m.key} className="flex items-center gap-1.5">
            <span className={`size-1.5 shrink-0 rounded-full ${isUp(m) ? "bg-kumo-success" : "bg-kumo-danger"}`} />
            <Link href={`/processes/${m.kind}/${encodeURIComponent(m.name)}`} className="truncate text-kumo-link hover:underline" title={m.image ?? m.description}>
              {m.name.replace(/^homeflare-/, "")}
            </Link>
          </div>
        ))}
      </div>
    </div>
  );
}

// Row is a fragment; it only names what its children are for.
function Row({ children }: { row: number; children: ReactNode }) {
  return <>{children}</>;
}

function MemberBox({ m, c, where, hosts }: { m: Process; c?: ContainerInfo; where?: string; hosts?: ServiceHost[] }) {
  const Icon = m.kind === "unit" ? GearSixIcon : ShippingContainerIcon;
  return (
    <div className={`overflow-hidden rounded-lg bg-kumo-base shadow-sm ring ring-kumo-line ${isUp(m) ? "" : "opacity-70"}`}>
      <Link
        href={`/processes/${m.kind}/${encodeURIComponent(m.name)}`}
        data-anchor={`n:${m.name}`}
        className="flex h-10 items-center gap-2 border-b border-kumo-line px-3 hover:bg-kumo-tint/50"
      >
        <span className={`size-2 shrink-0 rounded-full ${isUp(m) ? "bg-kumo-success" : "bg-kumo-danger"}`} />
        <Icon className="shrink-0 text-kumo-subtle" />
        <span className="truncate text-sm font-medium text-kumo-link">{m.name}</span>
      </Link>
      <div className="space-y-0.5 px-3 py-2 text-xs">
        <div className="truncate font-mono text-kumo-subtle" title={m.image ?? m.description}>
          {m.worker ? (
            <Link href={`/workers/${encodeURIComponent(m.worker)}`} className="text-kumo-link hover:underline">
              Worker {m.worker}
            </Link>
          ) : (
            (m.image ?? m.description)
          )}
        </div>
        {where && !where.startsWith("Worker ") && <div className="text-kumo-subtle">{where}</div>}
        {hosts?.map((s) => (
          <div key={s.name} className="flex items-center gap-1.5">
            {s.exposure === "public" ? <GlobeHemisphereWestIcon className="shrink-0 text-kumo-subtle" /> : <HouseIcon className="shrink-0 text-kumo-subtle" />}
            <Link href={`/services/${encodeURIComponent(s.name)}`} className="truncate text-kumo-link hover:underline">
              {s.name}
            </Link>
          </div>
        ))}
        {c && (c.networks.length === 1 || m.networks?.includes("host")) && (
          <div className="flex flex-wrap gap-x-3 text-kumo-subtle">
            {(c.networks.length ? c.networks : [{ name: "host network", ip: undefined }]).map((n) => (
              <span key={n.name} className="flex items-center gap-1">
                <NetworkIcon className="shrink-0" />
                {n.name}
                {n.ip && <span className="font-mono">{n.ip}</span>}
              </span>
            ))}
          </div>
        )}
      </div>
    </div>
  );
}

// EnvBox: a container's environment names, folded to a count until opened.
function EnvBox({ m, env, shared }: { m: Process; env: string[]; shared: (n: string) => boolean }) {
  const [open, setOpen] = useState(false);
  const n = env.filter(shared).length;
  return (
    <div className="overflow-hidden rounded-lg bg-kumo-base shadow-xs ring ring-kumo-line">
      <button type="button" data-anchor={`env:${m.name}`} onClick={() => setOpen(!open)} className="flex h-10 w-full items-center gap-2 px-3 text-left hover:bg-kumo-tint/50" aria-expanded={open}>
        <TextTIcon className="shrink-0 text-kumo-subtle" />
        <span className="text-sm font-medium">Environment</span>
        <span className="ml-auto shrink-0 text-xs text-kumo-subtle">
          {env.length} names{n ? ` · ${n} shared` : ""}
        </span>
      </button>
      {open && (
        <div className="flex flex-wrap gap-1 border-t border-kumo-line px-3 py-2">
          {env.map((x) => (
            <code
              key={x}
              className={`rounded px-1.5 py-0.5 font-mono text-[11px] ${shared(x) ? "bg-(--hf-accent)/15 text-(--hf-accent)" : "bg-kumo-tint"}`}
              title={shared(x) ? "Also set in other containers" : undefined}
            >
              {x}
            </code>
          ))}
        </div>
      )}
    </div>
  );
}

function StorageBox({ m, c, shared }: { m: Process; c: ContainerInfo; shared: (m: Mount) => boolean }) {
  return (
    <Box id={`st:${m.name}`} icon={HardDriveIcon} title="Storage" note={`${c.mounts.length} mounts`}>
      {c.mounts.map((mt) => (
        <div key={mt.destination} data-anchor={`mnt:${m.name}:${mt.destination}`} className="px-3 py-1" title={`${mountSource(mt)} → ${mt.destination}`}>
          <div className="flex items-center gap-1.5 text-xs">
            <code className="min-w-0 truncate font-mono">{mt.destination}</code>
            {!mt.rw && <span className="shrink-0 text-[11px] text-kumo-subtle">ro</span>}
            {shared(mt) && <span className="ml-auto shrink-0 rounded bg-(--hf-accent)/15 px-1.5 text-[11px] text-(--hf-accent)">shared</span>}
          </div>
          {!shared(mt) && <div className="truncate font-mono text-[11px] text-kumo-subtle">← {mountSource(mt)}</div>}
        </div>
      ))}
    </Box>
  );
}

// shortPath keeps a path's last two parts, which tell mounts apart.
function shortPath(src: string) {
  if (src.startsWith("volume ")) return src.slice(7);
  const parts = src.split("/").filter(Boolean);
  return parts.length > 2 ? `…/${parts.slice(-2).join("/")}` : src;
}

function Box(props: { id: string; icon: React.ElementType; title: string; full?: string; note?: string; mono?: boolean; children?: ReactNode }) {
  const Icon = props.icon;
  return (
    <div className="overflow-hidden rounded-lg bg-kumo-base shadow-xs ring ring-kumo-line">
      <div data-anchor={props.id} className={`flex h-10 items-center gap-2 px-3 ${props.children ? "border-b border-kumo-line" : ""}`}>
        <Icon className="shrink-0 text-kumo-subtle" />
        <span className={`min-w-0 truncate text-sm font-medium ${props.mono ? "font-mono text-xs" : ""}`} title={props.full ?? props.title}>
          {props.title}
        </span>
        {props.note && <span className="ml-auto shrink-0 text-xs text-kumo-subtle">{props.note}</span>}
      </div>
      {props.children && <div className="py-1">{props.children}</div>}
    </div>
  );
}

function Line(props: { id?: string; icon?: React.ElementType; note?: string | false; children: ReactNode }) {
  const Icon = props.icon;
  return (
    <div data-anchor={props.id} className="flex min-w-0 items-center gap-1.5 px-3 py-1 text-xs">
      {Icon && <Icon className="shrink-0 text-kumo-subtle" />}
      <span className="flex min-w-0 flex-1">{props.children}</span>
      {props.note && <span className="shrink-0 font-mono text-kumo-subtle">{props.note}</span>}
    </div>
  );
}

type Drawn = { d: string; x: number; y: number; e: Edge };

/**
 * Graph draws edges between the [data-anchor] elements inside it: from the
 * right of one to the left of the next, or down when one sits above the
 * other. Positions are measured after layout, in the content's own
 * (unscaled) pixels, so they hold at any zoom.
 */
function Graph({ edges, children }: { edges: Edge[]; children: ReactNode }) {
  const root = useRef<HTMLDivElement>(null);
  const [drawn, setDrawn] = useState<Drawn[]>([]);
  const sig = JSON.stringify(edges);
  useLayoutEffect(() => {
    const el = root.current;
    if (!el) return;
    const measure = () => {
      const rr = el.getBoundingClientRect();
      const scale = rr.width / el.offsetWidth || 1;
      const box = (id: string) => {
        const a = el.querySelector<HTMLElement>(`[data-anchor="${CSS.escape(id)}"]`);
        if (!a) return undefined;
        const r = a.getBoundingClientRect();
        return { l: (r.left - rr.left) / scale, r: (r.right - rr.left) / scale, t: (r.top - rr.top) / scale, b: (r.bottom - rr.top) / scale };
      };
      const out: Drawn[] = [];
      for (const e of edges) {
        const a = box(e.from);
        const b = box(e.to);
        if (!a || !b) continue;
        if (b.l > a.r - 4) {
          const [x1, y1, x2, y2] = [a.r, (a.t + a.b) / 2, b.l, (b.t + b.b) / 2];
          const k = Math.max(40, (x2 - x1) / 2);
          // The label sits three quarters along, so a fan of links from one
          // node keeps its labels apart.
          const t = 0.75;
          const bx = (1 - t) ** 3 * x1 + 3 * (1 - t) ** 2 * t * (x1 + k) + 3 * (1 - t) * t ** 2 * (x2 - k) + t ** 3 * x2;
          const by = (1 - t) ** 3 * y1 + 3 * (1 - t) ** 2 * t * y1 + 3 * (1 - t) * t ** 2 * y2 + t ** 3 * y2;
          out.push({ d: `M${x1},${y1} C${x1 + k},${y1} ${x2 - k},${y2} ${x2},${y2}`, x: bx, y: by, e });
        } else {
          const [x1, y1, x2, y2] = [(a.l + a.r) / 2, a.b, (b.l + b.r) / 2, b.t];
          out.push({ d: `M${x1},${y1} C${x1},${y1 + 16} ${x2},${y2 - 16} ${x2},${y2}`, x: (x1 + x2) / 2, y: (y1 + y2) / 2, e });
        }
      }
      setDrawn(out);
    };
    measure();
    const ro = new ResizeObserver(measure);
    ro.observe(el);
    return () => ro.disconnect();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [sig]);
  return (
    <div ref={root} className="relative">
      <svg aria-hidden className="pointer-events-none absolute inset-0 h-full w-full overflow-visible text-kumo-subtle">
        <defs>
          <marker id="gg-arrow" viewBox="0 0 8 8" refX="7" refY="4" markerWidth="6" markerHeight="6" orient="auto">
            <path d="M0,0 L8,4 L0,8 z" fill="currentColor" />
          </marker>
        </defs>
        {drawn.map((p, i) => (
          <path
            key={i}
            d={p.d}
            fill="none"
            stroke="currentColor"
            strokeOpacity={p.e.faint ? 0.45 : 0.85}
            strokeWidth={p.e.faint ? 1 : 1.5}
            strokeDasharray={p.e.faint ? "4 3" : undefined}
            markerEnd={p.e.faint ? undefined : "url(#gg-arrow)"}
          />
        ))}
      </svg>
      <div className="relative">{children}</div>
      {drawn
        .filter((p) => p.e.label)
        .map((p, i) => (
          <span
            key={i}
            title={p.e.title}
            className="absolute -translate-x-1/2 -translate-y-1/2 whitespace-nowrap rounded-full bg-kumo-base px-1.5 py-px font-mono text-[10px] text-kumo-subtle ring ring-kumo-line"
            style={{ left: p.x, top: p.y }}
          >
            {p.e.label}
          </span>
        ))}
    </div>
  );
}
