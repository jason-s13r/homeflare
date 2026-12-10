import { CubeIcon, NetworkIcon, StackIcon } from "@phosphor-icons/react";
import type { ProcessGroup } from "./process-groups";

// A group's icon: a cube for one built round a pod, a stack for a Quadlet
// application without one, a network for containers sharing a network.
export function GroupIcon({ g, className }: { g: Pick<ProcessGroup, "kind" | "pod">; className?: string }) {
  if (g.kind === "network") return <NetworkIcon className={className} aria-label="Network" />;
  if (g.pod) return <CubeIcon className={className} aria-label="Pod" />;
  return <StackIcon className={className} aria-label="Quadlet application" />;
}

// What a group is, in words.
export function groupKind(g: Pick<ProcessGroup, "kind" | "pod" | "name">) {
  if (g.kind === "network") return "Network";
  if (g.kind === "pod") return "Pod";
  return g.pod ? (g.pod === g.name ? "Quadlet app with its pod" : `Quadlet app, pod ${g.pod}`) : "Quadlet app";
}
