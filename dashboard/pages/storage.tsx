import { useState } from "react";
import { useLocation, useSearch } from "wouter";
import { Badge, Banner, Breadcrumbs, Button, Empty, LayerCard, Loader, Select, Table } from "@cloudflare/kumo";
import { DownloadSimpleIcon, FileIcon, FolderIcon, HardDrivesIcon } from "@phosphor-icons/react";
import { api, type FleetListing } from "../api";
import { ago, fullDate, useLoad } from "../lib";
import { PageHeader } from "../components/page-header";
import { bytes } from "./r2";

// What celld keeps in its reserved top-level folders (from celld's docs).
const folders: Record<string, string> = {
  "cells/": "Each cell's stored data: Durable Objects, D1 databases and KV namespaces",
  "deploy/": "Deployed versions, and current.json, which nodes poll for the live one",
  "deploy-blobs/": "Deployment content",
  "fleet/": "Fleet-wide records, such as capacity samples",
  "nodes/": "Node leases, one per running node",
  "log/": "Recent writes not yet moved into their cell's folder",
  "wake/": "Alarm entries, so due alarms are found",
  "r2/": "R2 bucket objects, one folder per bucket",
  "telemetry/": "Traces and logs (only with CELLD_OTEL=1)",
  "probe/": "Leftovers from celld diagnose's write test; safe to delete",
};

export function StoragePage() {
  const info = useLoad(api.storage);
  const search = new URLSearchParams(useSearch());
  const [, navigate] = useLocation();
  const apps = info.data?.apps ?? [];
  const app = search.get("app") ?? apps[0]?.app ?? "";
  const prefix = search.get("prefix") ?? "";
  const go = (a: string, p: string) => navigate(`/storage?app=${encodeURIComponent(a)}${p ? `&prefix=${encodeURIComponent(p)}` : ""}`);
  const s = info.data;

  return (
    <>
      <PageHeader title="Fleet storage" description="Where each Worker's fleet keeps its data. Browsing is read-only: celld manages these files." />
      {info.error && <Banner variant="error">{info.error.message}</Banner>}
      {!s && !info.error && <Loader />}
      {s && (
        <LayerCard className="mb-4 p-0">
          <LayerCard.Secondary className="flex items-center gap-2 font-medium">
            <HardDrivesIcon />
            {s.mode === "rustfs" ? "RustFS in the homeflare pod" : "S3-compatible bucket"}
          </LayerCard.Secondary>
          <LayerCard.Primary className="p-0">
            <dl className="grid grid-cols-[8rem_minmax(0,1fr)] gap-x-3 gap-y-2 px-4 py-3 text-sm md:grid-cols-[10rem_1fr]">
              <dt className="text-kumo-subtle">Endpoint</dt>
              <dd className="break-all font-mono">{s.endpoint}</dd>
              <dt className="text-kumo-subtle">Layout</dt>
              <dd>
                <span className="font-mono">{s.bucket}</span>{" "}
                <span className="text-kumo-subtle">{s.bucket_per_app ? "(a bucket per app)" : "(one bucket, apps/<app>/ each)"}</span>
              </dd>
              <dt className="text-kumo-subtle">Access key</dt>
              <dd className="font-mono">{s.access_key || "—"}</dd>
              <dt className="text-kumo-subtle">Offsite backup</dt>
              <dd>
                {s.backup.bucket ? (
                  <>
                    <span className="font-mono">{s.backup.bucket}</span>{" "}
                    <span className="text-kumo-subtle">daily, homeflare-backup.timer</span>
                  </>
                ) : (
                  <span className="text-kumo-subtle">Off. Set HOMEFLARE_BACKUP_BUCKET in homeflare.env.</span>
                )}
              </dd>
            </dl>
            <p className="border-t border-kumo-line px-4 py-2 text-xs text-kumo-subtle">These settings live in homeflare.env; change them there and re-run install.sh.</p>
          </LayerCard.Primary>
        </LayerCard>
      )}
      {s && apps.length === 0 && <Empty size="sm" title="No Workers yet" />}
      {s && app && (
        <>
          <div className="mb-3 flex flex-wrap items-center gap-3">
            <Select
              aria-label="Worker"
              className="w-56"
              items={Object.fromEntries(apps.map((a) => [a.app, a.app]))}
              value={app}
              onValueChange={(v) => go(String(v), "")}
            />
            <span className="break-all font-mono text-xs text-kumo-subtle">{apps.find((a) => a.app === app)?.location}</span>
          </div>
          <Browser key={app + prefix} app={app} prefix={prefix} go={(p) => go(app, p)} />
        </>
      )}
    </>
  );
}

