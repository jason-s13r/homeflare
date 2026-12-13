import type { ReactNode } from "react";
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
  HouseIcon,
  CpuIcon,
  KeyIcon,
  LockKeyIcon,
  PackageIcon,
  SparkleIcon,
  BrowserIcon,
  ImageIcon,
  StackIcon,
  TagIcon,
} from "@phosphor-icons/react";
import { api, type App, type RuntimeInfo } from "../api";
import { ago, short, useLoad, workerPath } from "../lib";
import { bytes } from "../pages/r2";
import { Card, Diagram, GraphCanvas, Item, Rows, Section, Status, plural } from "./graph";

export const bindingKinds: Record<string, { label: string; icon: React.ElementType; href?: (target: string, id?: string) => string }> = {
  d1: { label: "D1 database", icon: DatabaseIcon, href: (_, id) => (id ? `/d1/${id}` : "/d1") },
  r2_bucket: { label: "R2 bucket", icon: PackageIcon, href: (t) => `/r2/${t}` },
  kv_namespace: { label: "KV namespace", icon: KeyIcon, href: (_, id) => (id ? `/kv/${id}` : "/kv") },
  durable_object_namespace: { label: "Durable Object", icon: CubeIcon, href: (_, id) => (id ? `/durable-objects/${id}` : "/durable-objects") },
  queue: { label: "Queue", icon: StackIcon, href: (t) => `/queues/${encodeURIComponent(t)}` },
  media: { label: "Media Transformations", icon: FilmStripIcon, href: () => "/media" },
  ai: { label: "Workers AI", icon: SparkleIcon, href: () => "/ai" },
  browser: { label: "Browser Rendering", icon: BrowserIcon, href: () => "/browser" },
  images: { label: "Images", icon: ImageIcon, href: () => "/media" },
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

function state(app: App): [string, string] {
  if (app.archived) return ["Archived", "bg-kumo-inactive"];
  if (!app.current) return ["Not deployed", "bg-kumo-inactive"];
  if (app.stopped) return ["Stopped", "bg-kumo-warning"];
  if (app.runtime?.active) return ["Running", "bg-kumo-success"];
  return [app.runtime?.state ?? "Unknown", "bg-kumo-danger"];
}

/** A Worker's diagram on its own canvas: its Overview. */
export function WorkerDiagram({ app }: { app: App }) {
  return (
    <GraphCanvas label={`${app.name}: what reaches it, what it binds and where it runs`}>
      <WorkerGraph app={app} focus />
    </GraphCanvas>
  );
}

/**
 * A Worker as Cloudflare draws it: what reaches it (domains, cron
 * triggers, queues) on the left, the Worker in the middle with the pool it
 * runs in below, what it reaches (bindings, variables) on the right.
 */
export function WorkerGraph({ app, focus }: { app: App; focus?: boolean }) {
  const rt = useLoad(() => api.runtimeInfo(app.name), [app.name]);
  const cur = app.current;
  const [label, dot] = state(app);
  const custom = app.domains;
  const left = [
    <Card key="domains" title="Domains" count={custom.length + (app.default_domain ? 1 : 0)} manage={workerPath(app.name, "domains")}>
      {app.default_domain && (
        <Section label="Homeflare domain">
          <Item icon={HouseIcon} href={app.url}>{app.url.replace(/^https:\/\//, "")}</Item>
        </Section>
      )}
      {custom.length > 0 && (
        <Section label="Custom domains">
          {custom.map((d) => (
            <Item key={d.id} icon={d.exposure === "public" ? GlobeHemisphereWestIcon : HouseIcon} href={`https://${d.name}`} label={d.exposure === "public" ? "Public" : "Internal"}>
              {d.name}
            </Item>
          ))}
        </Section>
      )}
    </Card>,
  ];
  if (app.crons.length)
    left.push(
      <Card key="crons" title="Cron triggers" count={app.crons.length}>
        <Section>
          {app.crons.map((c) => (
            <Item key={c} icon={ClockIcon} mono>{c}</Item>
          ))}
        </Section>
      </Card>,
    );
  const deadLetters = (app.dead_letters ?? []).filter((q) => !app.consumes.includes(q));
  if (app.consumes.length)
    left.push(
      <Card key="queues" title="Queues" count={app.consumes.length + deadLetters.length}>
        <Section>
          {app.consumes.map((q) => (
            <Item key={q} icon={StackIcon} href={`/queues/${encodeURIComponent(q)}`} label="Consumer">{q}</Item>
          ))}
          {deadLetters.map((q) => (
            <Item key={q} icon={StackIcon} href={`/queues/${encodeURIComponent(q)}`} label="Dead letters">{q}</Item>
          ))}
        </Section>
      </Card>,
    );

  const groups = new Map<string, App["bindings"]>();
  for (const b of app.bindings) groups.set(b.type, [...(groups.get(b.type) ?? []), b]);
  const right = [
    <Card key="bindings" title="Bindings" count={app.bindings.length} manage={workerPath(app.name, "settings")}>
      {[...groups].map(([type, list]) => {
        const kind = bindingKinds[type] ?? { label: type, icon: StackIcon };
        return (
          <Section key={type} label={kind.label}>
            {list.map((b) => (
              <Item key={b.name} mono label={b.target && kind.href ? <a href={kind.href(b.target, b.id)} className="text-kumo-link hover:underline">{b.target}</a> : (b.target ?? undefined)}>
                {b.name}
              </Item>
            ))}
          </Section>
        );
      })}
    </Card>,
  ];
  if (app.vars.length || app.secrets.length)
    right.push(
      <Card key="vars" title="Variables and secrets" count={app.vars.length + app.secrets.length} manage={workerPath(app.name, "settings")}>
        {app.vars.length > 0 && (
          <Section label="Variables">
            {app.vars.map((v) => (
              <Item key={v.name} mono label={v.type === "json" ? "JSON" : "Text"}>{v.name}</Item>
            ))}
          </Section>
        )}
        {app.secrets.length > 0 && (
          <Section label="Secrets">
            {app.secrets.map((n) => (
              <Item key={n} icon={LockKeyIcon} mono>{n}</Item>
            ))}
          </Section>
        )}
      </Card>,
    );

  const inPool = (rt.data?.runtime ?? app.runtime_name) === "pool";
  const pool = rt.data?.pool ?? app.pool ?? "default";
  const center = [
    <Card key="worker" focus={focus} icon={CodeIcon} title={app.name} href={focus ? undefined : workerPath(app.name)} meta={<Status label={label} dot={dot} />}>
      <Rows
        rows={[
          ...(cur
            ? ([
                ["Deployment", <a href={workerPath(app.name, "deployments")} className="font-mono text-kumo-link hover:underline">{short(cur.id)}</a>],
                ["Deployed", ago(cur.created_on)],
              ] as [string, ReactNode][])
            : []),
          ["Source", cur?.git ? "git" : (cur?.source ?? "—")],
          ...(inPool
            ? ([
                [
                  "Runs in",
                  <a href={`/pools/${encodeURIComponent(pool)}`} className="text-kumo-link hover:underline">
                    workerd pool {pool}
                  </a>,
                ],
                ["Durable Objects", rt.data ? (rt.data.durable_objects ?? []).reduce((a, d) => a + d.instances, 0).toLocaleString() : "…"],
              ] as [string, ReactNode][])
            : []),
          [
            "Observability",
            <span className="flex gap-2">
              <a href={workerPath(app.name, "logs")} className="text-kumo-link hover:underline">Logs</a>
              <a href={workerPath(app.name, "metrics")} className="text-kumo-link hover:underline">Metrics</a>
              {!inPool && <a href={workerPath(app.name, "runtime")} className="text-kumo-link hover:underline">Runtime</a>}
            </span>,
          ],
        ]}
      />
    </Card>,
    // A pool's Worker shows its pool above; a Worker of its own, its runtime below.
    ...(inPool ? [] : [<RuntimeCard key="runtime" app={app} rt={rt.data} error={rt.error} />]),
  ];
  return <Diagram left={left} center={center} right={right} />;
}

// doHref is a class's page, through the Worker's binding to it (which
// carries the namespace's id), else the list.
function doHref(app: App, cls: string) {
  const b = app.bindings.find((b) => b.type === "durable_object_namespace" && b.target === cls && b.id);
  return b ? `/durable-objects/${b.id}` : "/durable-objects";
}

// RuntimeCard is where a Worker of its own runs: its celld pool, with the
// storage it keeps its data in. (A pool's Worker names its pool instead.)
function RuntimeCard({ app, rt, error }: { app: App; rt?: RuntimeInfo; error?: Error }) {
  const dos = rt?.durable_objects ?? [];
  const objects = dos.reduce((a, d) => a + d.instances, 0);
  const doSection = dos.length > 0 && (
    <Section label="Durable Objects">
      {dos.map((d) => (
        <Item key={d.class} icon={CubeIcon} href={doHref(app, d.class)} label={plural(d.instances, "object")}>{d.class}</Item>
      ))}
    </Section>
  );
  const live = (rt?.nodes ?? []).filter((n) => n.live);
  const sum = (k: string) => live.reduce((a, n) => a + (Number(n.stats?.[k]) || 0), 0);
  return (
    <Card icon={CpuIcon} title="celld pool" href={workerPath(app.name, "runtime")} meta={rt ? plural(live.length, "node") : undefined}>
      {error ? (
        <Section><span className="text-sm text-kumo-danger">{error.message}</span></Section>
      ) : !rt ? (
        <Section><span className="text-sm text-kumo-subtle">Asking celld…</span></Section>
      ) : (
        <>
          <Rows
            rows={[
              ["Cells", `${sum("resident_cells")} in memory of ${Math.max(sum("owned_cells"), objects)}`],
              ["Memory", sum("rss_bytes") ? bytes(sum("rss_bytes")) : "—"],
              ["Storage", <a href={`/storage?app=${encodeURIComponent(app.name)}`} className="font-mono text-kumo-link hover:underline">{rt.bucket}</a>],
            ]}
          />
          {doSection}
        </>
      )}
    </Card>
  );
}
