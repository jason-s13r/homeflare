import type { ReactNode } from "react";
import { Link } from "wouter";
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
  TextTIcon,
} from "@phosphor-icons/react";
import { api, type ProcessKind } from "../api";
import { ago, useLoad } from "../lib";
import { Tree, type TreeNode } from "./tree";
import { Status } from "./worker-diagram";

const processPath = (kind: string, name: string, tab = "") =>
  `/processes/${kind}/${encodeURIComponent(name)}${tab ? `?tab=${tab}` : ""}`;

const dotFor = (s: string) => (s === "running" || s === "active" ? "bg-kumo-success" : s === "exited" || s === "inactive" || s === "failed" ? "bg-kumo-danger" : "bg-kumo-warning");

/**
 * A container or service unit as a tree: at first what reaches it, what
 * runs it and what it uses, each opening to the hostnames, ports, mounts,
 * environment names, networks and labels under it.
 */
export function ProcessDiagram({ kind, name }: { kind: ProcessKind; name: string }) {
  const info = useLoad(() => api.processInspect(kind, name), [kind, name]);
  const list = useLoad(api.processes);
  const svcs = useLoad(api.services);
  if (info.error) return <Banner variant="error">{info.error.message}</Banner>;
  const d = info.data;
  if (!d) return <div className="h-40 animate-pulse rounded-lg bg-kumo-tint/40" />;
  const c = d.container;
  const u = d.unit;
  const me = list.data?.processes.find((p) => p.kind === kind && p.name === name);
  // Services routed here: by this process, or by its container or unit.
  const routed = (svcs.data?.services ?? []).filter(
    (s) => list.data?.processes.some((p) => p.services.includes(s.name) && (p.name === name || p.name === c?.name || p.name === u?.unit)) || me?.services.includes(s.name),
  );
  const status = (st: string) => <Status label={st} dot={dotFor(st.split(" ")[0])} />;
  const obs = (k: string, n: string) => (
    <span className="flex gap-2">
      <Link href={processPath(k, n, "output")} className="text-kumo-link hover:underline">Output</Link>
      <Link href={processPath(k, n, "resources")} className="text-kumo-link hover:underline">Resources</Link>
    </span>
  );
  const kids: TreeNode[] = [];
  if (routed.length) kids.push({
    id: "hosts",
    icon: GlobeHemisphereWestIcon,
    title: "Hostnames",
    note: String(routed.length),
    href: "/services",
    children: routed.map((h) => ({ id: `h:${h.name}`, icon: h.exposure === "public" ? GlobeHemisphereWestIcon : HouseIcon, title: h.name, href: `/services/${encodeURIComponent(h.name)}`, meta: h.exposure === "public" ? "Public" : "Internal" })),
  });
  if (c) {
    kids.push({
      id: "ports",
      icon: PlugIcon,
      title: "Published ports",
      note: String(c.ports.length),
      children: c.ports.map((p) => ({ id: `p:${p.container_port}:${p.host_port}`, icon: PlugIcon, title: <code className="font-mono">{(p.host_ip && p.host_ip !== "0.0.0.0" ? `${p.host_ip}:` : ":") + p.host_port}</code>, meta: `→ ${p.container_port}` })),
    });
    kids.push({
      id: "mounts",
      icon: HardDriveIcon,
      title: "Mounts",
      note: String(c.mounts.length),
      children: c.mounts.map((m) => ({
        id: `m:${m.destination}`,
        icon: m.type === "volume" ? HardDriveIcon : FolderIcon,
        title: <code className="font-mono">{m.destination}</code>,
        meta: m.rw ? "read-write" : "read-only",
        details: [["From", <code className="font-mono break-all">{m.type === "volume" ? `volume ${m.name}` : m.source}</code>]],
      })),
    });
    kids.push({
      id: "env",
      icon: TextTIcon,
      title: "Environment",
      note: `${c.env.length} names; values stay on the machine`,
      children: c.env.map((e) => ({ id: `e:${e}`, title: <code className="font-mono">{e}</code> })),
    });
    kids.push({
      id: "nets",
      icon: NetworkIcon,
      title: "Networks",
      note: String(c.networks.length),
      children: c.networks.map((n) => ({ id: `n:${n.name}`, icon: NetworkIcon, title: n.name, meta: n.ip, details: n.aliases?.length ? [["Aliases", n.aliases.join(", ")]] : undefined })),
    });
    if (c.labels && Object.keys(c.labels).length)
      kids.push({
        id: "labels",
        icon: TextTIcon,
        title: "Labels",
        note: String(Object.keys(c.labels).length),
        children: Object.entries(c.labels).map(([k, v]) => ({ id: `l:${k}`, title: <code className="font-mono">{k}</code>, details: [["Value", <code className="font-mono break-all">{v}</code>]] })),
      });
    if (c.pod)
      kids.push({
        id: "pod",
        icon: CubeIcon,
        title: `pod ${c.pod.name}`,
        note: String(c.pod.containers.length),
        children: c.pod.containers.map((n) => {
          const p = list.data?.processes.find((x) => x.kind === "container" && x.name === n);
          return { id: `pc:${n}`, icon: ShippingContainerIcon, title: n, href: n === c.name ? undefined : processPath("container", n), note: n.endsWith("-infra") ? "holds the network" : undefined, meta: p ? status(p.state) : undefined };
        }),
      });
  }
  if (u) {
    const deps = [...(u.requires ?? []), ...(u.after ?? []).filter((x) => !u.requires?.includes(x))];
    kids.push({
      id: "unit",
      icon: GearSixIcon,
      title: u.unit,
      note: "systemd unit",
      meta: status(u.sub_state || u.active_state),
      href: c ? processPath("unit", u.unit) : undefined,
      details: [
        ...(u.description ? ([["Description", u.description]] as [string, ReactNode][]) : []),
        ...(u.since ? ([["Since", ago(new Date(u.since).toISOString())]] as [string, ReactNode][]) : []),
        ["Restart", `${u.restart ?? "no"} · ${u.restarts} so far`],
        ...(d.quadlet ? ([["Quadlet", <code className="font-mono">{d.quadlet.path}</code>]] as [string, ReactNode][]) : u.fragment ? ([["Unit file", <code className="font-mono">{u.fragment}</code>]] as [string, ReactNode][]) : []),
        ...(!c ? ([["Observability", obs("unit", u.unit)]] as [string, ReactNode][]) : []),
      ],
      children: [
        ...(u.exec_start ?? []).map((e) => ({ id: `x:${e}`, icon: StackIcon, title: <code className="font-mono break-all whitespace-normal">{e}</code>, meta: "runs" })),
        ...deps.map((x) => ({ id: `dep:${x}`, icon: StackIcon, title: <code className="font-mono">{x}</code>, meta: u.requires?.includes(x) ? "requires" : "after" })),
      ],
    });
  }
  const root: TreeNode = c
    ? {
        id: "root",
        icon: ShippingContainerIcon,
        title: c.name,
        meta: status(c.health ? `${c.state} · ${c.health}` : c.state),
        details: [
          ["Image", <code className="font-mono break-all">{c.image}</code>],
          ...(c.command?.length ? ([["Command", <code className="font-mono break-all">{c.command.join(" ")}</code>]] as [string, ReactNode][]) : []),
          ...(c.started_at ? ([["Started", ago(c.started_at)]] as [string, ReactNode][]) : []),
          ["Restarts", `${c.restarts}${c.restart_policy && c.restart_policy !== "no" ? ` · ${c.restart_policy}` : ""}`],
          ["Observability", obs("container", c.name)],
        ],
        children: kids,
      }
    : { id: "root", icon: GearSixIcon, title: name, children: kids.filter((k) => k.id !== "unit").concat(kids.find((k) => k.id === "unit")?.children ?? []), details: kids.find((k) => k.id === "unit")?.details, meta: kids.find((k) => k.id === "unit")?.meta };
  return (
    <>
      <div className="rounded-lg bg-kumo-base p-3 ring ring-kumo-line">
        <Tree nodes={[root]} depth={1} label={`${name}: what reaches it, what runs it, and what it uses`} />
      </div>
      {d.quadlet?.text && (
        <details className="mt-4 overflow-hidden rounded-lg bg-kumo-base ring ring-kumo-line">
          <summary className="flex cursor-pointer items-center gap-2 px-4 py-2.5 text-sm font-medium">
            <FileCodeIcon /> Quadlet file <span className="font-mono text-xs font-normal text-kumo-subtle">{d.quadlet.path}</span>
          </summary>
          <pre className="overflow-auto border-t border-kumo-line p-4 font-mono text-xs">{d.quadlet.text}</pre>
        </details>
      )}
      {d.errors && (
        <Banner variant="default" className="mt-4">
          {Object.entries(d.errors).map(([k, v]) => `${k}: ${v}`).join(" · ")}
        </Banner>
      )}
    </>
  );
}

export { GroupDiagram } from "./group-graph";

// quadletStatus shortens Podman's unit status: "active/running" → running.
export function quadletStatus(s: string) {
  if (s === "Not loaded") return "not loaded";
  const [active, sub] = s.split("/");
  return sub && sub !== "dead" ? sub : active;
}
