import { tickFormat, TimeRangePicker } from "../components/time-range";
import { TierUsage } from "../components/tier-usage";
import { useState } from "react";
import { Link } from "wouter";
import {
  Banner,
  ChartLegend,
  LayerCard,
  Table,
  TimeseriesChart,
} from "@cloudflare/kumo";
import { ArrowDownRightIcon, ArrowUpRightIcon } from "@phosphor-icons/react";
import { api, type App, type Metrics, type ProcessKind } from "../api";
import { ResourcesPanel } from "../components/process-views";
import { CustomCharts, SeriesChart, SplitControls, type ChartScope, type ChartSpec } from "../components/series-chart";
import type { GroupField } from "../api";
import { ago, useLoad, workerPath, servicePath } from "../lib";
import {
  change,
  echarts,
  formatMs,
  seriesColors,
  statusColors,
  useDarkMode,
} from "../components/charts";

export function useMetrics(app: string, range: string, sources?: string[]) {
  const key = sources?.join(",");
  return useLoad(() => (sources ? api.metricsOf(sources, range) : api.metrics(app, range)), [app, range, key]);
}

// A headline number with its change against the period before.
export function StatTile(props: {
  label: string;
  value: string;
  delta?: { text: string; up: boolean };
  goodWhenUp?: boolean;
}) {
  const d = props.delta;
  const good = d && d.up === (props.goodWhenUp ?? true);
  return (
    <LayerCard className="min-w-40 flex-1 p-4">
      <div className="text-sm text-kumo-subtle">{props.label}</div>
      <div className="mt-1 flex items-baseline gap-2">
        <span className="text-2xl font-semibold tabular-nums text-kumo-default">
          {props.value}
        </span>
        {d && (
          <span
            className={`inline-flex items-center text-sm tabular-nums ${good ? "text-kumo-success" : "text-kumo-danger"}`}
          >
            {d.up ? <ArrowUpRightIcon /> : <ArrowDownRightIcon />}
            {d.text}
          </span>
        )}
      </div>
    </LayerCard>
  );
}

export function Tiles({ m, service }: { m: Metrics; service?: boolean }) {
  const t = m.totals;
  const p = m.previous;
  const rate = (x: { errors: number; requests: number; scheduled: number }) =>
    x.requests + x.scheduled
      ? (x.errors / (x.requests + x.scheduled)) * 100
      : 0;
  // A Service has no exceptions or cron runs: its errors are 5xx responses.
  const rate5xx = (x: { status_5xx: number; requests: number }) =>
    x.requests ? (x.status_5xx / x.requests) * 100 : 0;
  if (service)
    return (
      <div className="flex flex-wrap gap-3">
        <StatTile
          label="Requests"
          value={t.requests.toLocaleString()}
          delta={change(t.requests, p.requests)}
        />
        <StatTile
          label="5xx rate"
          value={`${rate5xx(t).toFixed(1)}%`}
          delta={change(rate5xx(t), rate5xx(p))}
          goodWhenUp={false}
        />
        <StatTile
          label="Median duration"
          value={formatMs(t.p50_ms)}
          delta={change(t.p50_ms, p.p50_ms)}
          goodWhenUp={false}
        />
        <StatTile
          label="95th percentile"
          value={formatMs(t.p95_ms)}
          delta={change(t.p95_ms, p.p95_ms)}
          goodWhenUp={false}
        />
        <StatTile
          label="99th percentile"
          value={formatMs(t.p99_ms)}
          delta={change(t.p99_ms, p.p99_ms)}
          goodWhenUp={false}
        />
      </div>
    );
  return (
    <div className="flex flex-wrap gap-3">
      <StatTile
        label="Requests"
        value={t.requests.toLocaleString()}
        delta={change(t.requests, p.requests)}
      />
      <StatTile
        label="Error rate"
        value={`${rate(t).toFixed(1)}%`}
        delta={change(rate(t), rate(p))}
        goodWhenUp={false}
      />
      <StatTile
        label="Median duration"
        value={formatMs(t.p50_ms)}
        delta={change(t.p50_ms, p.p50_ms)}
        goodWhenUp={false}
      />
      <StatTile
        label="Cron runs and alarms"
        value={t.scheduled.toLocaleString()}
        delta={change(t.scheduled, p.scheduled)}
      />
    </div>
  );
}

