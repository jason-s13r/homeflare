import {
  EnvelopeSimpleIcon,
  FlowArrowIcon,
  GaugeIcon,
  ClockIcon,
  CodeIcon,
  CubeIcon,
  DatabaseIcon,
  FilmStripIcon,
  GlobeHemisphereWestIcon,
  HardDrivesIcon,
  HouseIcon,
  CpuIcon,
  KeyIcon,
  LockKeyIcon,
  PackageIcon,
  StackIcon,
  TagIcon,
} from "@phosphor-icons/react";
import { BracketsCurlyIcon, PlugIcon } from "@phosphor-icons/react";
import { api, type App, type RuntimeInfo } from "../api";
import { ago, short, useLoad, workerPath } from "../lib";
import { bytes } from "../pages/r2";
import { Tree, type TreeNode } from "./tree";

export const bindingKinds: Record<string, { label: string; icon: React.ElementType; href?: (target: string, id?: string) => string }> = {
  d1: { label: "D1 database", icon: DatabaseIcon, href: () => "/d1" },
  r2_bucket: { label: "R2 bucket", icon: PackageIcon, href: (t) => `/r2/${t}` },
  kv_namespace: { label: "KV namespace", icon: KeyIcon, href: (_, id) => (id ? `/kv/${id}` : "/kv") },
  durable_object_namespace: { label: "Durable Object", icon: CubeIcon, href: () => "/durable-objects" },
  queue: { label: "Queue", icon: StackIcon, href: (t) => `/queues/${encodeURIComponent(t)}` },
  media: { label: "Media Transformations", icon: FilmStripIcon, href: () => "/media" },
  workflow: { label: "Workflow", icon: FlowArrowIcon, href: () => "/workflows" },
  service: { label: "Service binding", icon: CodeIcon, href: (t) => workerPath(t) },
  // No page of their own: the Bindings page lists every Worker's.
  ratelimit: { label: "Rate limit", icon: GaugeIcon, href: () => "/bindings?type=ratelimit" },
  send_email: { label: "Email sending", icon: EnvelopeSimpleIcon, href: () => "/bindings?type=send_email" },
  assets: { label: "Static assets", icon: PackageIcon, href: () => "/bindings?type=assets" },
  version_metadata: { label: "Version metadata", icon: TagIcon, href: () => "/bindings?type=version_metadata" },
  secrets_store_secret: { label: "Secrets Store secret", icon: LockKeyIcon, href: () => "/bindings?type=secrets_store_secret" },
  worker_loader: { label: "Worker Loader", icon: CodeIcon, href: () => "/bindings?type=worker_loader" },
};

const plural = (n: number, one: string) => `${n.toLocaleString()} ${one}${n === 1 ? "" : "s"}`;

function state(app: App): [string, string] {
  if (app.archived) return ["Archived", "bg-kumo-inactive"];
  if (!app.current) return ["Not deployed", "bg-kumo-inactive"];
  if (app.stopped) return ["Stopped", "bg-kumo-warning"];
  if (app.runtime?.active) return ["Running", "bg-kumo-success"];
  return [app.runtime?.state ?? "Unknown", "bg-kumo-danger"];
}

export const Status = ({ label, dot }: { label: string; dot: string }) => (
  <span className="flex items-center gap-1.5">
    <span className={`size-2 rounded-full ${dot}`} />
    {label}
  </span>
);

/**
 * A Worker as a tree: at first what reaches it, what it binds and where it
 * runs, each opening to the domains, bindings, instances and storage under
 * it, down to its variables' names.
 */
