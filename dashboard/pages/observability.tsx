import { Link, useLocation, useSearch } from "wouter";
import { ProcessOutput } from "./process-output";
import {
  Badge,
  Banner,
  Empty,
  LayerCard,
  Loader,
  Table,
  Tabs,
} from "@cloudflare/kumo";
import { HammerIcon } from "@phosphor-icons/react";
import { api } from "../api";
import { ago, fullDate, servicePath, useLoad, workerPath } from "../lib";
import { formatBytes } from "../components/process-views";
import { formatMs } from "../components/charts";
import { PageHeader } from "../components/page-header";
import { LogsTab } from "./worker-logs";
import { MetricsTab } from "./worker-metrics";
import { BuildStatusBadge } from "./worker-builds";

// Homeflare-wide observability: every Worker's logs and analytics, and
// every git build.

export function AllLogsPage() {
  const apps = useLoad(api.apps);
  const svcs = useLoad(api.services);
  const search = useSearch();
  const [, navigate] = useLocation();
  const view = new URLSearchParams(search).get("view") === "output" ? "output" : "requests";
  return (
    <>
      <PageHeader
        title="Logs"
        description="Requests to every Worker and service, and the output of every container and systemd service on this machine."
      />
      <Tabs
        variant="underline"
        value={view}
        onValueChange={(v) => navigate(v === "output" ? "/logs?view=output" : "/logs")}
        tabs={[
          { value: "requests", label: "Requests" },
          { value: "output", label: "Process output" },
        ]}
      />
      <div className="mt-4">
        {view === "requests" ? (
          <LogsTab
            apps={[
              ...(apps.data ?? []).filter((a) => a.current).map((a) => a.name),
              ...(svcs.data?.services ?? []).map((s) => `@${s.name}`),
            ]}
          />
        ) : (
          <ProcessOutput />
        )}
      </div>
    </>
  );
}

export function AnalyticsPage() {
  const host = useLoad(api.processes);
  return (
    <>
      <PageHeader
        title="Analytics"
        description="Every Worker and service together, each one on its own below, and what this machine's processes use."
      />
      <MetricsTab resources={{ kind: "host", name: "host", cpus: host.data?.host.info?.cpus, note: "This machine, sampled every 10 seconds" }}>
        {(m) => {
          const rows = Object.entries(m.apps ?? {}).sort(
            (a, b) => b[1].requests - a[1].requests,
          );
          return (
            <LayerCard className="mt-4 p-0">
              <LayerCard.Secondary className="font-medium">
                By Worker and service
              </LayerCard.Secondary>
              {rows.length === 0 ? (
                <p className="p-4 text-sm text-kumo-subtle">
                  No events in this range.
                </p>
              ) : (
                <Table>
                  <Table.Header>
                    <Table.Row>
                      <Table.Head>Source</Table.Head>
                      <Table.Head className="text-right">Requests</Table.Head>
                      <Table.Head className="text-right">Errors</Table.Head>
                      <Table.Head className="hidden text-right md:table-cell">
                        5xx
                      </Table.Head>
                      <Table.Head className="hidden text-right md:table-cell">
                        Median
                      </Table.Head>
                      <Table.Head className="hidden text-right lg:table-cell">p95</Table.Head>
                      <Table.Head className="hidden text-right md:table-cell">
                        p99
                      </Table.Head>
                      <Table.Head className="hidden text-right md:table-cell">
                        Cron and alarms
                      </Table.Head>
                    </Table.Row>
                  </Table.Header>
                  <Table.Body>
                    {rows.map(([app, t]) => (
                      <Table.Row key={app}>
                        <Table.Cell>
                          <Link
                            href={app.startsWith("@") ? servicePath(app.slice(1), "metrics") : workerPath(app, "metrics")}
                            className="font-medium text-kumo-link hover:underline"
                          >
                            {app.startsWith("@") ? app.slice(1) : app}
                          </Link>
                          <span className="ml-2 text-xs text-kumo-subtle">{app.startsWith("@") ? "service" : "Worker"}</span>
                        </Table.Cell>
                        <Table.Cell className="text-right tabular-nums">
                          {t.requests.toLocaleString()}
                        </Table.Cell>
                        <Table.Cell
                          className={`text-right tabular-nums ${t.errors ? "text-kumo-danger" : ""}`}
                        >
                          {t.errors.toLocaleString()}
                        </Table.Cell>
                        <Table.Cell className="hidden text-right tabular-nums md:table-cell">
                          {t.status_5xx.toLocaleString()}
                        </Table.Cell>
                        <Table.Cell className="hidden text-right tabular-nums md:table-cell">
                          {formatMs(t.p50_ms)}
                        </Table.Cell>
                        <Table.Cell className="hidden text-right tabular-nums lg:table-cell">{formatMs(t.p95_ms)}</Table.Cell>
                        <Table.Cell className="hidden text-right tabular-nums md:table-cell">
                          {formatMs(t.p99_ms)}
                        </Table.Cell>
                        <Table.Cell className="hidden text-right tabular-nums md:table-cell">
                          {t.scheduled.toLocaleString()}
                        </Table.Cell>
                      </Table.Row>
                    ))}
                  </Table.Body>
                </Table>
              )}
            </LayerCard>
          );
        }}
      </MetricsTab>
      <MachineCard />
    </>
  );
}

