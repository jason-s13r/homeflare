import { Link } from "wouter";
import { Badge, Empty, LayerCard } from "@cloudflare/kumo";
import { ArrowRightIcon, CubeIcon, DatabaseIcon, FilmStripIcon, GlobeHemisphereWestIcon, HouseIcon, KeyIcon, PackageIcon, StackIcon, TagIcon } from "@phosphor-icons/react";
import type { App } from "../api";
import { ago, fullDate, short, workerPath, type WorkerTab } from "../lib";
import { GitSource } from "./worker-deployments";
import { Tiles, useMetrics } from "./worker-metrics";

const bindingKinds: Record<string, { label: string; icon: React.ElementType; href?: (target: string) => string }> = {
  d1: { label: "D1 database", icon: DatabaseIcon, href: () => "/d1" },
  r2_bucket: { label: "R2 bucket", icon: PackageIcon, href: (t) => `/r2/${t}` },
  kv_namespace: { label: "KV namespace", icon: KeyIcon },
  durable_object_namespace: { label: "Durable Object", icon: CubeIcon, href: () => "/durable-objects" },
  queue: { label: "Queue", icon: StackIcon, href: (t) => `/queues/${encodeURIComponent(t)}` },
  media: { label: "Media Transformations", icon: FilmStripIcon, href: () => "/media" },
  workflow: { label: "Workflow", icon: StackIcon },
  assets: { label: "Static assets", icon: PackageIcon },
  version_metadata: { label: "Version metadata", icon: TagIcon },
};

function Card(props: { title: string; action?: React.ReactNode; children: React.ReactNode }) {
  return (
    <LayerCard className="p-0">
      <LayerCard.Secondary className="flex items-center justify-between gap-3">
        <div className="font-medium">{props.title}</div>
        {props.action}
      </LayerCard.Secondary>
      <LayerCard.Primary className="p-0">{props.children}</LayerCard.Primary>
    </LayerCard>
  );
}

export function OverviewTab({ app }: { app: App }) {
  const metrics = useMetrics(app.name, "24h");
  const cur = app.current;
  const tabLink = (tab: WorkerTab, label: string) => (
    <Link href={workerPath(app.name, tab)} className="inline-flex items-center gap-1 text-sm text-kumo-link hover:underline">
      {label} <ArrowRightIcon />
    </Link>
  );

  return (
    <div className="flex flex-col gap-4">
      <Card title="Last 24 hours" action={tabLink("metrics", "Metrics")}>
        <div className="p-3 md:p-4">{metrics.data ? <Tiles m={metrics.data} /> : <div className="h-20" />}</div>
      </Card>

      <div className="grid gap-4 md:grid-cols-2">
        <Card title="Active deployment" action={tabLink("deployments", "Deployments")}>
          {cur ? (
            <dl className="grid grid-cols-[7rem_1fr] gap-x-3 gap-y-2 px-4 py-3 text-sm">
              <dt className="text-kumo-subtle">Version</dt>
              <dd className="font-mono">{short(cur.id)}</dd>
              <dt className="text-kumo-subtle">Deployed</dt>
              <dd title={fullDate(cur.created_on)}>{ago(cur.created_on)}</dd>
              <dt className="text-kumo-subtle">Source</dt>
              <dd className="min-w-0">{cur.git ? <GitSource git={cur.git} /> : (cur.source ?? "upload")}</dd>
              {cur.env && (
                <>
                  <dt className="text-kumo-subtle">Environment</dt>
                  <dd>{cur.env}</dd>
                </>
              )}
              {app.git && (
                <>
                  <dt className="text-kumo-subtle">Repository</dt>
                  <dd className="min-w-0 truncate font-mono text-xs">
                    {app.git.repo.replace(/^https?:\/\//, "").replace(/\.git$/, "")} ({app.git.branch})
                  </dd>
                </>
              )}
              <dt className="text-kumo-subtle">Runtime</dt>
              <dd className="font-mono text-xs">{cur.runtime_version}</dd>
            </dl>
          ) : (
            <Empty size="sm" title="Not deployed yet" />
          )}
        </Card>

        <Card title="Domains" action={tabLink("domains", "Domains")}>
          <ul className="divide-y divide-kumo-line text-sm">
            <li className="flex items-center justify-between gap-2 px-4 py-2.5">
              {app.default_domain ? (
                <a href={app.url} target="_blank" rel="noreferrer" className="truncate font-mono text-kumo-link hover:underline">
                  {app.url.replace(/^https:\/\//, "")}
                </a>
              ) : (
                <span className="truncate font-mono text-kumo-subtle line-through">{app.url.replace(/^https:\/\//, "")}</span>
              )}
              {app.default_domain ? (
                <Badge variant="neutral">
                  <HouseIcon className="mr-1 inline" />
                  Internal
                </Badge>
              ) : (
                <Badge variant="neutral">Off</Badge>
              )}
            </li>
            {app.domains.map((d) => (
              <li key={d.id} className="flex items-center justify-between gap-2 px-4 py-2.5">
                <a href={`https://${d.name}`} target="_blank" rel="noreferrer" className="truncate font-mono text-kumo-link hover:underline">
                  {d.name}
                </a>
                {d.exposure === "public" ? (
                  <Badge variant="primary">
                    <GlobeHemisphereWestIcon className="mr-1 inline" />
                    Public
                  </Badge>
                ) : (
                  <Badge variant="neutral">
                    <HouseIcon className="mr-1 inline" />
                    Internal
                  </Badge>
                )}
              </li>
            ))}
          </ul>
        </Card>
      </div>

      <Card title="Bindings" action={tabLink("settings", "Settings")}>
        <BindingsList app={app} />
      </Card>
    </div>
  );
}

// The Worker's bindings: storage, services and other env entries.
export function BindingsList({ app }: { app: App }) {
  return (
    <>
      {app.bindings.length === 0 ? (
        <p className="px-4 py-3 text-sm text-kumo-subtle">
          No storage or service bindings{app.vars.length + app.secrets.length > 0 && `; ${app.vars.length} variables and ${app.secrets.length} secrets`}.
        </p>
      ) : (
        <ul className="divide-y divide-kumo-line text-sm">
          {app.bindings.map((b) => {
            const kind = bindingKinds[b.type] ?? { label: b.type, icon: StackIcon };
            const Icon = kind.icon;
            const target = b.target && kind.href ? (
              <Link href={kind.href(b.target)} className="text-kumo-link hover:underline">
                {b.target}
              </Link>
            ) : (
              b.target
            );
            return (
              <li key={b.type + b.name} className="grid grid-cols-[1.25rem_minmax(0,1fr)] items-start gap-x-2 px-4 py-2.5 md:grid-cols-[1.25rem_12rem_10rem_1fr]">
                <Icon className="mt-0.5 text-kumo-subtle" />
                <code className="font-mono">env.{b.name}</code>
                <span className="col-start-2 text-kumo-subtle md:col-start-auto">{kind.label}</span>
                <span className="col-start-2 truncate md:col-start-auto">{target}</span>
              </li>
            );
          })}
        </ul>
      )}
    </>
  );
}
