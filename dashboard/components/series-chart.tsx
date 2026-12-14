import { useMemo, useState } from "react";
import { Banner, Button, ChartLegend, ChartPalette, Dialog, DropdownMenu, Input, LayerCard, Select, TimeseriesChart } from "@cloudflare/kumo";
import { ChartLineIcon, DotsThreeIcon, PencilSimpleIcon, PlusIcon, TrashIcon, XIcon } from "@phosphor-icons/react";
import {
  api,
  groupFields,
  measures,
  type GroupField,
  type Measure,
  type Process,
  type ProcessKind,
  type ResourceSeries,
  type SavedView,
  type SeriesLine,
} from "../api";
import { echarts, formatMs, useDarkMode } from "./charts";
import { formatBytes } from "./process-views";
import { tickFormat } from "./time-range";
import { notifyError, useLoad } from "../lib";

/** Where a chart's events come from: a Worker, "@<host>" for a service, "" for all, or several. */
export type ChartScope = { app: string; sources?: string[] };

export const resourceMetrics = {
  cpu: "CPU (% of a core)",
  mem: "Memory",
  net_rx: "Network in",
  net_tx: "Network out",
  disk_r: "Disk reads",
  disk_w: "Disk writes",
  pids: "Processes and threads",
} as const;
type ResourceMetric = keyof typeof resourceMetrics;

/**
 * ChartSpec is what one chart shows, kept as a query string so a saved chart
 * is a link's worth of text: from the logs, a measure of the events matching
 * the Logs filters (filter), split by a field into its top groups and an
 * earlier period to compare; or a resource of some processes.
 */
export type ChartSpec = {
  title?: string;
  source?: "events" | "resources";
  measure?: Measure;
  group?: GroupField | "";
  top?: number;
  compare?: string; // previous | 1d | 7d
  style?: "line" | "bar";
  filter?: string; // q=…&status=…&method=…&where=…
  metric?: ResourceMetric;
  procs?: string[]; // kind:name
};

const filterKeys = ["q", "status", "method", "outcome", "type", "level", "min_ms", "where"];

export function specToQuery(s: ChartSpec) {
  const p = new URLSearchParams();
  if (s.title) p.set("title", s.title);
  if (s.source === "resources") {
    p.set("source", "resources");
    if (s.metric) p.set("metric", s.metric);
    for (const x of s.procs ?? []) p.append("proc", x);
    return p.toString();
  }
  p.set("measure", s.measure ?? "requests");
  if (s.group) p.set("group", s.group);
  if (s.top) p.set("top", String(s.top));
  if (s.compare) p.set("compare", s.compare);
  if (s.style) p.set("style", s.style);
  const q = p.toString();
  return s.filter ? `${q}&${s.filter}` : q;
}

export function queryToSpec(q: string): ChartSpec {
  const p = new URLSearchParams(q);
  const f = new URLSearchParams();
  for (const [k, v] of p) if (filterKeys.includes(k)) f.append(k, v);
  return {
    title: p.get("title") ?? undefined,
    source: p.get("source") === "resources" ? "resources" : "events",
    measure: (p.get("measure") as Measure) ?? "requests",
    group: (p.get("group") as GroupField) ?? "",
    top: Number(p.get("top")) || undefined,
    compare: p.get("compare") ?? undefined,
    style: (p.get("style") as "line" | "bar") ?? undefined,
    filter: f.toString() || undefined,
    metric: (p.get("metric") as ResourceMetric) ?? undefined,
    procs: p.getAll("proc"),
  };
}

// The server's query: the spec without what only the page uses.
function serverQuery(s: ChartSpec) {
  const p = new URLSearchParams(specToQuery(s));
  p.delete("title");
  p.delete("style");
  return p.toString();
}

const additive = (m: Measure) => m === "requests" || m === "invocations" || m === "errors" || m === "scheduled";

export function measureFormat(m: Measure) {
  if (m === "error_rate") return (v: number) => `${v.toFixed(1)}%`;
  if (!additive(m)) return (v: number) => formatMs(v);
  return (v: number) => Math.round(v).toLocaleString();
}

export const compareLabels: Record<string, string> = {
  "": "No comparison",
  previous: "Previous period",
  "1d": "A day earlier",
  "7d": "A week earlier",
};

const otherColor = (dark: boolean) => (dark ? "#8a8984" : "#8f8f8f");
const compareColor = (dark: boolean) => (dark ? "#5e5d59" : "#b5b5b5");