export function ChartCard(props: {
  title: string;
  actions?: React.ReactNode;
  legend?: React.ReactNode;
  /** No padding, for a table that runs to the card's edges. */
  flush?: boolean;
  children: React.ReactNode;
}) {
  return (
    <LayerCard className="mt-4 p-0">
      <LayerCard.Secondary>
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="font-medium">{props.title}</div>
          {props.actions}
        </div>
      </LayerCard.Secondary>
      <LayerCard.Primary className={props.flush ? "p-0" : "p-3 md:p-4"}>
        {props.legend && (
          <div className="mb-2 flex flex-wrap gap-x-5 gap-y-1">
            {props.legend}
          </div>
        )}
        {props.children}
      </LayerCard.Primary>
    </LayerCard>
  );
}

type MetricsProps = {
  app?: App;
  service?: string;
  // Several Workers or services ("@<host>") together.
  sources?: string[];
  children?: (m: Metrics, range: string) => React.ReactNode;
};

// What runs it, for its CPU, memory, network and disk beside its requests.
export type ResourceSource = {
  kind: ProcessKind;
  name: string;
  members?: { kind: ProcessKind; name: string }[];
  note?: string;
  cpus?: number;
};

// chartScope: what a Metrics tab's charts cover, the page its saved charts
// belong to, and the fields worth splitting by (not the Worker, for one).
function chartScope({ app, service, sources }: MetricsProps) {
  const scope: ChartScope = { app: service ? `@${service}` : (app?.name ?? ""), sources };
  const fields = (app || service ? ["path", "status", "method", "host", "type", "outcome", "exception", "cell", "client_ip", "user_agent"] : undefined) as
    | GroupField[]
    | undefined;
  const page = app ? `worker:${app.name}` : service ? `service:${service}` : sources ? `sources:${[...sources].sort().join(",")}` : "analytics";
  return { scope, fields, page };
}

// MetricsTab charts requests (one Worker or service, several, or all of
// them without any) and what the processes behind them use, over one range.
export function MetricsTab({
  resources,
  requests = true,
  ...props
}: MetricsProps & { resources?: ResourceSource; requests?: boolean }) {
  const [range, setRange] = useState("24h");
  return (
    <>
      <div className="mb-4 flex items-center justify-between gap-3">
        <TimeRangePicker value={range} onChange={setRange} />
        <span className="text-xs text-kumo-subtle">
          {!requests ? "Sampled every 10 seconds" : props.service ? "From Caddy's access log" : props.app ? "From the Worker's logs" : props.sources ? "From their logs" : "From every Worker's and service's logs"}
        </span>
      </div>
      {requests && <RequestMetrics {...props} range={range} />}
      {requests && props.app && (
        <div className="mt-4">
          <TierUsage app={props.app.name} metrics={["requests", "d1_rows_read", "d1_rows_written", "kv_reads", "kv_writes", "kv_deletes", "kv_lists", "r2_class_a", "r2_class_b"]} />
        </div>
      )}
      {resources && (
        <>
          {requests && <h2 className="mb-3 mt-8 text-base font-semibold">Resources</h2>}
          <ResourcesPanel {...resources} range={range} />
        </>
      )}
      <CustomCharts {...chartScope(props)} range={range} />
    </>
  );
}