export function WorkerDiagram({ app }: { app: App }) {
  const rt = useLoad(() => api.runtimeInfo(app.name), [app.name]);
  const cur = app.current;
  const [label, dot] = state(app);
  const domains = [
    ...(app.default_domain ? [{ key: "default", name: app.url.replace(/^https:\/\//, ""), public: false }] : []),
    ...app.domains.map((d) => ({ key: d.id, name: d.name, public: d.exposure === "public" })),
  ];
  const kids: TreeNode[] = [
    {
      id: "domains",
      icon: GlobeHemisphereWestIcon,
      title: "Domains",
      note: plural(domains.length, "domain"),
      href: workerPath(app.name, "domains"),
      open: domains.length <= 3,
      children: domains.map((d) => ({ id: `d:${d.key}`, icon: d.public ? GlobeHemisphereWestIcon : HouseIcon, title: d.name, href: `https://${d.name}`, meta: d.public ? "Public" : "Internal" })),
    },
  ];
  if (app.crons.length || app.consumes.length)
    kids.push({
      id: "triggers",
      icon: ClockIcon,
      title: "Triggers",
      note: [app.crons.length && plural(app.crons.length, "cron"), app.consumes.length && plural(app.consumes.length, "queue")].filter(Boolean).join(", "),
      children: [
        ...app.crons.map((c) => ({ id: `c:${c}`, icon: ClockIcon, title: <code className="font-mono">{c}</code>, meta: "Cron" })),
        ...app.consumes.map((q) => ({ id: `q:${q}`, icon: StackIcon, title: q, href: `/queues/${encodeURIComponent(q)}`, meta: "Queue consumer" })),
      ],
    });
  const groups = new Map<string, App["bindings"]>();
  for (const b of app.bindings) groups.set(b.type, [...(groups.get(b.type) ?? []), b]);
  kids.push({
    id: "bindings",
    icon: PlugIcon,
    title: "Bindings",
    note: plural(app.bindings.length, "binding"),
    href: workerPath(app.name, "settings"),
    children: [...groups].map(([type, list]) => {
      const kind = bindingKinds[type] ?? { label: type, icon: StackIcon };
      return {
        id: `b:${type}`,
        icon: kind.icon,
        title: kind.label,
        note: list.length > 1 ? String(list.length) : undefined,
        open: true,
        children: list.map((b) => ({
          id: `b:${type}:${b.name}`,
          title: <code className="font-mono">env.{b.name}</code>,
          meta: b.target && kind.href ? <a href={kind.href(b.target, b.id)} className="text-kumo-link hover:underline">{b.target}</a> : (b.target ?? undefined),
        })),
      };
    }),
  });
  kids.push(runsIn(app, rt.data, rt.error));
  kids.push({
    id: "config",
    icon: BracketsCurlyIcon,
    title: "Variables and secrets",
    note: `${app.vars.length} · ${app.secrets.length}`,
    href: workerPath(app.name, "settings"),
    children: [
      ...app.vars.map((v) => ({ id: `v:${v.name}`, title: <code className="font-mono">{v.name}</code>, meta: v.type === "json" ? "JSON" : "Text" })),
      ...app.secrets.map((n) => ({ id: `s:${n}`, icon: LockKeyIcon, title: <code className="font-mono">{n}</code>, meta: "Secret" })),
    ],
  });
  const root: TreeNode = {
    id: "worker",
    icon: CodeIcon,
    title: app.name,
    meta: <Status label={label} dot={dot} />,
    details: cur
      ? [
          ["Deployment", <a href={workerPath(app.name, "deployments")} className="font-mono text-kumo-link hover:underline">{short(cur.id)}</a>],
          ["Deployed", ago(cur.created_on)],
          ["Source", cur.git ? "git" : (cur.source ?? "upload")],
        ]
      : undefined,
    children: kids,
  };
  return (
    <div className="rounded-lg bg-kumo-base p-3 ring ring-kumo-line">
      <Tree nodes={[root]} depth={1} label={`${app.name}: what reaches it, what it binds and where it runs`} />
    </div>
  );
}

// runsIn is where the Worker runs: its workerd pool's instances, or its
// celld pool's nodes, cells and storage.
function runsIn(app: App, rt?: RuntimeInfo, error?: Error): TreeNode {
  const dos = (rt?.durable_objects ?? []).reduce((a, d) => a + d.instances, 0);
  const doNode: TreeNode = {
    id: "dos",
    icon: CubeIcon,
    title: "Durable Objects",
    note: plural(dos, "object"),
    href: "/durable-objects",
    children: (rt?.durable_objects ?? []).map((d) => ({ id: `do:${d.class}`, icon: CubeIcon, title: d.class, meta: plural(d.instances, "object") })),
  };
  if ((rt?.runtime ?? app.runtime_name) === "pool") {
    const pool = rt?.pool ?? app.pool ?? "default";
    const units = rt?.units ?? [];
    return {
      id: "runtime",
      icon: CpuIcon,
      title: `workerd pool ${pool}`,
      href: "/pools",
      note: units.length ? plural(units.length, "instance") : undefined,
      meta: rt?.status?.state,
      children: [...units.map((u) => ({ id: `u:${u}`, icon: CpuIcon, title: <code className="font-mono">{u}</code> })), ...(dos ? [doNode] : [])],
    };
  }
  const live = (rt?.nodes ?? []).filter((n) => n.live);
  const sum = (k: string) => live.reduce((a, n) => a + (Number(n.stats?.[k]) || 0), 0);
  const rss = sum("rss_bytes");
  return {
    id: "runtime",
    icon: CpuIcon,
    title: "celld pool",
    href: workerPath(app.name, "runtime"),
    note: rt ? plural(live.length, "node") : error ? error.message : "asking celld…",
    meta: rss ? bytes(rss) : undefined,
    details: rt ? [["Cells", `${sum("resident_cells")} in memory of ${Math.max(sum("owned_cells"), dos)}`]] : undefined,
    children: [
      ...live.map((n) => ({
        id: `n:${n.id}`,
        icon: CpuIcon,
        title: <code className="font-mono">{n.id.slice(0, 12)}</code>,
        note: n.address,
        meta: n.stats?.rss_bytes ? bytes(Number(n.stats.rss_bytes)) : undefined,
        details: Object.entries(n.stats ?? {}).map(([k, v]) => [k.replaceAll("_", " "), v] as [string, string]),
      })),
      ...(dos ? [doNode] : []),
      {
        id: "storage",
        icon: HardDrivesIcon,
        title: "Fleet storage",
        href: `/storage?app=${encodeURIComponent(app.name)}`,
        details: rt ? [["Bucket", <code className="font-mono">{rt.bucket}</code>], ["Scope", rt.bucket_scope ?? "—"]] : undefined,
      },
    ],
  };
}
