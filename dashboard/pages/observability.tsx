import { Link } from "wouter";
import {
  Badge,
  Banner,
  Empty,
  LayerCard,
  Loader,
  Table,
} from "@cloudflare/kumo";
import { HammerIcon } from "@phosphor-icons/react";
import { api } from "../api";
import { ago, fullDate, useLoad, workerPath } from "../lib";
import { formatMs } from "../components/charts";
import { PageHeader } from "../components/page-header";
import { LogsTab } from "./worker-logs";
import { MetricsTab } from "./worker-metrics";
import { BuildStatusBadge } from "./worker-builds";

// Homeflare-wide observability: every Worker's logs and analytics, and
// every git build.

export function AllLogsPage() {
  const apps = useLoad(api.apps);
  return (
    <>
      <PageHeader
        title="Logs"
        description="Requests, cron runs and alarms from every Worker, with their console output and exceptions."
      />
      <LogsTab
        apps={(apps.data ?? []).filter((a) => a.current).map((a) => a.name)}
      />
    </>
  );
}

export function AnalyticsPage() {
  return (
    <>
      <PageHeader
        title="Analytics"
        description="Every Worker together, and each one on its own below."
      />
      <MetricsTab>
        {(m) => {
          const rows = Object.entries(m.apps ?? {}).sort(
            (a, b) => b[1].requests - a[1].requests,
          );
          return (
            <LayerCard className="mt-4 p-0">
              <LayerCard.Secondary className="font-medium">
                By Worker
              </LayerCard.Secondary>
              {rows.length === 0 ? (
                <p className="p-4 text-sm text-kumo-subtle">
                  No events in this range.
                </p>
              ) : (
                <Table>
                  <Table.Header>
                    <Table.Row>
                      <Table.Head>Worker</Table.Head>
                      <Table.Head className="text-right">Requests</Table.Head>
                      <Table.Head className="text-right">Errors</Table.Head>
                      <Table.Head className="hidden text-right md:table-cell">
                        5xx
                      </Table.Head>
                      <Table.Head className="hidden text-right md:table-cell">
                        Median
                      </Table.Head>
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
                            href={workerPath(app, "metrics")}
                            className="font-medium text-kumo-link hover:underline"
                          >
                            {app}
                          </Link>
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
    </>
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
