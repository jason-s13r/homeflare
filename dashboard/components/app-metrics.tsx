import { useEffect, useMemo, useState } from "react";
import { Banner, Button, ChartLegend, Empty, Input, Loader, TimeseriesChart } from "@cloudflare/kumo";
import { ChartLineIcon } from "@phosphor-icons/react";
import { api, type AppMetricSeries, type ProcessKind } from "../api";
import { ago, notifyError, useLoad } from "../lib";
import { echarts, useDarkMode } from "./charts";
import { ChartCard } from "../pages/worker-metrics";

const LINES = 8; // per chart, the busiest

// The dataviz skill's validated categorical palette, in its fixed order,
// with its own steps for the dark surface.
const palette = {
  light: ["#257de0", "#f47230", "#00b894", "#f2a600", "#ee7fac", "#008a17", "#6a4ce2", "#ec4647"],
  dark: ["#338ced", "#e76624", "#00a888", "#d28e05", "#e24d8b", "#0aac23", "#9887ef", "#eb6263"],
};
const PAGE = 12; // charts before "show more"

// AppMetricsPanel: a process's own metrics, from a Prometheus endpoint it
// serves (an app's /metrics, or an exporter beside it, like
// postgres_exporter). Opt-in: nothing is scraped until a URL is set.
export function AppMetricsPanel({ kind, name }: { kind: ProcessKind; name: string }) {
  const { data, error, reload } = useLoad(() => api.appMetrics(kind, name), [kind, name]);
  const [url, setUrl] = useState("");
  const [saving, setSaving] = useState(false);
  const [q, setQ] = useState("");
  const [shown, setShown] = useState(PAGE);
  const dark = useDarkMode();
  useEffect(() => setUrl(data?.url ?? ""), [data?.url]);
  useEffect(() => {
    if (!data?.url) return;
    const t = setInterval(() => reload(), 30_000);
    return () => clearInterval(t);
  }, [data?.url, reload]);

  const save = async (next: string) => {
    setSaving(true);
    try {
      await api.setAppMetrics(kind, name, next);
      await reload();
    } catch (e) {
      notifyError(e, "Couldn't save the metrics URL");
    } finally {
      setSaving(false);
    }
  };

  // One chart a metric family, its busiest series as lines.
  const families = useMemo(() => {
    const by = new Map<string, AppMetricSeries[]>();
    for (const s of data?.series ?? []) {
      if (!s.points.length) continue;
      const f = s.family || s.name;
      if (q && !`${f} ${s.name} ${s.labels ?? ""}`.toLowerCase().includes(q.toLowerCase())) continue;
      by.set(f, [...(by.get(f) ?? []), s]);
    }
    const last = (s: AppMetricSeries) => s.points[s.points.length - 1][1];
    return [...by.entries()]
      .map(([family, list]) => ({ family, list: [...list].sort((a, b) => last(b) - last(a)) }))
      .sort((a, b) => a.family.localeCompare(b.family));
  }, [data, q]);

  if (error) return <Banner variant="error">{error.message}</Banner>;
  if (!data) return <Loader />;
  const colors = dark ? palette.dark : palette.light;
  return (
    <>
      <form
        className="flex flex-wrap items-end gap-2"
        onSubmit={(e) => {
          e.preventDefault();
          void save(url.trim());
        }}
      >
        <div className="min-w-0 flex-1">
          <Input
            label="Prometheus endpoint"
            className="w-full font-mono"
            placeholder="http://host.containers.internal:9187/metrics"
            value={url}
            onChange={(e) => setUrl(e.target.value)}
          />
        </div>
        <Button type="submit" variant="primary" loading={saving} disabled={url.trim() === (data.url ?? "")}>
          {data.url ? "Save" : "Start scraping"}
        </Button>
        {data.url && (
          <Button type="button" variant="secondary" disabled={saving} onClick={() => void save("")}>
            Stop
          </Button>
        )}
      </form>
      <p className="mt-2 text-xs text-kumo-subtle">
        Scraped every 30 seconds; the last hour is kept in memory. Counters show as rates per second. Homeflare reaches ports
        published on this machine (host.containers.internal), so publish the exporter's port, on 127.0.0.1 if you like.
      </p>

      {!data.url && (
        <Empty
          className="mt-6"
          size="sm"
          icon={<ChartLineIcon size={32} className="text-kumo-inactive" />}
          title="Not scraping"
          description="Give the URL of its /metrics, or of an exporter for it (postgres_exporter, redis_exporter, node_exporter…)."
        />
      )}
      {data.url && data.error && (
        <Banner variant="error" className="mt-4">
          Last scrape{data.last_at ? ` ${ago(new Date(data.last_at).toISOString())}` : ""} failed: {data.error}
        </Banner>
      )}
      {data.url && !data.error && data.last_at && (
        <div className="mt-4 flex flex-wrap items-center gap-3">
          <Input aria-label="Search metrics" className="w-64" placeholder="Search metrics" value={q} onChange={(e) => setQ(e.target.value)} />
          <span className="text-xs text-kumo-subtle">
            {data.series.length} series · scraped {ago(new Date(data.last_at).toISOString())}
            {data.dropped ? ` · ${data.dropped} more not kept (over 500)` : ""}
          </span>
        </div>
      )}
      {data.url && !data.error && data.series.length > 0 && families.length === 0 && (
        <p className="mt-4 text-sm text-kumo-subtle">{q ? "Nothing matches." : "Counters need a second scrape for a rate: back in 30 seconds."}</p>
      )}
      {families.slice(0, shown).map(({ family, list }) => {
        const counter = list[0].kind === "counter";
        // The busiest, colored by name so a series keeps its color when
        // the order changes.
        const lines = list.slice(0, LINES).sort((a, b) => seriesLabel(a).localeCompare(seriesLabel(b)));
        return (
          <ChartCard
            key={family}
            title={`${family}${counter ? " (per second)" : ""}`}
            legend={
              list.length > LINES ? <span className="text-xs text-kumo-subtle">The {LINES} highest of {list.length}</span> : undefined
            }
          >
            {data.help?.[family] && <p className="-mt-1 mb-2 text-xs text-kumo-subtle">{data.help[family]}</p>}
            <TimeseriesChart
              echarts={echarts}
              isDarkMode={dark}
              height={180}
              yAxisTickFormat={fmt}
              xAxisTickFormat={(t: number) => new Date(t).toLocaleTimeString(undefined, { hour: "2-digit", minute: "2-digit" })}
              data={lines.map((s, i) => ({
                name: seriesLabel(s),
                color: colors[i % colors.length],
                data: s.points.map((p) => [p[0], p[1]] as [number, number]),
              }))}
            />
            {lines.length > 1 && (
              <div className="mt-2 flex flex-wrap gap-x-4 gap-y-1">
                {lines.map((s, i) => (
                  <ChartLegend.SmallItem
                    key={s.name + (s.labels ?? "")}
                    name={seriesLabel(s)}
                    color={colors[i % colors.length]}
                    value={fmt(s.points[s.points.length - 1][1])}
                  />
                ))}
              </div>
            )}
          </ChartCard>
        );
      })}
      {families.length > shown && (
        <div className="mt-4 text-center">
          <Button variant="secondary" onClick={() => setShown((n) => n + PAGE)}>
            Show {Math.min(PAGE, families.length - shown)} more of {families.length - shown}
          </Button>
        </div>
      )}
    </>
  );
}

// seriesLabel: the labels that tell series apart, or the name.
function seriesLabel(s: AppMetricSeries) {
  let l = (s.labels ?? "").replace(/^\{|\}$/g, "");
  // One label: its value says it all (datname="immich" → immich).
  const one = /^[A-Za-z_][A-Za-z0-9_]*="((?:[^"\\]|\\.)*)"$/.exec(l);
  if (one) l = one[1];
  const suffix = s.family && s.name !== s.family ? s.name.slice(s.family.length) : "";
  return [suffix.replace(/^_/, ""), l].filter(Boolean).join(" ") || s.name;
}

function fmt(v: number) {
  const a = Math.abs(v);
  if (a >= 1e9) return `${(v / 1e9).toFixed(1)}G`;
  if (a >= 1e6) return `${(v / 1e6).toFixed(1)}M`;
  if (a >= 1e3) return `${(v / 1e3).toFixed(1)}k`;
  if (a >= 10 || a === 0) return v.toFixed(0);
  return v.toPrecision(2);
}
