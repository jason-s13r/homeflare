import type { ReactNode } from "react";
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
import { api, type Process, type ServiceHost } from "../api";
import { useLoad } from "../lib";
import { isUp, shownNetworks, type ProcessGroup } from "./process-groups";
import { Tree, type TreeNode } from "./tree";
import { Status } from "./worker-diagram";

type ContainerInfo = NonNullable<Awaited<ReturnType<typeof api.processInspect>>["container"]>;
type Mount = ContainerInfo["mounts"][number];

// Names every image sets: not worth listing.
const baseEnv = new Set(["PATH", "HOME", "HOSTNAME", "TERM", "container", "LANG", "LC_ALL"]);
const mountSource = (m: Mount) => (m.type === "volume" ? `volume ${m.name}` : m.source);
const portOf = (upstream: string) => /:(\d+)$/.exec(upstream.replace(/^\w+:\/\//, "").replace(/\/.*$/, ""))?.[1];
// A pool instance's container: homeflare-pool-<pool>-<n>.
const poolOf = (m: Process) => (m.homeflare ? /^homeflare-pool-(.+)-\d+$/.exec(m.name)?.[1] : undefined);
const isRuntime = (m: Process) => !!m.worker && m.name.startsWith("homeflare-runtime-");
const procPath = (m: Process) => `/processes/${m.kind}/${encodeURIComponent(m.name)}`;

const upDot = (up: number, all: number) => (up === all ? "bg-kumo-success" : up ? "bg-kumo-warning" : "bg-kumo-danger");
const upMeta = (ms: Process[]) => {
  const up = ms.filter(isUp).length;
  return <Status label={`${up}/${ms.length} up`} dot={upDot(up, ms.length)} />;
};

/**
 * A pod (or containers sharing a network) as a tree: at first what reaches
 * it (Cloudflare, the host's ports), its edge, its pools, runtimes and other
 * containers; each container opens to its hostnames, ports, mounts (which
 * say what shares them), networks and environment names.
 */
export function GroupDiagram({ group }: { group: ProcessGroup }) {
  const pools = useLoad(api.pools);
  const containers = group.members.filter((m) => m.kind === "container");
  const key = containers.map((c) => c.name).join(",");
  const info = useLoad(
    () => Promise.all(containers.map((c) => api.processInspect("container", c.name).then((d) => d.container).catch(() => undefined))),
    [key],
  );
  const svcs = useLoad(api.services);
  if (!info.data || !svcs.data) return <div className="h-40 animate-pulse rounded-lg bg-kumo-tint/40" />;
  const byName = new Map(info.data.filter(Boolean).map((c) => [c!.name, c!]));
  const services = svcs.data.services;
  const members = group.members.filter((m) => !m.name.endsWith("-infra"));
  const tunnel = members.find((m) => /cloudflared/.test(m.name + (m.image ?? "")));
  const proxy = members.find((m) => /caddy/.test(m.name + (m.image ?? "")));
  const front = [tunnel, proxy].filter(Boolean) as Process[];
  const rank = (m: Process) => (m.homeflare && m.name.endsWith("-platform") ? 0 : m.worker ? 1 : 2);
  const back = members.filter((m) => !front.includes(m)).sort((a, b) => rank(a) - rank(b) || a.name.localeCompare(b.name));

  // Who mounts what, so a mount can say it's shared.
  const users = new Map<string, Set<string>>();
  for (const c of byName.values()) for (const m of c.mounts) users.set(mountSource(m), (users.get(mountSource(m)) ?? new Set()).add(c.name));

  const member = (m: Process): TreeNode => {
    const c = byName.get(m.name);
    const hosts = services.filter((s) => m.services.includes(s.name));
    const env = (c?.env ?? []).filter((n) => !baseEnv.has(n));
    const kids: TreeNode[] = [];
    if (hosts.length) kids.push(hostsNode(`${m.name}:hosts`, hosts));
    if (c?.ports.length)
      kids.push({
        id: `${m.name}:ports`,
        icon: PlugIcon,
        title: "Published ports",
        note: String(c.ports.length),
        children: c.ports.map((p) => ({ id: `${m.name}:p:${p.host_port}:${p.container_port}`, icon: PlugIcon, title: <code className="font-mono">{(p.host_ip && p.host_ip !== "0.0.0.0" ? p.host_ip : "") + ":" + p.host_port}</code>, meta: `→ ${p.container_port}` })),
      });
    if (c?.mounts.length)
      kids.push({
        id: `${m.name}:mounts`,
        icon: HardDriveIcon,
        title: "Mounts",
        note: String(c.mounts.length),
        children: c.mounts.map((mt) => {
          const n = users.get(mountSource(mt))?.size ?? 0;
          return {
            id: `${m.name}:m:${mt.destination}`,
            icon: mt.type === "volume" ? HardDriveIcon : FolderIcon,
            title: <code className="font-mono">{mt.destination}</code>,
            note: n > 1 ? `shared by ${n}` : undefined,
            meta: mt.rw ? "read-write" : "read-only",
            details: [["From", <code className="font-mono break-all">{mountSource(mt)}</code>]],
          };
        }),
      });
    if (c && c.networks.length)
      kids.push({
        id: `${m.name}:nets`,
        icon: NetworkIcon,
        title: "Networks",
        note: c.networks.map((n) => n.name).join(", "),
        children: c.networks.map((n) => ({ id: `${m.name}:n:${n.name}`, icon: NetworkIcon, title: n.name, meta: n.ip })),
      });
    if (env.length)
      kids.push({
        id: `${m.name}:env`,
        icon: TextTIcon,
        title: "Environment",
        note: `${env.length} names`,
        children: env.map((e) => ({ id: `${m.name}:e:${e}`, title: <code className="font-mono">{e}</code> })),
      });
    const where = group.attached.get(m.key);
    return {
      id: `n:${m.name}`,
      icon: m.kind === "unit" ? GearSixIcon : ShippingContainerIcon,
      title: m.name,
      href: procPath(m),
      note: m.worker ? `Worker ${m.worker}` : where && !where.startsWith("Worker ") ? where : undefined,
      meta: <Status label={m.state} dot={isUp(m) ? "bg-kumo-success" : "bg-kumo-danger"} />,
      details: [
        ["Image", <code className="font-mono break-all">{m.image ?? m.description ?? "—"}</code>],
        ...(m.worker ? ([["Worker", <a href={`/workers/${encodeURIComponent(m.worker)}`} className="text-kumo-link hover:underline">{m.worker}</a>]] as [string, ReactNode][]) : []),
      ],
      children: kids,
    };
  };

  const nodes: TreeNode[] = [];
  const publicHosts = services.filter((s) => s.exposure === "public");
  if (tunnel) nodes.push({ ...hostsNode("cloudflare", publicHosts), icon: CloudIcon, title: "Cloudflare", note: `${publicHosts.length} public hostnames, through the tunnel` });
  const ports = members.flatMap((m) => (byName.get(m.name)?.ports ?? []).map((p) => ({ m, p })));
  if (ports.length)
    nodes.push({
      id: "ports",
      icon: HardDrivesIcon,
      title: "This machine's ports",
      note: String(ports.length),
      children: ports.map(({ m, p }) => ({ id: `port:${m.name}:${p.host_port}`, icon: PlugIcon, title: <code className="font-mono">{":" + p.host_port}</code>, meta: `→ ${m.name.replace(/^homeflare-/, "")} ${p.container_port}` })),
    });
  if (front.length) nodes.push({ id: "edge", icon: GlobeHemisphereWestIcon, title: "Edge", note: front.map((m) => m.name.replace(/^homeflare-/, "")).join(" → "), meta: upMeta(front), children: front.map(member) });

  // Pools, celld runtimes, then the rest: routed-to first, support last.
  const poolMembers = new Map<string, Process[]>();
  for (const m of back) {
    const p = poolOf(m);
    if (p) poolMembers.set(p, [...(poolMembers.get(p) ?? []), m]);
  }
  for (const [name, ms] of poolMembers) {
    const apps = pools.data?.find((p) => p.name === name)?.apps ?? [];
    nodes.push({
      id: `pool:${name}`,
      icon: CirclesThreeIcon,
      title: `Pool ${name}`,
      href: "/pools",
      note: `${ms.length} workerd · ${apps.length} Worker${apps.length === 1 ? "" : "s"}`,
      meta: upMeta(ms),
      children: [
        ...apps.map((a) => ({ id: `pool:${name}:w:${a}`, icon: CodeIcon, title: a, href: `/workers/${encodeURIComponent(a)}`, meta: "Worker" })),
        ...ms.map(member),
      ],
    });
  }
  const runtimes = back.filter(isRuntime);
  if (runtimes.length) nodes.push({ id: "runtimes", icon: ShippingContainerIcon, title: "celld pools", note: `${runtimes.length} Worker${runtimes.length === 1 ? "" : "s"}`, meta: upMeta(runtimes), children: runtimes.map(member) });
  const rest = back.filter((m) => !poolOf(m) && !isRuntime(m));
  const routedTo = (m: Process) => (m.homeflare && m.name.endsWith("-platform")) || services.some((x) => m.services.includes(x.name));
  for (const m of rest.filter(routedTo)) nodes.push(member(m));
  const support = rest.filter((m) => !routedTo(m));
  if (support.length > 1) nodes.push({ id: "support", icon: GearSixIcon, title: "Supporting containers", note: support.map((m) => m.name.replace(/^homeflare-/, "")).join(", "), meta: upMeta(support), children: support.map(member) });
  else nodes.push(...support.map(member));
  const outside = proxy ? services.filter((s) => s.upstream && !members.some((m) => m.services.includes(s.name))) : [];
  if (outside.length) nodes.push({ ...hostsNode("outside", outside), icon: HouseIcon, title: "Services outside", note: `${outside.length} hostnames on the host` });

  const nets = shownNetworks(group.networks);
  const up = group.members.filter(isUp).length;
  return (
    <div className="rounded-lg bg-kumo-base p-3 ring ring-kumo-line">
      <Tree
        nodes={nodes}
        depth={0}
        label={`${group.kind} ${group.name}: what reaches it, and what each container uses`}
        actions={
          <span className="mr-auto flex flex-wrap items-center gap-3 text-kumo-subtle">
            <span>
              <span className="font-medium text-kumo-default">{group.name}</span> · {up} of {group.members.length} up
            </span>
            {nets.map((n) => (
              <span key={n} className="flex items-center gap-1">
                <NetworkIcon /> {n}
              </span>
            ))}
          </span>
        }
      />
    </div>
  );
}

function hostsNode(id: string, hosts: ServiceHost[]): TreeNode {
  return {
    id,
    icon: GlobeHemisphereWestIcon,
    title: "Hostnames",
    note: String(hosts.length),
    children: hosts.map((s) => ({
      id: `${id}:${s.name}`,
      icon: s.exposure === "public" ? GlobeHemisphereWestIcon : HouseIcon,
      title: s.name,
      href: `/services/${encodeURIComponent(s.name)}`,
      meta: portOf(s.upstream) ? `:${portOf(s.upstream)}` : s.exposure === "public" ? "Public" : "Internal",
      details: [["Upstream", <code className="font-mono break-all">{s.upstream}</code>]],
    })),
  };
}
