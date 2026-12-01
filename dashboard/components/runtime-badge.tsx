import { Badge } from "@cloudflare/kumo";
import type { App } from "../api";

export function RuntimeBadge({ runtime }: { runtime: App["runtime"] }) {
  if (!runtime || runtime.state === "unknown") return <Badge variant="neutral">Unknown</Badge>;
  if (runtime.active) return <Badge variant="green">Running</Badge>;
  if (runtime.state === "activating") return <Badge variant="info">Starting</Badge>;
  if (runtime.state === "failed") return <Badge variant="destructive">Failed</Badge>;
  return <Badge variant="neutral">{runtime.state}</Badge>;
}
