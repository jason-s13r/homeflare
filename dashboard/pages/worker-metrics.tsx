import { useState } from "react";
import {
  Banner,
  ChartLegend,
  LayerCard,
  Select,
  TimeseriesChart,
} from "@cloudflare/kumo";
import { ArrowDownRightIcon, ArrowUpRightIcon } from "@phosphor-icons/react";
import { api, type App, type Metrics } from "../api";
import { useLoad } from "../lib";
import {
  change,
  echarts,
  formatMs,
  seriesColors,
  statusColors,
  useDarkMode,
} from "../components/charts";

export const ranges = {
  "1h": "Last hour",
  "24h": "Last 24 hours",
  "7d": "Last 7 days",
};

export function useMetrics(app: string, range: string) {
  return useLoad(() => api.metrics(app, range), [app, range]);
}

function tickFormat(range: string) {
  return (t: number) => {
    const d = new Date(t);
    return range === "7d"
      ? d.toLocaleDateString(undefined, { weekday: "short", day: "numeric" })
      : d.toLocaleTimeString(undefined, { hour: "2-digit", minute: "2-digit" });
  };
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
  legend?: React.ReactNode;
  children: React.ReactNode;
}) {
  return (
    <LayerCard className="mt-4 p-0">
      <LayerCard.Secondary>
        <div className="font-medium">{props.title}</div>
      </LayerCard.Secondary>
      <LayerCard.Primary className="p-3 md:p-4">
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

// MetricsTab charts one Worker, or every Worker without app.
export function MetricsTab({
  app,
  service,
  children,
}: {
  app?: App;
  service?: string;
  children?: (m: Metrics, range: string) => React.ReactNode;
}) {
  const [range, setRange] = useState("24h");
  const {
    data: m,
    error,
    loading,
  } = useMetrics(service ? `@${service}` : (app?.name ?? ""), range);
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
  const common = {
    echarts,
    isDarkMode: dark,
    height: 240,
    xAxisTickFormat: tickFormat(range),
    loading: loading && !m,
  };

  return (
    <>
      <div className="mb-4 flex items-center justify-between gap-3">
        <Select
          aria-label="Time range"
          className="w-44"
          items={ranges}
          value={range}
          onValueChange={(v) => setRange(String(v))}
        />
        <span className="text-xs text-kumo-subtle">
          {service
            ? "From Caddy's access log"
            : app
              ? "From the Worker's logs"
              : "From every Worker's logs"}
        </span>
      </div>
      {error && <Banner variant="error">{error.message}</Banner>}
      {m && <Tiles m={m} service={!!service} />}

      <ChartCard
        title="Requests by status code"
        legend={status.map((s) => (
          <ChartLegend.SmallItem
            key={s.name}
            name={s.name}
            color={sc[s.name as keyof typeof sc]}
            value={sum(s.key).toLocaleString()}
          />
        ))}
      >
        <TimeseriesChart
          {...common}
          type="bar"
          yAxisMinInterval={1}
          data={status.map((s) => ({
            name: s.name,
            color: sc[s.name as keyof typeof sc],
            data: series(s.key),
          }))}
          ariaDescription="Requests per time slice, stacked by HTTP status class"
        />
      </ChartCard>

      <ChartCard
        title="Request duration"
        legend={
          <>
            <ChartLegend.SmallItem
              name="Median"
              color={seriesColors.p50}
              value={formatMs(m?.totals.p50_ms ?? 0)}
            />
            <ChartLegend.SmallItem
              name="99th percentile"
              color={seriesColors.p99}
              value={formatMs(m?.totals.p99_ms ?? 0)}
            />
          </>
        }
      >
        <TimeseriesChart
          {...common}
          data={[
            { name: "Median", color: seriesColors.p50, data: series("p50_ms") },
            {
              name: "99th percentile",
              color: seriesColors.p99,
              data: series("p99_ms"),
            },
          ]}
          yAxisTickFormat={(v) => formatMs(v)}
          tooltipValueFormat={(v) => formatMs(v)}
          ariaDescription="Median and 99th percentile request duration over time"
        />
      </ChartCard>

      {!service && (
        <ChartCard title="Exceptions">
          <TimeseriesChart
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
          />
        </ChartCard>
      )}
      {m && children?.(m, range)}
    </>
  );
}
