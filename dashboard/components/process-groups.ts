import type { Process } from "../api";

// Networks every container can be on: they don't tie containers together.
const common = new Set(["", "podman", "bridge", "host", "none", "pasta", "slirp4netns", "private"]);

export type GroupKind = "pod" | "network";
export type ProcessGroup = {
  kind: GroupKind;
  name: string;
  members: Process[];
  // Members not in the pod but on its network (a pod's network, joined by
  // podless containers, like a Quadlet .network).
  attached: Set<string>;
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
export function groupProcesses(ps: Process[]): { groups: ProcessGroup[]; alone: Process[] } {
  const nets = (p: Process) => (p.networks ?? []).filter((n) => !common.has(n));
  const pods = new Map<string, ProcessGroup>();
  for (const p of ps) {
    if (p.kind !== "container" || !p.pod) continue;
    let g = pods.get(p.pod);
    if (!g) pods.set(p.pod, (g = { kind: "pod", name: p.pod, members: [], attached: new Set(), networks: [] }));
    g.members.push(p);
    for (const n of nets(p)) if (!g.networks.includes(n)) g.networks.push(n);
  }
  const byNet = new Map<string, ProcessGroup>();
  const alone: Process[] = [];
  for (const p of ps) {
    if (p.kind === "container" && p.pod) continue;
    const ns = p.kind === "container" ? nets(p) : [];
    const pod = [...pods.values()].find((g) => ns.some((n) => g.networks.includes(n)));
    if (pod) {
      pod.members.push(p);
      pod.attached.add(p.key);
      continue;
    }
    if (ns.length) {
      let g = byNet.get(ns[0]);
      if (!g) byNet.set(ns[0], (g = { kind: "network", name: ns[0], members: [], attached: new Set(), networks: [ns[0]] }));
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
  const groups = [...pods.values(), ...byNet.values()].sort((a, b) => a.name.localeCompare(b.name));
  for (const g of groups) g.members.sort((a, b) => a.name.localeCompare(b.name));
  return { groups, alone };
}

export const isUp = (p: Process) => p.state === "running" || p.state === "active";