function lineName(group: GroupField | undefined, key: string) {
  if (key === "(none)") return `No ${group ? groupFields[group].toLowerCase() : "value"}`;
  if (key === "(other)") return "Other";
  if (group === "app" && key.startsWith("@")) return `Service ${key.slice(1)}`;
  return key;
}

/** SeriesChart draws one spec over range, with its legend. */
export function SeriesChart({ scope, range, spec, height = 240 }: { scope: ChartScope; range: string; spec: ChartSpec; height?: number }) {
  if (spec.source === "resources") return <ResourceChart range={range} spec={spec} height={height} />;
  return <EventChart scope={scope} range={range} spec={spec} height={height} />;
}

function EventChart({ scope, range, spec, height }: { scope: ChartScope; range: string; spec: ChartSpec; height: number }) {
  const q = serverQuery(spec);
  const { data, error, loading } = useLoad(() => api.metricSeries(scope.app, range, q, scope.sources), [scope.app, scope.sources?.join(","), range, q]);
  const dark = useDarkMode();
  const measure = spec.measure ?? "requests";
  const fmt = measureFormat(measure);
  const lines = useMemo(() => {
    if (!data) return [];
    // A duration or rate of no events isn't 0: leave those buckets out.
    const at = (l: SeriesLine) =>
      l.points.map((v, i) => [data.since + i * data.bucket_ms, v] as [number, number]).filter((_, i) => additive(measure) || l.counts[i] > 0);
    const out = data.lines.map((l, i) => ({
      key: l.key,
      name: data.group_by ? lineName(data.group_by, l.key) : measures[measure],
      color: ChartPalette.categorical(i, dark),
      total: l.total,
      data: at(l),
    }));
    if (data.other) out.push({ key: "(other)", name: "Other", color: otherColor(dark), total: data.other.total, data: at(data.other) });
    if (data.compare)
      out.push({ key: "(compare)", name: compareLabels[spec.compare ?? ""] ?? "Earlier", color: compareColor(dark), total: data.compare.total, data: at(data.compare) });
    return out;
  }, [data, dark, measure, spec.compare]);
  // Stacked bars only add up for counts, split and not compared.
  const bars = (spec.style ?? "line") === "bar" && additive(measure) && !data?.compare;
  return (
    <>
      {error && <Banner variant="error">{error.message}</Banner>}
      {lines.length > 0 && (lines.length > 1 || data?.group_by) && (
        <div className="mb-2 flex flex-wrap gap-x-5 gap-y-1">
          {lines.map((l) => (
            <span key={l.key} className="max-w-64 truncate" title={l.name}>
              <ChartLegend.SmallItem name={l.name} color={l.color} value={fmt(l.total)} />
            </span>
          ))}
        </div>
      )}
      {data && data.lines.length === 0 && !data.other ? (
        <p className="py-8 text-center text-sm text-kumo-subtle">Nothing matches in this range.</p>
      ) : (
        <TimeseriesChart
          echarts={echarts}
          isDarkMode={dark}
          height={height}
          type={bars ? "bar" : "line"}
          loading={loading && !data}
          xAxisTickFormat={tickFormat(range)}
          yAxisTickFormat={measure === "error_rate" || !additive(measure) ? fmt : undefined}
          yAxisMinInterval={additive(measure) ? 1 : undefined}
          tooltipValueFormat={fmt}
          data={lines.map((l) => ({ name: l.name, color: l.color, data: l.data }))}
          ariaDescription={`${measures[measure]}${data?.group_by ? ` by ${groupFields[data.group_by].toLowerCase()}` : ""} over time`}
        />
      )}
    </>
  );
}

