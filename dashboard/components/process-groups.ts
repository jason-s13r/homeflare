import type { Process, Quadlet } from "../api";

// Networks every container can be on: they don't tie containers together.
const common = new Set(["", "podman", "bridge", "host", "none", "pasta", "slirp4netns", "private"]);

export type GroupKind = "app" | "pod" | "network";
export type ProcessGroup = {
  // app: a Quadlet application (the files in one folder under
  // ~/.config/containers/systemd); pod and network for containers without
  // Quadlet files.
  kind: GroupKind;
  name: string;
  pod?: string; // the pod most of its containers are in
  members: Process[];
  // Its Quadlet files, running or not (volumes, networks, one-off units).
  quadlets: Quadlet[];
  // Members not in the pod, by key, with why they belong: on its network (a
  // Quadlet .network, say), or, for Homeflare itself, what they are.
  attached: Map<string, string>;
  networks: string[];
};

export const groupPath = (g: { kind: GroupKind; name: string }, tab = "") =>
  `/processes/${g.kind}/${encodeURIComponent(g.name)}${tab ? `?tab=${tab}` : ""}`;

/**
 * Groups containers like a Worker groups its parts: a pod's containers
 * together, with podless containers on the pod's network attached to it;
 * other podless containers sharing a network grouped by that network. A
 * container alone stays alone, as does every systemd unit.
 */
export function groupProcesses(ps: Process[], quadlets: Quadlet[] = []): { groups: ProcessGroup[]; alone: Process[] } {
  const nets = (p: Process) => (p.networks ?? []).filter((n) => !common.has(n));
  // Quadlet applications first: Podman knows what belongs together.
  const apps = new Map<string, ProcessGroup>();
  const app = (name: string) => {
    let g = apps.get(name);
    if (!g) apps.set(name, (g = { kind: "app", name, members: [], quadlets: [], attached: new Map(), networks: [] }));
    return g;
  };
  for (const q of quadlets) if (q.app) app(q.app).quadlets.push(q);
  for (const p of ps) {
    if (!p.app) continue;
    const g = app(p.app);
    g.members.push(p);
    for (const n of nets(p)) if (!g.networks.includes(n)) g.networks.push(n);
  }
  for (const g of apps.values()) {
    const pods = g.members.flatMap((m) => (m.pod ? [m.pod] : []));
    g.pod = pods.sort((a, b) => pods.filter((x) => x === b).length - pods.filter((x) => x === a).length)[0];
    for (const m of g.members) {
      if (g.pod && m.pod === g.pod) continue;
      const why = m.worker ? `Worker ${m.worker}` : m.kind === "unit" ? "systemd unit" : !g.pod ? "" : (m.networks ?? []).includes("host") || !nets(m).length ? "outside the pod" : "beside the pod";
      if (why) g.attached.set(m.key, why);
    }
  }
  // An application of one file that's only a container is just that container.
  for (const g of [...apps.values()]) if (g.members.length === 1 && g.quadlets.length <= 1) apps.delete(g.name);
  const inApp = new Set([...apps.values()].flatMap((g) => g.members.map((m) => m.key)));
  ps = ps.filter((p) => !inApp.has(p.key));

  const pods = new Map<string, ProcessGroup>();
  for (const p of ps) {
    if (p.kind !== "container" || !p.pod) continue;
    let g = pods.get(p.pod);
    if (!g) pods.set(p.pod, (g = { kind: "pod", name: p.pod, pod: p.pod, members: [], quadlets: [], attached: new Map(), networks: [] }));
    g.members.push(p);
    for (const n of nets(p)) if (!g.networks.includes(n)) g.networks.push(n);
  }
  const byNet = new Map<string, ProcessGroup>();
  const alone: Process[] = [];
  for (const p of ps) {
    if (p.kind === "container" && p.pod) continue;
    const ns = p.kind === "container" ? nets(p) : [];
    const pod = [...apps.values(), ...pods.values()].find((g) => ns.some((n) => g.networks.includes(n)));
    if (pod) {
      pod.members.push(p);
      pod.attached.set(p.key, "on its network");
      continue;
    }
    if (ns.length) {
      let g = byNet.get(ns[0]);
      if (!g) byNet.set(ns[0], (g = { kind: "network", name: ns[0], members: [], quadlets: [], attached: new Map(), networks: [ns[0]] }));
      g.members.push(p);
      continue;
    }
    alone.push(p);
  }
  for (const g of [...byNet.values()]) {
    if (g.members.length < 2) {
      alone.push(...g.members);
      byNet.delete(g.name);
    }
  }
  const groups = [...apps.values(), ...pods.values(), ...byNet.values()].sort((a, b) => a.name.localeCompare(b.name));
  for (const g of groups) g.members.sort((a, b) => a.name.localeCompare(b.name));
  return { groups, alone };
}

export const isUp = (p: Process) => p.state === "running" || p.state === "active";

// Everything Homeflare runs, as one group: its pod, and what can't or
// doesn't live in it (the resolver on the host network, each Worker's
// runtime, the media worker, backups, the registry).
// shown drops each Worker runtime's own network (homeflare-rt-<name>) from
// a list of networks: the homeflare pod joins every one of them.
export const shownNetworks = (ns: string[]) => ns.filter((n) => !n.startsWith("homeflare-rt-"));

/** Just the homeflare Podman pod's own containers, as Pods lists it. */
export function homeflarePod(ps: Process[]): ProcessGroup | undefined {
  const members = ps.filter((p) => p.pod === "homeflare").sort((a, b) => a.name.localeCompare(b.name));
  if (members.length === 0) return undefined;
  const networks: string[] = [];
  for (const p of members) for (const n of shownNetworks(p.networks ?? [])) if (!common.has(n) && !networks.includes(n)) networks.push(n);
  return { kind: "pod", name: "homeflare", pod: "homeflare", members, quadlets: [], attached: new Map(), networks };
}

export function homeflareGroup(ps: Process[], quadlets: Quadlet[] = []): ProcessGroup {
  // Its Quadlet application, when Podman can say.
  const g = groupProcesses(ps, quadlets).groups.find((x) => x.kind === "app" && x.name === "homeflare");
  if (g) return g;
  const members = ps.filter((p) => p.homeflare || p.worker).sort((a, b) => a.name.localeCompare(b.name));
  const attached = new Map<string, string>();
  const networks: string[] = [];
  for (const p of members) {
    for (const n of shownNetworks(p.networks ?? [])) if (!common.has(n) && !networks.includes(n)) networks.push(n);
    if (p.pod === "homeflare") continue;
    attached.set(p.key, p.worker ? `Worker ${p.worker}` : (p.networks ?? []).includes("host") || !(p.networks ?? []).length ? "outside the pod" : "on its network");
  }
  return { kind: "pod", name: "homeflare", pod: "homeflare", members, quadlets: [], attached, networks };
}
