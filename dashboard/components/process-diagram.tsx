import type { ReactNode } from "react";
import { Banner } from "@cloudflare/kumo";
import {
  CubeIcon,
  FileCodeIcon,
  FolderIcon,
  GearSixIcon,
  GlobeHemisphereWestIcon,
  HardDriveIcon,
  HouseIcon,
  NetworkIcon,
  PlugIcon,
  ShippingContainerIcon,
  StackIcon,
} from "@phosphor-icons/react";
import { api, type ProcessKind } from "../api";
import { ago, useLoad } from "../lib";
import { Card, Diagram, GraphCanvas, Item, Rows, Section, Status } from "./graph";

const processPath = (kind: string, name: string, tab = "") => `/processes/${kind}/${encodeURIComponent(name)}${tab ? `?tab=${tab}` : ""}`;
export const stateDot = (s: string) => (s === "running" || s === "active" ? "bg-kumo-success" : s === "exited" || s === "inactive" || s === "failed" ? "bg-kumo-danger" : "bg-kumo-warning");
// Names every image sets: not worth listing.
const baseEnv = new Set(["PATH", "HOME", "HOSTNAME", "TERM", "container", "LANG", "LC_ALL"]);

/** A container's or unit's diagram on its own canvas, and its Quadlet file. */
export function ProcessDiagram({ kind, name }: { kind: ProcessKind; name: string }) {
  const info = useLoad(() => api.processInspect(kind, name), [kind, name]);
  if (info.error) return <Banner variant="error">{info.error.message}</Banner>;
  const d = info.data;
  return (
    <>
      <GraphCanvas label={`${name}: what reaches it, what runs it, and what it uses`}>
        <ProcessGraph kind={kind} name={name} focus />
      </GraphCanvas>
      {d?.quadlet?.text && (
        <details className="mt-4 overflow-hidden rounded-lg bg-kumo-base ring ring-kumo-line">
          <summary className="flex cursor-pointer items-center gap-2 px-4 py-2.5 text-sm font-medium">
            <FileCodeIcon /> Quadlet file <span className="font-mono text-xs font-normal text-kumo-subtle">{d.quadlet.path}</span>
          </summary>
          <pre className="overflow-auto border-t border-kumo-line p-4 font-mono text-xs">{d.quadlet.text}</pre>
        </details>
      )}
      {d?.errors && (
        <Banner variant="default" className="mt-4">
          {Object.entries(d.errors).map(([k, v]) => `${k}: ${v}`).join(" · ")}
        </Banner>
      )}
    </>
  );
}

/**
 * A container (or service unit) drawn like a Worker: what reaches it
 * (hostnames, published ports) on the left, it in the middle with the unit
 * and pod that run it below, what it uses (mounts, environment, networks,
 * labels) on the right. inPod leaves the pod out: its diagram is the pod's.
 */