function ResourceChart({ range, spec, height }: { range: string; spec: ChartSpec; height: number }) {
  const procs = spec.procs ?? [];
  const metric = spec.metric ?? "cpu";
  const { data, error, loading } = useLoad(
    () =>
      Promise.all(
        procs.map((p) => {
          const [kind, ...rest] = p.split(":");
          return api.processResources(kind as ProcessKind, rest.join(":"), range).catch(() => undefined as ResourceSeries | undefined);
        }),
      ),
    [procs.join(","), range],
  );
  const dark = useDarkMode();
  const fmt =
    metric === "cpu"
      ? (v: number) => `${v.toFixed(1)}%`
      : metric === "mem"
        ? (v: number) => formatBytes(v)
        : metric === "pids"
          ? (v: number) => Math.round(v).toLocaleString()
          : (v: number) => formatBytes(v, true);
  const lines = (data ?? []).map((s, i) => {
    const pts = (s?.samples ?? []).filter((x) => x[metric] >= 0).map((x) => [x.t, x[metric]] as [number, number]);
    return { name: procs[i].split(":").slice(1).join(":"), color: ChartPalette.categorical(i, dark), data: pts, last: pts.at(-1)?.[1] ?? 0 };
  });
  if (!procs.length) return <p className="py-8 text-center text-sm text-kumo-subtle">Pick processes to chart in Edit.</p>;
  return (
    <>
      {error && <Banner variant="error">{error.message}</Banner>}
      <div className="mb-2 flex flex-wrap gap-x-5 gap-y-1">
        {lines.map((l) => (
          <ChartLegend.SmallItem key={l.name} name={l.name} color={l.color} value={fmt(l.last)} />
        ))}
      </div>
      <TimeseriesChart
        echarts={echarts}
        isDarkMode={dark}
        height={height}
        loading={loading && !data}
        xAxisTickFormat={tickFormat(range)}
        yAxisTickFormat={fmt}
        tooltipValueFormat={fmt}
        data={lines}
        ariaDescription={`${resourceMetrics[metric]} of ${lines.map((l) => l.name).join(", ")} over time`}
      />
    </>
  );
}

/** SplitControls: split a chart by a field and compare it with an earlier period. */
export function SplitControls(props: {
  split: string;
  onSplit: (v: string) => void;
  compare: string;
  onCompare: (v: string) => void;
  // The chart's own split, shown first (as "Status class").
  base?: string;
  fields?: GroupField[];
}) {
  const fields = props.fields ?? (Object.keys(groupFields) as GroupField[]);
  return (
    <div className="flex flex-wrap gap-2">
      <Select
        aria-label="Split by"
        className="w-44"
        items={{ "": props.base ?? "No split", ...Object.fromEntries(fields.map((f) => [f, `By ${groupFields[f].toLowerCase()}`])) }}
        value={props.split}
        onValueChange={(v) => props.onSplit(String(v))}
      />
      <Select aria-label="Compare with" className="w-40" items={compareLabels} value={props.compare} onValueChange={(v) => props.onCompare(String(v))} />
    </div>
  );
}

/** CustomCharts: the charts a user saved on a page, and a way to add more. */
export function CustomCharts({ page, scope, range, fields }: { page: string; scope: ChartScope; range: string; fields?: GroupField[] }) {
  const views = useLoad(() => api.views(page), [page]);
  const charts = (views.data ?? []).filter((v) => v.kind === "chart");
  const [editing, setEditing] = useState<{ view?: SavedView; spec: ChartSpec }>();
  const save = async (spec: ChartSpec) => {
    const name = spec.title?.trim() || chartTitle(spec);
    try {
      if (editing?.view) await api.deleteView(editing.view.id);
      await api.saveView({ kind: "chart", page, name, query: specToQuery({ ...spec, title: name }) });
      setEditing(undefined);
      views.reload();
    } catch (e) {
      notifyError(e);
    }
  };
  return (
    <div className="mt-8">
      <div className="mb-3 flex items-center justify-between gap-3">
        <h2 className="text-base font-semibold">Your charts</h2>
        <Button size="sm" icon={PlusIcon} onClick={() => setEditing({ spec: { measure: "requests", style: "line" } })}>
          Add chart
        </Button>
      </div>
      {views.error && <Banner variant="error">{views.error.message}</Banner>}
      {views.data && charts.length === 0 && (
        <p className="text-sm text-kumo-subtle">
          Chart any measure of the logs, such as p95 duration by path, or errors by status, filtered and compared with an earlier period, or the CPU or
          memory of processes side by side. Charts you add stay on this page.
        </p>
      )}
      <div className="grid gap-4 lg:grid-cols-2">
        {charts.map((v) => {
          const spec = queryToSpec(v.query);
          return (
            <LayerCard key={v.id} className="p-0">
              <LayerCard.Secondary>
                <div className="flex w-full items-center justify-between gap-2">
                  <div className="min-w-0 truncate font-medium" title={v.name}>
                    {v.name}
                  </div>
                  <DropdownMenu>
                    <DropdownMenu.Trigger render={(p) => <Button {...p} size="sm" variant="ghost" shape="square" icon={DotsThreeIcon} aria-label={`${v.name}: actions`} />} />
                    <DropdownMenu.Content align="end">
                      <DropdownMenu.Item icon={PencilSimpleIcon} onClick={() => setEditing({ view: v, spec })}>
                        Edit
                      </DropdownMenu.Item>
                      <DropdownMenu.Item
                        icon={TrashIcon}
                        onClick={() =>
                          api
                            .deleteView(v.id)
                            .then(() => views.reload())
                            .catch(notifyError)
                        }
                      >
                        Remove
                      </DropdownMenu.Item>
                    </DropdownMenu.Content>
                  </DropdownMenu>
                </div>
              </LayerCard.Secondary>
              <LayerCard.Primary className="p-3 md:p-4">
                <SeriesChart scope={scope} range={range} spec={spec} height={200} />
              </LayerCard.Primary>
            </LayerCard>
          );
        })}
      </div>
      {editing && <ChartEditor initial={editing.spec} fields={fields} onSave={save} onClose={() => setEditing(undefined)} />}
    </div>
  );
}