function Browser({ app, prefix, go }: { app: string; prefix: string; go: (p: string) => void }) {
  const [more, setMore] = useState<FleetListing[]>([]);
  const page = useLoad(() => api.fleetList(app, prefix), [app, prefix]);
  const all = [page.data, ...more].filter(Boolean) as FleetListing[];
  const prefixes = all.flatMap((l) => l.prefixes);
  const objects = all.flatMap((l) => l.objects);
  const next = all[all.length - 1]?.next;
  const parts = prefix.split("/").filter(Boolean);

  return (
    <LayerCard className="p-0">
      <LayerCard.Secondary>
        <Breadcrumbs>
          {parts.length === 0 ? (
            <Breadcrumbs.Current>{app}</Breadcrumbs.Current>
          ) : (
            <>
              <Breadcrumbs.Link href={`/storage?app=${app}`}>{app}</Breadcrumbs.Link>
              {parts.map((p, i) => (
                <span key={i} className="contents">
                  <Breadcrumbs.Separator />
                  {i === parts.length - 1 ? (
                    <Breadcrumbs.Current>{p}</Breadcrumbs.Current>
                  ) : (
                    <Breadcrumbs.Link href={`/storage?app=${app}&prefix=${encodeURIComponent(parts.slice(0, i + 1).join("/") + "/")}`}>{p}</Breadcrumbs.Link>
                  )}
                </span>
              ))}
            </>
          )}
        </Breadcrumbs>
      </LayerCard.Secondary>
      <LayerCard.Primary className="p-0">
        {page.error && <Banner variant="error">{page.error.message}</Banner>}
        {page.loading && !page.data && (
          <div className="flex justify-center p-6">
            <Loader />
          </div>
        )}
        {page.data && prefixes.length + objects.length === 0 && <Empty size="sm" title="Empty" />}
        {prefixes.length + objects.length > 0 && (
          <div className="overflow-x-auto">
            <Table>
              <Table.Header>
                <Table.Row>
                  <Table.Head>Name</Table.Head>
                  <Table.Head>Size</Table.Head>
                  <Table.Head>Modified</Table.Head>
                  <Table.Head />
                </Table.Row>
              </Table.Header>
              <Table.Body>
                {prefixes.map((p) => (
                  <Table.Row key={p}>
                    <Table.Cell colSpan={4}>
                      <button type="button" onClick={() => go(p)} className="flex items-center gap-2 text-left font-medium text-kumo-link hover:underline">
                        <FolderIcon className="shrink-0 text-kumo-subtle" />
                        {p.slice(prefix.length)}
                      </button>
                      {prefix === "" && folders[p] && <div className="ml-6 text-xs text-kumo-subtle">{folders[p]}</div>}
                    </Table.Cell>
                  </Table.Row>
                ))}
                {objects.map((o) => (
                  <Table.Row key={o.key}>
                    <Table.Cell>
                      <span className="flex items-center gap-2 break-all">
                        <FileIcon className="shrink-0 text-kumo-subtle" />
                        {o.key.slice(prefix.length)}
                      </span>
                    </Table.Cell>
                    <Table.Cell className="whitespace-nowrap text-sm tabular-nums">{bytes(o.size)}</Table.Cell>
                    <Table.Cell title={fullDate(o.last_modified)} className="whitespace-nowrap text-sm text-kumo-subtle">
                      {ago(o.last_modified)}
                    </Table.Cell>
                    <Table.Cell>
                      <a
                        href={api.fleetObjectURL(app, o.key)}
                        aria-label={`Download ${o.key}`}
                        className="inline-flex size-8 items-center justify-center rounded-md text-kumo-default hover:bg-kumo-tint"
                      >
                        <DownloadSimpleIcon />
                      </a>
                    </Table.Cell>
                  </Table.Row>
                ))}
              </Table.Body>
            </Table>
          </div>
        )}
        {next && (
          <div className="flex justify-center border-t border-kumo-line p-3">
            <Button size="sm" onClick={async () => setMore([...more, await api.fleetList(app, prefix, next)])}>
              Load more
            </Button>
          </div>
        )}
        {prefix === "" && page.data && (
          <p className="border-t border-kumo-line px-4 py-2 text-xs text-kumo-subtle">
            <Badge variant="outline">Read-only</Badge> Changing these files by hand can break the fleet. Use the D1, R2 and Durable Objects pages, or Wrangler.
          </p>
        )}
      </LayerCard.Primary>
    </LayerCard>
  );
}