function RequestMetrics({
  app,
  service,
  sources,
  children,
  range,
}: MetricsProps & { range: string }) {
  const {
    data: m,
    error,
    loading,
  } = useMetrics(service ? `@${service}` : (app?.name ?? ""), range, sources);
  const dark = useDarkMode();
  const sc = statusColors(dark);
  const sum = (k: keyof Metrics["buckets"][number]) =>
    (m?.buckets ?? []).reduce((a, b) => a + (b[k] as number), 0);
  const series = (k: keyof Metrics["buckets"][number]) =>
    (m?.buckets ?? []).map((b) => [b.t, b[k] as number] as [number, number]);
  const status = [
    { name: "2xx", key: "status_2xx" as const },
    { name: "3xx", key: "status_3xx" as const },
    { name: "4xx", key: "status_4xx" as const },
    { name: "5xx", key: "status_5xx" as const },
  ];
  const { scope, fields } = chartScope({ app, service, sources });
  const [split, setSplit] = useState<Record<string, string>>({});
  const [compare, setCompare] = useState<Record<string, string>>({});
  const controls = (k: string, base: string) => (
    <SplitControls
      base={base}
      fields={fields}
      split={split[k] ?? ""}
      onSplit={(v) => setSplit({ ...split, [k]: v })}
      compare={compare[k] ?? ""}
      onCompare={(v) => setCompare({ ...compare, [k]: v })}
    />
  );
  // A card's own chart, unless it's split or compared: then the series.
  const custom = (k: string, spec: ChartSpec) =>
    split[k] || compare[k] ? <SeriesChart scope={scope} range={range} spec={{ ...spec, group: split[k] as GroupField, compare: compare[k] }} /> : undefined;
  const requestsChart = custom("requests", { measure: "requests", style: "bar" });
  const durationChart = custom("duration", { measure: "p95" });
  const exceptionsChart = custom("exceptions", { measure: "invocations", filter: "outcome=exception", style: "bar" });
  const common = {
    echarts,
    isDarkMode: dark,
    height: 240,
    xAxisTickFormat: tickFormat(range),
    loading: loading && !m,
  };

  return (
    <>
      {error && <Banner variant="error">{error.message}</Banner>}
      {m && <Tiles m={m} service={!!service} />}

      <ChartCard
        title={split.requests ? "Requests" : "Requests by status code"}
        actions={controls("requests", "By status class")}
        legend={!requestsChart && status.map((s) => (
          <ChartLegend.SmallItem
            key={s.name}
            name={s.name}
            color={sc[s.name as keyof typeof sc]}
            value={sum(s.key).toLocaleString()}
          />
        ))}
      >
        {requestsChart ?? <TimeseriesChart
          {...common}
          type="bar"
          yAxisMinInterval={1}
          data={status.map((s) => ({
            name: s.name,
            color: sc[s.name as keyof typeof sc],
            data: series(s.key),
          }))}
          ariaDescription="Requests per time slice, stacked by HTTP status class"
        />}
      </ChartCard>

      <ChartCard
        title={durationChart ? "Request duration, p95" : "Request duration"}
        actions={controls("duration", "Percentiles")}
        legend={
          !durationChart && <>
            <ChartLegend.SmallItem
              name="Median"
              color={seriesColors.p50}
              value={formatMs(m?.totals.p50_ms ?? 0)}
            />
            <ChartLegend.SmallItem name="p90" color={seriesColors.p90} value={formatMs(m?.totals.p90_ms ?? 0)} />
            <ChartLegend.SmallItem name="p95" color={seriesColors.p95} value={formatMs(m?.totals.p95_ms ?? 0)} />
            <ChartLegend.SmallItem
              name="p99"
              color={seriesColors.p99}
              value={formatMs(m?.totals.p99_ms ?? 0)}
            />
          </>
        }
      >
        {durationChart ?? <TimeseriesChart
          {...common}
          data={[
            { name: "Median", color: seriesColors.p50, data: series("p50_ms") },
            { name: "p90", color: seriesColors.p90, data: series("p90_ms") },
            { name: "p95", color: seriesColors.p95, data: series("p95_ms") },
            { name: "p99", color: seriesColors.p99, data: series("p99_ms") },
          ]}
          yAxisTickFormat={(v) => formatMs(v)}
          tooltipValueFormat={(v) => formatMs(v)}
          ariaDescription="Median, 90th, 95th and 99th percentile request duration over time"
        />}
      </ChartCard>

      {!service && (
        <ChartCard title="Exceptions" actions={controls("exceptions", "No split")}>
          {exceptionsChart ?? <TimeseriesChart
            {...common}
            type="bar"
            height={180}
            yAxisMinInterval={1}
            data={[
              {
                name: "Exceptions",
                color: seriesColors.errors,
                data: series("errors"),
              },
            ]}
            ariaDescription="Invocations that threw, over time"
          />}
        </ChartCard>
      )}
      {m && (
        <TopTables
          m={m}
          multi={!app && !service}
          logs={(q, worker, errors) => {
            const p = new URLSearchParams({ q });
            if (errors) p.set("outcome", "exception");
            if (service) return servicePath(service, "logs", p.toString());
            if (app) return workerPath(app.name, "logs", p.toString());
            p.set("worker", worker);
            return `/logs?${p}`;
          }}
        />
      )}
      {m && children?.(m, range)}
    </>
  );
}