export function chartTitle(s: ChartSpec) {
  if (s.source === "resources") return `${resourceMetrics[s.metric ?? "cpu"]} by process`;
  const m = measures[s.measure ?? "requests"];
  return s.group ? `${m} by ${groupFields[s.group].toLowerCase()}` : m;
}

const statuses = { "": "Any status", "2xx": "2xx", "3xx": "3xx", "4xx": "4xx", "5xx": "5xx", "4xx,5xx": "4xx and 5xx" };
const methods = { "": "Any method", GET: "GET", POST: "POST", PUT: "PUT", PATCH: "PATCH", DELETE: "DELETE" };

/** ChartEditor: pick what a chart shows. */
export function ChartEditor({ initial, fields, onSave, onClose }: { initial: ChartSpec; fields?: GroupField[]; onSave: (s: ChartSpec) => void; onClose: () => void }) {
  const [s, setS] = useState<ChartSpec>(initial);
  const f = new URLSearchParams(s.filter ?? "");
  const setF = (k: string, v: string) => {
    const n = new URLSearchParams(s.filter ?? "");
    if (v) n.set(k, v);
    else n.delete(k);
    setS({ ...s, filter: n.toString() || undefined });
  };
  const where = f.getAll("where");
  const [wf, setWf] = useState<GroupField>("path");
  const [wop, setWop] = useState("=");
  const [wv, setWv] = useState("");
  const addWhere = () => {
    if (!wv.trim()) return;
    const n = new URLSearchParams(s.filter ?? "");
    n.append("where", `${wf}${wop === "≠" ? "!=" : "="}${wv.trim()}`);
    setS({ ...s, filter: n.toString() });
    setWv("");
  };
  const removeWhere = (w: string) => {
    const n = new URLSearchParams(s.filter ?? "");
    n.delete("where");
    for (const x of where) if (x !== w) n.append("where", x);
    setS({ ...s, filter: n.toString() || undefined });
  };
  const fieldList = fields ?? (Object.keys(groupFields) as GroupField[]);
  const procs = useLoad(() => (s.source === "resources" ? api.processes().then((l) => l.processes) : Promise.resolve([] as Process[])), [s.source]);
  const res = s.source === "resources";
  return (
    <Dialog.Root open onOpenChange={(o) => !o && onClose()}>
      <Dialog size="lg" className="max-h-[90vh] overflow-y-auto p-6">
        <Dialog.Title className="mb-4 flex items-center gap-2 text-lg font-semibold">
          <ChartLineIcon /> {initial.title ? "Edit chart" : "Add a chart"}
        </Dialog.Title>
        <div className="grid gap-3 sm:grid-cols-2">
          <Input label="Title" placeholder={chartTitle(s)} value={s.title ?? ""} onChange={(e) => setS({ ...s, title: e.target.value })} className="sm:col-span-2" />
          <Select
            className="w-full"
            label="From"
            items={{ events: "Logs: requests and invocations", resources: "Resources: CPU, memory, network" }}
            value={s.source ?? "events"}
            onValueChange={(v) => setS({ ...s, source: v as ChartSpec["source"] })}
          />
          {res ? (
            <Select className="w-full" label="Measure" items={resourceMetrics} value={s.metric ?? "cpu"} onValueChange={(v) => setS({ ...s, metric: v as ResourceMetric })} />
          ) : (
            <Select className="w-full" label="Measure" items={measures} value={s.measure ?? "requests"} onValueChange={(v) => setS({ ...s, measure: v as Measure })} />
          )}
          {!res && (
            <>
              <Select
                className="w-full"
                label="Split by"
                items={{ "": "Nothing: one line", ...Object.fromEntries(fieldList.map((x) => [x, groupFields[x]])) }}
                value={s.group ?? ""}
                onValueChange={(v) => setS({ ...s, group: v as GroupField })}
              />
              <Select
                className="w-full"
                label="Lines"
                items={{ "3": "Top 3, the rest as Other", "5": "Top 5, the rest as Other", "8": "Top 8, the rest as Other", "10": "Top 10, the rest as Other" }}
                value={String(s.top ?? 5)}
                onValueChange={(v) => setS({ ...s, top: Number(v) })}
                disabled={!s.group}
              />
              <Select className="w-full" label="Compare with" items={compareLabels} value={s.compare ?? ""} onValueChange={(v) => setS({ ...s, compare: String(v) || undefined })} />
              <Select
                className="w-full"
                label="Style"
                items={{ line: "Lines", bar: "Stacked bars (counts only)" }}
                value={s.style ?? "line"}
                onValueChange={(v) => setS({ ...s, style: v as "line" | "bar" })}
              />
              <div className="mt-2 text-sm font-medium sm:col-span-2">Only events that match</div>
              <Input label="Text" placeholder="In URLs, messages or exceptions" value={f.get("q") ?? ""} onChange={(e) => setF("q", e.target.value)} />
              <Select className="w-full" label="Status" items={statuses} value={f.get("status") ?? ""} onValueChange={(v) => setF("status", String(v))} />
              <Select className="w-full" label="Method" items={methods} value={f.get("method") ?? ""} onValueChange={(v) => setF("method", String(v))} />
              <Select
                className="w-full"
                label="Result"
                items={{ "": "Any result", ok: "Succeeded", exception: "Threw an exception" }}
                value={f.get("outcome") ?? ""}
                onValueChange={(v) => setF("outcome", String(v))}
              />
              <div className="sm:col-span-2">
                <div className="mb-1 text-sm">Field conditions</div>
                {where.length > 0 && (
                  <div className="mb-2 flex flex-wrap gap-2">
                    {where.map((w) => (
                      <span key={w} className="inline-flex items-center gap-1 rounded-full bg-kumo-tint px-2 py-0.5 font-mono text-xs">
                        {w}
                        <button type="button" aria-label={`Remove ${w}`} onClick={() => removeWhere(w)}>
                          <XIcon />
                        </button>
                      </span>
                    ))}
                  </div>
                )}
                <div className="flex flex-wrap gap-2">
                  <Select aria-label="Field" className="w-40" items={Object.fromEntries(fieldList.map((x) => [x, groupFields[x]]))} value={wf} onValueChange={(v) => setWf(v as GroupField)} />
                  <Select aria-label="Operator" className="w-16" items={{ "=": "=", "≠": "≠" }} value={wop} onValueChange={(v) => setWop(String(v))} />
                  <Input aria-label="Value" className="min-w-0 flex-1" placeholder="Value" value={wv} onChange={(e) => setWv(e.target.value)} onKeyDown={(e) => e.key === "Enter" && (e.preventDefault(), addWhere())} />
                  <Button variant="secondary" onClick={addWhere}>
                    Add
                  </Button>
                </div>
              </div>
            </>
          )}
          {res && (
            <div className="sm:col-span-2">
              <div className="mb-1 text-sm">Processes, one line each</div>
              <div className="max-h-64 space-y-1 overflow-y-auto rounded-lg border border-kumo-line p-2">
                {(procs.data ?? [])
                  .filter((p) => p.kind === "container" || p.kind === "unit")
                  .map((p) => {
                    const k = `${p.kind}:${p.name}`;
                    const on = (s.procs ?? []).includes(k);
                    return (
                      <label key={k} className="flex items-center gap-2 text-sm">
                        <input
                          type="checkbox"
                          checked={on}
                          onChange={() => setS({ ...s, procs: on ? (s.procs ?? []).filter((x) => x !== k) : [...(s.procs ?? []), k] })}
                        />
                        <span className="font-mono">{p.name}</span>
                        <span className="text-xs text-kumo-subtle">{p.kind}</span>
                      </label>
                    );
                  })}
                {procs.loading && <div className="text-sm text-kumo-subtle">Loading processes…</div>}
              </div>
            </div>
          )}
        </div>
        <div className="mt-6 flex justify-end gap-2">
          <Button onClick={onClose}>Cancel</Button>
          <Button variant="primary" onClick={() => onSave(s)} disabled={res && !(s.procs ?? []).length}>
            Save chart
          </Button>
        </div>
      </Dialog>
    </Dialog.Root>
  );
}