export function ProcessGraph({ kind, name, focus, inPod }: { kind: ProcessKind; name: string; focus?: boolean; inPod?: boolean }) {
  const info = useLoad(() => api.processInspect(kind, name), [kind, name]);
  const list = useLoad(api.processes);
  const svcs = useLoad(api.services);
  if (info.error) return <span className="text-sm text-kumo-danger">{info.error.message}</span>;
  const d = info.data;
  if (!d) return <div className="h-24 w-72 animate-pulse rounded-lg bg-kumo-tint/40" />;
  const c = d.container;
  const u = d.unit;
  const me = list.data?.processes.find((p) => p.kind === kind && p.name === name);
  const routed = (svcs.data?.services ?? []).filter(
    (s) => list.data?.processes.some((p) => p.services.includes(s.name) && (p.name === name || p.name === c?.name || p.name === u?.unit)) || me?.services.includes(s.name),
  );
  const obs = (k: string, n: string) => (
    <span className="flex gap-2">
      <a href={processPath(k, n, "output")} className="text-kumo-link hover:underline">Output</a>
      <a href={processPath(k, n, "resources")} className="text-kumo-link hover:underline">Resources</a>
    </span>
  );

  const left: ReactNode[] = [
    <Card key="hosts" title="Hostnames" count={routed.length} manage="/services">
      <Section>
        {routed.map((s) => (
          <Item key={s.name} icon={s.exposure === "public" ? GlobeHemisphereWestIcon : HouseIcon} href={`/services/${encodeURIComponent(s.name)}`} label={s.exposure === "public" ? "Public" : "Internal"}>
            {s.name}
          </Item>
        ))}
      </Section>
    </Card>,
  ];
  if (c?.ports.length)
    left.push(
      <Card key="ports" title="Published ports" count={c.ports.length}>
        <Section label={c.pod ? `The pod ${c.pod.name}'s, shared by its containers` : undefined}>
          {c.ports.map((p) => (
            <Item key={p.container_port + p.host_port} icon={PlugIcon} mono label={`→ ${p.container_port}`}>
              {(p.host_ip && p.host_ip !== "0.0.0.0" ? p.host_ip : "") + ":" + p.host_port}
            </Item>
          ))}
        </Section>
      </Card>,
    );

  const center: ReactNode[] = [];
  if (c)
    center.push(
      <Card key="c" focus={focus} icon={ShippingContainerIcon} title={c.name} href={focus ? undefined : processPath("container", c.name)} meta={<Status label={c.health ? `${c.state} · ${c.health}` : c.state} dot={stateDot(c.state)} />}>
        <Rows
          rows={[
            ["Image", <span className="font-mono text-xs" title={c.image}>{c.image}</span>],
            ...(c.command?.length ? ([["Command", <span className="font-mono text-xs" title={c.command.join(" ")}>{c.command.join(" ")}</span>]] as [string, ReactNode][]) : []),
            ...(c.started_at ? ([["Started", ago(c.started_at)]] as [string, ReactNode][]) : []),
            ["Restarts", `${c.restarts}${c.restart_policy && c.restart_policy !== "no" ? ` · ${c.restart_policy}` : ""}`],
            ["Observability", obs("container", c.name)],
          ]}
        />
      </Card>,
    );
  if (u)
    center.push(
      <Card key="u" focus={focus && !c} icon={GearSixIcon} title={u.unit} href={c ? processPath("unit", u.unit) : undefined} meta={<Status label={u.sub_state || u.active_state} dot={stateDot(u.active_state)} />}>
        <Rows
          rows={[
            ...(u.description ? ([["Description", u.description]] as [string, ReactNode][]) : []),
            ...(u.since ? ([["Since", ago(new Date(u.since).toISOString())]] as [string, ReactNode][]) : []),
            ["Restart", `${u.restart ?? "no"} · ${u.restarts} so far`],
            ...(d.quadlet
              ? ([["Quadlet", <span className="font-mono text-xs" title={d.quadlet.path}>{d.quadlet.path.split("/").slice(-2).join("/")}</span>]] as [string, ReactNode][])
              : []),
            ...(!c ? ([["Observability", obs("unit", u.unit)]] as [string, ReactNode][]) : []),
          ]}
        />
      </Card>,
    );
  if (c?.pod && !inPod)
    center.push(
      <Card key="pod" icon={CubeIcon} title={`pod ${c.pod.name}`} count={c.pod.containers.length}>
        <Section>
          {c.pod.containers.map((n) => {
            const p = list.data?.processes.find((x) => x.kind === "container" && x.name === n);
            return (
              <Item key={n} icon={ShippingContainerIcon} href={n === c.name ? undefined : processPath("container", n)} label={n.endsWith("-infra") ? "holds the network" : p ? <Status label={p.state} dot={stateDot(p.state)} /> : undefined}>
                {n}
              </Item>
            );
          })}
        </Section>
      </Card>,
    );

  const right: ReactNode[] = [];
  if (c) {
    right.push(
      <Card key="mounts" title="Mounts" count={c.mounts.length}>
        {c.mounts.map((m) => (
          <Section key={m.destination}>
            <Item icon={m.type === "volume" ? HardDriveIcon : FolderIcon} mono label={m.rw ? "read-write" : "read-only"}>{m.destination}</Item>
            <div className="truncate pl-6 font-mono text-xs text-kumo-subtle" title={m.source}>← {m.type === "volume" ? `volume ${m.name}` : m.source}</div>
          </Section>
        ))}
      </Card>,
    );
    const env = c.env.filter((n) => !baseEnv.has(n));
    right.push(
      <Card key="env" title="Environment" count={env.length}>
        <Section label="Names only; values stay on the machine.">
          {env.map((e) => (
            <Item key={e} mono>{e}</Item>
          ))}
        </Section>
      </Card>,
    );
    right.push(
      <Card key="nets" title="Networks" count={c.networks.length}>
        <Section>
          {c.networks.map((n) => (
            <Item key={n.name} icon={NetworkIcon} label={n.ip}>{n.name}</Item>
          ))}
        </Section>
      </Card>,
    );
    const labels = Object.entries(c.labels ?? {});
    if (labels.length)
      right.push(
        <Card key="labels" title="Labels" count={labels.length}>
          <Section>
            {labels.map(([k, v]) => (
              <Item key={k} mono title={`${k}=${v}`}>{`${k}=${v}`}</Item>
            ))}
          </Section>
        </Card>,
      );
  } else if (u) {
    right.push(
      <Card key="exec" title="Runs" count={u.exec_start?.length ?? 0}>
        <Section>
          {(u.exec_start ?? []).map((e) => (
            <div key={e} className="break-all py-0.5 font-mono text-xs">{e}</div>
          ))}
        </Section>
      </Card>,
    );
    const deps = [...(u.requires ?? []), ...(u.after ?? []).filter((x) => !u.requires?.includes(x))];
    right.push(
      <Card key="deps" title="Depends on" count={deps.length}>
        <Section>
          {deps.map((x) => (
            <Item key={x} icon={StackIcon} mono label={u.requires?.includes(x) ? "requires" : "after"}>{x}</Item>
          ))}
        </Section>
      </Card>,
    );
  }
  return <Diagram left={left} center={center} right={right} />;
}

export { GroupDiagram } from "./group-graph";

// quadletStatus shortens Podman's unit status: "active/running" → running.
export function quadletStatus(s: string) {
  if (s === "Not loaded") return "not loaded";
  const [active, sub] = s.split("/");
  return sub && sub !== "dead" ? sub : active;
}
