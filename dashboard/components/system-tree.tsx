import {
  CirclesThreeIcon,
  CloudIcon,
  CodeIcon,
  CubeIcon,
  DatabaseIcon,
  DesktopTowerIcon,
  GlobeHemisphereWestIcon,
  HardDrivesIcon,
  KeyIcon,
  PackageIcon,
  ShippingContainerIcon,
  StackIcon,
} from "@phosphor-icons/react";
import { api, type ProcessList } from "../api";
import { podPath, useLoad } from "../lib";
import { formatBytes } from "./process-views";
import { groupProcesses, isUp } from "./process-groups";
import { Tree, type TreeNode } from "./tree";
import { Status } from "./worker-diagram";

// Podman says "231h 8m 41.00s (Approximately 9.62 days)": keep the days.
const uptime = (u: string) => {
  const days = /Approximately ([\d.]+) days/.exec(u)?.[1];
  if (days) return `${Math.floor(Number(days))} days`;
  return u.replace(/\s*\d+(\.\d+)?s$/, "");
};
const plural = (n: number, one: string) => `${n} ${one}${n === 1 ? "" : "s"}`;
const dot = (up: number, all: number) => (all && up === all ? "bg-kumo-success" : up ? "bg-kumo-warning" : "bg-kumo-danger");

/**
 * Homeflare at a glance, as a tree: the machine, and under it how traffic
 * gets in (Cloudflare, the edge), the platform, the pools Workers run in,
 * storage, and the machine's other pods. Each opens down to Workers, their
 * databases and buckets, and each pod's containers.
 */
export function SystemTree({ procs }: { procs: ProcessList }) {
  const pools = useLoad(api.pools);
  const svcs = useLoad(api.services);
  const host = procs.host.info;
  const ps = procs.processes;
  const hf = (suffix: RegExp) => ps.filter((p) => p.homeflare && suffix.test(p.name));
  const proc = (p: (typeof ps)[number]): TreeNode => ({
    id: `p:${p.key}`,
    icon: ShippingContainerIcon,
    title: p.name,
    href: `/processes/${p.kind}/${encodeURIComponent(p.name)}`,
    meta: <Status label={p.state} dot={isUp(p) ? "bg-kumo-success" : "bg-kumo-danger"} />,
    details: [["Image", <code className="font-mono break-all">{p.image ?? p.description ?? "—"}</code>]],
  });
  const group = (id: string, icon: TreeNode["icon"], title: string, list: typeof ps, extra: Partial<TreeNode> = {}): TreeNode => {
    const up = list.filter(isUp).length;
    return { id, icon, title, meta: <Status label={`${up}/${list.length} up`} dot={dot(up, list.length)} />, children: list.map(proc), ...extra };
  };
  const pub = (svcs.data?.services ?? []).filter((s) => s.exposure === "public");
  const edge = [...hf(/cloudflared/), ...hf(/caddy/)];
  const nodes: TreeNode[] = [
    {
      id: "cloudflare",
      icon: CloudIcon,
      title: "Cloudflare",
      note: `${plural(pub.length, "public hostname")}, through the tunnel`,
      href: "/domains",
      children: pub.map((s) => ({ id: `h:${s.name}`, icon: GlobeHemisphereWestIcon, title: s.name, href: `/services/${encodeURIComponent(s.name)}`, meta: s.upstream })),
    },
    group("edge", GlobeHemisphereWestIcon, "Edge", edge, { note: "cloudflared → Caddy" }),
    group("platform", CubeIcon, "Platform", hf(/-platform$/), { note: "API, dashboard, deploys", href: "/system" }),
  ];
  const list = pools.data ?? [];
  nodes.push({
    id: "pools",
    icon: CirclesThreeIcon,
    title: "Pools",
    href: "/pools",
    note: `${plural(list.filter((p) => p.runtime !== "celld").length, "workerd pool")}, ${plural(list.filter((p) => p.runtime === "celld").length, "celld pool")}`,
    open: true,
    children: list.map((p) => {
      const workerd = p.runtime !== "celld";
      const stores: TreeNode[] = [
        ...p.d1.map((n) => ({ id: `${p.name}:d1:${n}`, icon: DatabaseIcon, title: n, meta: "D1", href: "/d1" })),
        ...p.kv.map((n) => ({ id: `${p.name}:kv:${n}`, icon: KeyIcon, title: n, meta: "KV", href: "/kv" })),
        ...p.r2.map((n) => ({ id: `${p.name}:r2:${n}`, icon: PackageIcon, title: n, meta: "R2", href: `/r2/${encodeURIComponent(n)}` })),
      ];
      return {
        id: `pool:${p.name}`,
        icon: workerd ? CirclesThreeIcon : ShippingContainerIcon,
        title: p.name,
        href: workerd ? "/pools" : `/workers/${encodeURIComponent(p.worker ?? p.name)}`,
        note: workerd ? `workerd · ${plural(p.apps.length, "Worker")}` : "celld",
        meta: workerd ? <Status label={`${p.running ?? 0}/${p.instances} running`} dot={dot(p.running ?? 0, p.instances)} /> : undefined,
        children: [
          ...p.apps.map((a) => ({ id: `${p.name}:w:${a}`, icon: CodeIcon, title: a, href: `/workers/${encodeURIComponent(a)}`, meta: "Worker" })),
          ...(stores.length ? [{ id: `${p.name}:stores`, icon: StackIcon, title: "Data", note: plural(stores.length, "store"), children: stores }] : []),
        ],
      };
    }),
  });
  nodes.push(group("storage", HardDrivesIcon, "Storage", hf(/rustfs|minio|garage/), { note: "S3 for R2, fleets and pools", href: "/disk" }));
  const others = groupProcesses(ps, procs.quadlets).groups.filter((g) => g.name !== "homeflare" && g.members.length);
  if (others.length)
    nodes.push({
      id: "pods",
      icon: StackIcon,
      title: "Other pods",
      href: "/pods",
      note: plural(others.length, "pod"),
      children: others.map((g) => group(`g:${g.kind}:${g.name}`, StackIcon, g.name, g.members, { href: podPath(g.name) })),
    });
  const used = host ? host.mem_total - (host.mem_available || host.mem_free) : 0;
  const root: TreeNode = {
    id: "host",
    icon: DesktopTowerIcon,
    title: host?.hostname ?? "This machine",
    note: host ? `${host.distribution} · ${host.cpus} cores · ${formatBytes(used)} of ${formatBytes(host.mem_total)} memory · up ${uptime(host.uptime)}` : undefined,
    href: "/processes",
    details: host
      ? [
          ["Kernel", host.kernel],
          ["Podman", host.podman_version],
        ]
      : undefined,
    children: nodes,
  };
  return (
    <div className="rounded-lg bg-kumo-base p-3 ring ring-kumo-line">
      <Tree nodes={[root]} depth={1} label="Homeflare on this machine" />
    </div>
  );
}
