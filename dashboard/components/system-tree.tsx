import type { ReactNode } from "react";
import { CloudIcon, DesktopTowerIcon, GlobeHemisphereWestIcon } from "@phosphor-icons/react";
import { api, type ProcessList } from "../api";
import { useLoad } from "../lib";
import { formatBytes } from "./process-views";
import { groupProcesses, isUp } from "./process-groups";
import { Card, Diagram, GraphCanvas, Item, Rows, Section, Status } from "./graph";
import { PodSub } from "./group-graph";
import { PoolSub, ProcessSub, WorkerSub } from "./pool-graph";

// Podman says "231h 8m 41.00s (Approximately 9.62 days)": keep the days.
const uptime = (u: string) => {
  const days = /Approximately ([\d.]+) days/.exec(u)?.[1];
  if (days) return `${Math.floor(Number(days))} days`;
  return u.replace(/\s*\d+(\.\d+)?s$/, "");
};

/**
 * Homeflare on this machine, made of all the other diagrams: Cloudflare on
 * the left; the machine, its edge and the platform in the middle; its
 * pools (workerd pools, and each celld Worker), storage and other pods on
 * the right, each a box opening to its own diagram.
 */
export function SystemTree({ procs }: { procs: ProcessList }) {
  const pools = useLoad(api.pools);
  const apps = useLoad(api.apps);
  const svcs = useLoad(api.services);
  const host = procs.host.info;
  const ps = procs.processes;
  const hf = (re: RegExp) => ps.filter((p) => p.homeflare && re.test(p.name));
  const pub = (svcs.data?.services ?? []).filter((s) => s.exposure === "public");
  const used = host ? host.mem_total - (host.mem_available || host.mem_free) : 0;
  const edge = [...hf(/cloudflared/), ...hf(/caddy/)];

  const right: ReactNode[] = [];
  for (const p of pools.data ?? []) {
    if (p.runtime !== "celld") right.push(<PoolSub key={p.name} pool={p} />);
    else {
      const a = apps.data?.find((x) => x.name === (p.worker ?? p.name));
      if (a) right.push(<WorkerSub key={p.name} app={a} />);
    }
  }
  for (const p of hf(/rustfs|minio|garage/)) right.push(<ProcessSub key={p.key} p={p} label="Storage (S3)" />);
  for (const g of groupProcesses(ps, procs.quadlets).groups.filter((g) => g.name !== "homeflare" && g.members.length)) right.push(<PodSub key={`${g.kind}:${g.name}`} group={g} />);

  return (
    <GraphCanvas label="Homeflare on this machine">
      <Diagram
        left={[
          <Card key="cf" icon={CloudIcon} title="Cloudflare" count={pub.length} manage="/services">
            <Section label="Public hostnames, through the tunnel">
              {pub.map((s) => (
                <Item key={s.name} icon={GlobeHemisphereWestIcon} href={`/services/${encodeURIComponent(s.name)}`}>{s.name}</Item>
              ))}
            </Section>
          </Card>,
        ]}
        center={[
          <Card key="host" icon={DesktopTowerIcon} title={host?.hostname ?? "This machine"} href="/processes">
            {host && (
              <Rows
                rows={[
                  ["System", host.distribution],
                  ["CPUs", `${host.cpus} cores`],
                  ["Memory", `${formatBytes(used)} of ${formatBytes(host.mem_total)}`],
                  ["Up", uptime(host.uptime)],
                  ["Kernel", host.kernel],
                  ["Podman", host.podman_version],
                ]}
              />
            )}
          </Card>,
          <Card key="edge" icon={GlobeHemisphereWestIcon} title="Edge" meta={<Status label={`${edge.filter(isUp).length}/${edge.length} up`} dot={edge.every(isUp) ? "bg-kumo-success" : "bg-kumo-danger"} />}>
            <Section>
              {edge.map((p) => (
                <Item key={p.key} href={`/processes/${p.kind}/${encodeURIComponent(p.name)}`} label={<Status label={p.state} dot={isUp(p) ? "bg-kumo-success" : "bg-kumo-danger"} />}>
                  {p.name}
                </Item>
              ))}
            </Section>
          </Card>,
          ...hf(/-platform$/).map((p) => <ProcessSub key={p.key} p={p} label="Platform" />),
        ]}
        right={right}
      />
    </GraphCanvas>
  );
}