// What the machine's processes use right now: the busiest by CPU and by
// memory, from the resource sampler.
function MachineCard() {
  const { data } = useLoad(api.processes);
  if (!data?.sampling) return null;
  const ps = data.processes.filter((p) => p.sample);
  const top = (by: (p: (typeof ps)[number]) => number) => [...ps].sort((a, b) => by(b) - by(a)).slice(0, 6);
  const cpu = top((p) => p.sample!.cpu);
  const mem = top((p) => p.sample!.mem);
  const maxCpu = Math.max(1, ...cpu.map((p) => p.sample!.cpu));
  const maxMem = Math.max(1, ...mem.map((p) => p.sample!.mem));
  const h = data.host.sample;
  const list = (rows: typeof ps, val: (p: (typeof ps)[number]) => number, max: number, fmt: (n: number) => string) => (
    <div className="space-y-1.5">
      {rows.map((p) => (
        <Link key={p.key} href={`/processes/${p.kind}/${encodeURIComponent(p.name)}?tab=resources`} className="group block">
          <div className="flex justify-between gap-2 text-sm">
            <span className="truncate font-mono text-xs group-hover:underline">{p.name}</span>
            <span className="shrink-0 tabular-nums text-kumo-subtle">{fmt(val(p))}</span>
          </div>
          <div className="mt-0.5 h-1.5 rounded-full bg-kumo-tint">
            <div className="h-full rounded-full bg-(--hf-accent)" style={{ width: `${(val(p) / max) * 100}%` }} />
          </div>
        </Link>
      ))}
    </div>
  );
  return (
    <LayerCard className="mt-4">
      <LayerCard.Secondary className="flex items-center justify-between">
        <span className="font-medium">This machine</span>
        {h && (
          <span className="text-sm text-kumo-subtle">
            CPU {Math.round(h.cpu)}% · memory {formatBytes(h.mem)}
            {h.mem_limit > 0 ? ` of ${formatBytes(h.mem_limit)}` : ""}
          </span>
        )}
      </LayerCard.Secondary>
      <LayerCard.Primary className="grid gap-6 p-4 md:grid-cols-2">
        <div>
          <div className="mb-2 text-sm text-kumo-subtle">Busiest by CPU (percent of a core)</div>
          {list(cpu, (p) => p.sample!.cpu, maxCpu, (n) => `${n.toFixed(1)}%`)}
        </div>
        <div>
          <div className="mb-2 text-sm text-kumo-subtle">Biggest by memory</div>
          {list(mem, (p) => p.sample!.mem, maxMem, formatBytes)}
        </div>
      </LayerCard.Primary>
    </LayerCard>
  );
}

const triggerLabel: Record<string, string> = {
  push: "Push",
  poll: "New commit",
  manual: "Manual",
};

export function AllBuildsPage() {
  const builds = useLoad(api.allBuilds);
  return (
    <>
      <PageHeader
        title="Builds"
        description="Git builds across every Worker, newest first. Open one in its Worker's Deployments tab for the log."
      />
      {builds.error && <Banner variant="error">{builds.error.message}</Banner>}
      {!builds.data && !builds.error && <Loader />}
      {builds.data && builds.data.length === 0 && (
        <LayerCard>
          <LayerCard.Primary>
            <Empty
              icon={<HammerIcon size={40} className="text-kumo-inactive" />}
              title="No builds yet"
              description="Connect a Worker to a git repository from Create, or its Deployments tab."
            />
          </LayerCard.Primary>
        </LayerCard>
      )}
      {builds.data && builds.data.length > 0 && (
        <LayerCard className="p-0">
          <Table>
            <Table.Header>
              <Table.Row>
                <Table.Head>Status</Table.Head>
                <Table.Head>Worker</Table.Head>
                <Table.Head>Commit</Table.Head>
                <Table.Head className="hidden md:table-cell">
                  Trigger
                </Table.Head>
                <Table.Head className="hidden md:table-cell">
                  Started
                </Table.Head>
              </Table.Row>
            </Table.Header>
            <Table.Body>
              {builds.data.map((b) => (
                <Table.Row key={b.id}>
                  <Table.Cell>
                    <BuildStatusBadge status={b.status} />
                  </Table.Cell>
                  <Table.Cell>
                    <Link
                      href={workerPath(b.app, "deployments")}
                      className="font-medium text-kumo-link hover:underline"
                    >
                      {b.app}
                    </Link>
                  </Table.Cell>
                  <Table.Cell className="max-w-0 md:max-w-md">
                    <span className="flex min-w-0 items-center gap-2 text-sm">
                      <code className="shrink-0 font-mono">
                        {b.commit ? b.commit.slice(0, 7) : "—"}
                      </code>
                      <span className="truncate">{b.message}</span>
                    </span>
                    <span className="text-xs text-kumo-subtle">
                      <Badge variant="outline">{b.branch}</Badge>
                    </span>
                  </Table.Cell>
                  <Table.Cell className="hidden md:table-cell">
                    {triggerLabel[b.trigger] ?? b.trigger}
                  </Table.Cell>
                  <Table.Cell
                    className="hidden text-sm md:table-cell"
                    title={fullDate(b.started_on ?? b.created_on)}
                  >
                    {ago(b.started_on ?? b.created_on)}
                  </Table.Cell>
                </Table.Row>
              ))}
            </Table.Body>
          </Table>
        </LayerCard>
      )}
    </>
  );
}
