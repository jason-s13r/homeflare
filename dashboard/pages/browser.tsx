import { Link } from "wouter";
import { Badge, Banner, Button, Empty, LayerCard, Loader, Table } from "@cloudflare/kumo";
import { ArrowClockwiseIcon, BrowserIcon } from "@phosphor-icons/react";
import { api, type BrowserInfo } from "../api";
import { ago, fullDate, useLoad } from "../lib";
import { PageHeader } from "../components/page-header";
import { WorkerLink } from "./d1";
import { StatTile } from "./worker-metrics";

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

const span = (ms: number) => {
  const s = Math.max(0, Math.round(ms / 1000));
  return s >= 60 ? `${Math.floor(s / 60)}m ${s % 60}s` : `${s}s`;
};

const reasonLabel: Record<string, string> = {
  BrowserClosed: "Closed by the Worker",
  BrowserIdleTimeout: "Idle (keep_alive)",
  BrowserExited: "Browser exited",
};

export function BrowserPage() {
  const { data, error, loading, reload } = useLoad(api.browser);
  return (
    <>
      <PageHeader
        title="Browser Rendering"
        description="Headless Chromium for Workers with a browser binding, through @cloudflare/puppeteer or @cloudflare/playwright, run by homeflare-browser. Each session is a browser of its own."
        actions={data && <Button icon={ArrowClockwiseIcon} shape="square" aria-label="Refresh" loading={loading} onClick={() => reload()} />}
      />
      {error && <Banner variant="error">{error.message}</Banner>}
      {loading && !data && <Loader />}
      {data && <BrowserBody b={data} />}
    </>
  );
}

function BrowserBody({ b }: { b: BrowserInfo }) {
  const s = b.stats;
  const now = Date.now();
  return (
    <div className="flex flex-col gap-4">
      {!b.enabled && (
        <LayerCard>
          <LayerCard.Primary>
            <Empty
              icon={<BrowserIcon size={40} className="text-kumo-inactive" />}
              title="Browser Rendering is off"
              description="Set HOMEFLARE_BROWSER=on in homeflare.env and run install.sh. Workers in workerd pools can then bind it."
            />
          </LayerCard.Primary>
        </LayerCard>
      )}
      {b.enabled && b.error && <Banner variant="error">{b.error}</Banner>}

      {b.enabled && (
        <div className="flex flex-wrap gap-3">
          <StatTile label="Service" value={b.reachable ? "Ready" : "Not answering"} />
          <StatTile label="Open browsers" value={s ? `${s.active.length} of ${s.maxConcurrentSessions}` : "—"} />
          <StatTile label="Started" value={s ? s.launched.toLocaleString() : "—"} />
          <StatTile label="Failed to start" value={s ? s.failed.toLocaleString() : "—"} />
        </div>
      )}

      <div className="grid gap-4 md:grid-cols-2">
        <Card title="Workers">
          {b.workers.length === 0 ? (
            <Empty size="sm" title="No Workers bind it" description='A Worker gets one with "browser": { "binding": "MYBROWSER" } in its config.' />
          ) : (
            <ul className="divide-y divide-kumo-line text-sm">
              {b.workers.map((w) => (
                <li key={w.app + w.binding} className="flex items-center justify-between gap-2 px-4 py-2.5">
                  <WorkerLink name={w.app} />
                  <span className="font-mono text-xs text-kumo-subtle">env.{w.binding}</span>
                </li>
              ))}
            </ul>
          )}
        </Card>
        <Card
          title="Service"
          action={
            b.enabled && (
              <Link href={`/processes/${b.service_process}`} className="text-sm text-kumo-link hover:underline">
                Output and resources
              </Link>
            )
          }
        >
          <dl className="grid grid-cols-[auto_1fr] gap-x-6 gap-y-2 p-4 text-sm">
            <dt className="text-kumo-subtle">Address</dt>
            <dd className="font-mono text-xs">{b.url || "—"}</dd>
            <dt className="text-kumo-subtle">Browsers at once</dt>
            <dd>{s?.maxConcurrentSessions ?? "—"}</dd>
            <dt className="text-kumo-subtle">Idle timeout</dt>
            <dd>A session's keep_alive: 60s unless it asks for up to 10 minutes</dd>
          </dl>
        </Card>
      </div>

      {s && (
        <Card title="Open sessions">
          {s.active.length === 0 ? (
            <Empty size="sm" title="No browsers open" />
          ) : (
            <Table>
              <Table.Header>
                <Table.Row>
                  <Table.Head>Worker</Table.Head>
                  <Table.Head>Session</Table.Head>
                  <Table.Head>Open for</Table.Head>
                  <Table.Head>Connection</Table.Head>
                  <Table.Head className="text-right">Closes if idle in</Table.Head>
                </Table.Row>
              </Table.Header>
              <Table.Body>
                {s.active.map((x) => (
                  <Table.Row key={x.sessionId}>
                    <Table.Cell className="text-sm">
                      <WorkerLink name={x.app} />
                    </Table.Cell>
                    <Table.Cell className="font-mono text-xs">{x.sessionId}</Table.Cell>
                    <Table.Cell className="text-sm tabular-nums">{span(now - x.startTime)}</Table.Cell>
                    <Table.Cell>{x.connectionId ? <Badge variant="primary">Connected</Badge> : <Badge variant="neutral">Waiting</Badge>}</Table.Cell>
                    <Table.Cell className="text-right text-sm tabular-nums">{span(x.keepAliveMs - (now - x.lastActive))}</Table.Cell>
                  </Table.Row>
                ))}
              </Table.Body>
            </Table>
          )}
        </Card>
      )}

      {s && (
        <Card title="Recent sessions">
          {s.history.length === 0 ? (
            <Empty size="sm" title="No sessions yet" />
          ) : (
            <Table>
              <Table.Header>
                <Table.Row>
                  <Table.Head>Ended</Table.Head>
                  <Table.Head>Worker</Table.Head>
                  <Table.Head className="hidden md:table-cell">Session</Table.Head>
                  <Table.Head className="text-right">Lasted</Table.Head>
                  <Table.Head>Why</Table.Head>
                </Table.Row>
              </Table.Header>
              <Table.Body>
                {s.history.map((x) => (
                  <Table.Row key={x.sessionId}>
                    <Table.Cell className="whitespace-nowrap text-sm" title={fullDate(new Date(x.endTime).toISOString())}>
                      {ago(new Date(x.endTime).toISOString())}
                    </Table.Cell>
                    <Table.Cell className="text-sm">
                      <WorkerLink name={x.app} />
                    </Table.Cell>
                    <Table.Cell className="hidden font-mono text-xs md:table-cell">{x.sessionId}</Table.Cell>
                    <Table.Cell className="text-right text-sm tabular-nums">{span(x.endTime - x.startTime)}</Table.Cell>
                    <Table.Cell className="text-sm">{reasonLabel[x.closeReasonText] ?? x.closeReasonText}</Table.Cell>
                  </Table.Row>
                ))}
              </Table.Body>
            </Table>
          )}
        </Card>
      )}
    </div>
  );
}
