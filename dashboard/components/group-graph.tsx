import type { ReactNode } from "react";
import { CloudIcon, CubeIcon, FolderIcon, GearSixIcon, GlobeHemisphereWestIcon, HardDriveIcon, HardDrivesIcon, HouseIcon, PlugIcon } from "@phosphor-icons/react";
import { api, type Process } from "../api";
import { podPath, useLoad } from "../lib";
import { Card, Diagram, GraphCanvas, Item, Rows, Section, Status, Sub, plural, upDot } from "./graph";
import { PoolSub, ProcessSub, WorkerSub } from "./pool-graph";
import { isUp, shownNetworks, type ProcessGroup } from "./process-groups";

type ContainerInfo = NonNullable<Awaited<ReturnType<typeof api.processInspect>>["container"]>;
type Mount = ContainerInfo["mounts"][number];
const mountSource = (m: Mount) => (m.type === "volume" ? `volume ${m.name}` : m.source);
const portOf = (upstream: string) => /:(\d+)$/.exec(upstream.replace(/^\w+:\/\//, "").replace(/\/.*$/, ""))?.[1];
// A pool instance's container: homeflare-pool-<pool>-<n>.
const poolOf = (m: Process) => (m.homeflare ? /^homeflare-pool-(.+)-\d+$/.exec(m.name)?.[1] : undefined);
const isRuntime = (m: Process) => !!m.worker && m.name.startsWith("homeflare-runtime-");
const upMeta = (ms: Process[]) => {
  const up = ms.filter(isUp).length;
  return <Status label={`${up}/${ms.length} up`} dot={upDot(up, ms.length)} />;
};

/** A pod's diagram on its own canvas. */
export function GroupDiagram({ group }: { group: ProcessGroup }) {
  return (
    <GraphCanvas label={`${group.kind} ${group.name}: what reaches it, and what it runs`}>
      <PodGraph group={group} />
    </GraphCanvas>
  );
}

/** A pod as one box that opens to its diagram. */
export function PodSub({ group }: { group: ProcessGroup }) {
  return (
    <Sub icon={CubeIcon} title={group.name} href={podPath(group.name)} meta={upMeta(group.members)} summary={plural(group.members.length, "container")}>
      {() => <PodGraph group={group} />}
    </Sub>
  );
}

/**
 * A pod drawn like a Worker, made of its containers: what reaches it
 * (Cloudflare, the host's ports) on the left; the pod and what runs in it
 * in the middle, each container, pool and Worker a box opening to its own
 * diagram; storage its containers share and services outside it on the
 * right.
 */
export function PodGraph({ group }: { group: ProcessGroup }) {
  const pools = useLoad(api.pools);
  const apps = useLoad(api.apps);
  const svcs = useLoad(api.services);
  const containers = group.members.filter((m) => m.kind === "container");
  const key = containers.map((c) => c.name).join(",");
  const info = useLoad(
    () => Promise.all(containers.map((c) => api.processInspect("container", c.name).then((d) => d.container).catch(() => undefined))),
    [key],
  );
  if (!info.data || !svcs.data) return <div className="h-24 w-72 animate-pulse rounded-lg bg-kumo-tint/40" />;
  const byName = new Map(info.data.filter(Boolean).map((c) => [c!.name, c!]));
  const services = svcs.data.services;
  const members = group.members.filter((m) => !m.name.endsWith("-infra"));
  const tunnel = members.find((m) => /cloudflared/.test(m.name + (m.image ?? "")));
  const proxy = members.find((m) => /caddy/.test(m.name + (m.image ?? "")));
  const front = [tunnel, proxy].filter(Boolean) as Process[];
  const rest = members.filter((m) => !front.includes(m) && !poolOf(m) && !isRuntime(m));
  const routedTo = (m: Process) => (m.homeflare && m.name.endsWith("-platform")) || services.some((x) => m.services.includes(x.name));

  const left: ReactNode[] = [];
  const pub = services.filter((s) => s.exposure === "public");
  if (tunnel)
    left.push(
      <Card key="cf" icon={CloudIcon} title="Cloudflare" count={pub.length} manage="/services">
        <Section label="Public hostnames, through the tunnel">
          {pub.map((s) => (
            <Item key={s.name} icon={GlobeHemisphereWestIcon} href={`/services/${encodeURIComponent(s.name)}`}>{s.name}</Item>
          ))}
        </Section>
      </Card>,
    );
  // A pod's containers share its network, so Podman reports the pod's
  // ports on each of them: one row a port, named by a container only when
  // it alone has it.
  const byPort = new Map<string, { p: { container_port: string; host_ip?: string; host_port: string }; names: string[]; pod: boolean }>();
  for (const m of members)
    for (const p of byName.get(m.name)?.ports ?? []) {
      const pod = !!m.pod && m.pod === group.pod;
      const k = `${pod ? "pod" : m.name}:${p.host_ip ?? ""}:${p.host_port}/${p.container_port}`;
      const x = byPort.get(k) ?? { p, names: [], pod };
      x.names.push(m.name);
      byPort.set(k, x);
    }
  const ports = [...byPort.entries()];
  if (ports.length)
    left.push(
      <Card key="ports" icon={HardDrivesIcon} title="This machine's ports" count={ports.length}>
        <Section label={ports.some(([, x]) => x.pod) ? `The pod's, shared by its containers` : undefined}>
          {ports.map(([k, { p, names, pod }]) => (
            <Item
              key={k}
              icon={PlugIcon}
              mono
              label={`${pod ? "" : `${names[0].replace(/^homeflare-/, "")} `}→ ${p.container_port}`}
            >
              {(p.host_ip && p.host_ip !== "0.0.0.0" ? p.host_ip : "") + ":" + p.host_port}
            </Item>
          ))}
        </Section>
      </Card>,
    );

  const nets = shownNetworks(group.networks);
  const center: ReactNode[] = [
    <Card key="pod" icon={CubeIcon} title={group.name} meta={upMeta(group.members)}>
      <Rows rows={[["Containers", group.members.length], ...(nets.length ? ([["Networks", nets.join(", ")]] as [string, ReactNode][]) : [])]} />
    </Card>,
    ...front.map((m) => <ProcessSub key={m.key} p={m} />),
  ];
  const poolNames = [...new Set(members.map(poolOf).filter(Boolean) as string[])];
  for (const n of poolNames) {
    const p = pools.data?.find((x) => x.name === n);
    if (p) center.push(<PoolSub key={`pool:${n}`} pool={p} />);
  }
  for (const m of members.filter(isRuntime)) {
    const a = apps.data?.find((x) => x.name === m.worker);
    center.push(a ? <WorkerSub key={m.key} app={a} /> : <ProcessSub key={m.key} p={m} />);
  }
  for (const m of rest.filter(routedTo)) center.push(<ProcessSub key={m.key} p={m} />);
  const support = rest.filter((m) => !routedTo(m));
  if (support.length > 1)
    center.push(
      <Sub key="support" icon={GearSixIcon} title="Supporting containers" meta={upMeta(support)} summary={support.map((m) => m.name.replace(/^homeflare-/, "")).join(", ")}>
        {() => <Diagram center={support.map((m) => <ProcessSub key={m.key} p={m} />)} />}
      </Sub>,
    );
  else center.push(...support.map((m) => <ProcessSub key={m.key} p={m} />));

  const right: ReactNode[] = [];
  const users = new Map<string, string[]>();
  for (const c of byName.values()) for (const mt of c.mounts) users.set(mountSource(mt), [...(users.get(mountSource(mt)) ?? []), c.name]);
  const shared = [...users].filter(([, cs]) => new Set(cs).size > 1);
  if (shared.length)
    right.push(
      <Card key="shared" title="Shared storage" count={shared.length}>
        {shared.map(([src, cs]) => (
          <Section key={src}>
            <Item icon={src.startsWith("volume ") ? HardDriveIcon : FolderIcon} mono title={src}>{src}</Item>
            <div className="truncate pl-6 text-xs text-kumo-subtle">{[...new Set(cs)].map((c) => c.replace(/^homeflare-/, "")).join(", ")}</div>
          </Section>
        ))}
      </Card>,
    );
  const outside = proxy ? services.filter((s) => s.upstream && !members.some((m) => m.services.includes(s.name))) : [];
  if (outside.length)
    right.push(
      <Card key="outside" icon={HouseIcon} title="Services outside" count={outside.length} manage="/services">
        <Section label="Proxied to the host">
          {outside.map((s) => (
            <Item key={s.name} icon={s.exposure === "public" ? GlobeHemisphereWestIcon : HouseIcon} href={`/services/${encodeURIComponent(s.name)}`} label={portOf(s.upstream) ? `:${portOf(s.upstream)}` : undefined}>
              {s.name}
            </Item>
          ))}
        </Section>
      </Card>,
    );
  return <Diagram left={left} center={center} right={right} />;
}