// The busiest paths and the most frequent exceptions, each linking to the
// matching logs.
function TopTables({
  m,
  multi,
  logs,
}: {
  m: Metrics;
  multi: boolean;
  logs: (q: string, worker: string, errors?: boolean) => string;
}) {
  const paths = m.paths ?? [];
  const exceptions = m.exceptions ?? [];
  const link = "font-mono text-sm text-kumo-link hover:underline";
  return (
    <div className="grid gap-4 lg:grid-cols-2">
      <ChartCard title="Top paths" flush>
        {paths.length === 0 ? (
          <p className="p-4 text-sm text-kumo-subtle">No requests in this range.</p>
        ) : (
          <Table>
            <Table.Header>
              <Table.Row>
                <Table.Head>Path</Table.Head>
                <Table.Head className="text-right">Requests</Table.Head>
                <Table.Head className="text-right">4xx</Table.Head>
                <Table.Head className="text-right">5xx</Table.Head>
                <Table.Head className="text-right">Median</Table.Head>
              </Table.Row>
            </Table.Header>
            <Table.Body>
              {paths.map((p) => (
                <Table.Row key={p.app + p.path}>
                  <Table.Cell className="max-w-72">
                    {p.path === "(other)" ? (
                      <span className="text-sm text-kumo-subtle">Other paths</span>
                    ) : (
                      <Link href={logs(p.path, p.app)} className={`${link} block truncate`} title={p.path}>
                        {p.path}
                      </Link>
                    )}
                    {multi && <div className="text-xs text-kumo-subtle">{p.app}</div>}
                  </Table.Cell>
                  <Table.Cell className="text-right tabular-nums">{p.requests.toLocaleString()}</Table.Cell>
                  <Table.Cell className="text-right tabular-nums">{p.status_4xx.toLocaleString()}</Table.Cell>
                  <Table.Cell className={`text-right tabular-nums ${p.status_5xx ? "text-kumo-danger" : ""}`}>
                    {p.status_5xx.toLocaleString()}
                  </Table.Cell>
                  <Table.Cell className="whitespace-nowrap text-right tabular-nums">{formatMs(p.p50_ms)}</Table.Cell>
                </Table.Row>
              ))}
            </Table.Body>
          </Table>
        )}
      </ChartCard>
      <ChartCard title="Top exceptions" flush>
        {exceptions.length === 0 ? (
          <p className="p-4 text-sm text-kumo-subtle">No exceptions in this range.</p>
        ) : (
          <ul className="divide-y divide-kumo-line">
            {exceptions.map((e) => (
              <li key={e.app + e.name + e.message} className="flex items-start justify-between gap-3 px-4 py-2.5">
                <div className="min-w-0">
                  {e.name === "(other)" ? (
                    <span className="text-sm text-kumo-subtle">Other exceptions</span>
                  ) : (
                    <Link href={logs(e.message || e.name, e.app, true)} className={link}>
                      {e.name}
                    </Link>
                  )}
                  {e.message && <div className="break-words text-sm text-kumo-default">{e.message}</div>}
                  <div className="text-xs text-kumo-subtle">
                    {multi && `${e.app} · `}last {ago(new Date(e.last_seen).toISOString())}
                  </div>
                </div>
                <span className="shrink-0 tabular-nums text-kumo-danger">×{e.count.toLocaleString()}</span>
              </li>
            ))}
          </ul>
        )}
      </ChartCard>
    </div>
  );
}
