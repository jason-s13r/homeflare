import { useEffect, useMemo, useRef, useState } from "react";
import {
  Banner,
  Button,
  ChartLegend,
  Empty,
  Input,
  Loader,
  Select,
  Switch,
  TimeseriesChart,
} from "@cloudflare/kumo";
import { ArrowClockwiseIcon, TerminalWindowIcon } from "@phosphor-icons/react";
import {
  api,
  type LogLine,
  type ProcessKind,
  type ResourceSample,
  type ResourceSeries,
} from "../api";
import { notifyError, useLoad } from "../lib";
import { echarts, useDarkMode } from "./charts";
import { ChartCard, StatTile } from "../pages/worker-metrics";
import { Section } from "../pages/worker";

// Two-series colors, checked with the dataviz palette validator.
const blue = "#4290F0";
const pink = "#E8649D";

export function formatBytes(n: number, perSecond = false) {
  if (n < 0) return "—";
  const units = ["B", "KB", "MB", "GB", "TB"];
  let i = 0;
  while (n >= 1024 && i < units.length - 1) {
    n /= 1024;
    i++;
  }
  const v = i === 0 ? Math.round(n) : n < 10 ? n.toFixed(1) : Math.round(n);
  return `${v} ${units[i]}${perSecond ? "/s" : ""}`;
}

export function formatCPU(pct: number) {
  if (pct < 0) return "—";
  if (pct > 0 && pct < 0.1) return "<0.1%";
  return `${pct < 10 ? pct.toFixed(1) : Math.round(pct)}%`;
}

const resourceRanges = {
  "15m": "Last 15 minutes",
  "1h": "Last hour",
  "24h": "Last 24 hours",
  "7d": "Last 7 days",
};

function tick(range: string) {
  return (t: number) => {
    const d = new Date(t);
    return range === "7d"
      ? d.toLocaleDateString(undefined, { weekday: "short", day: "numeric" })
      : d.toLocaleTimeString(undefined, { hour: "2-digit", minute: "2-digit" });
  };
}

// ResourcesPanel charts a process's CPU, memory, network and disk use, as
// Homeflare sampled them (every 10 seconds; minute averages and peaks
// further back).
export function ResourcesPanel({
  kind,
  name,
  cpus,
  note,
  members,
  range: fixed,
}: {
  kind: ProcessKind;
  name: string;
  cpus?: number; // for the machine: CPU is shown as a share of all cores
  note?: string;
  // Several processes summed, as for a pod: kind and name then only label it.
  members?: { kind: ProcessKind; name: string }[];
  // Set by a page that picks the range itself (the Metrics tab).
  range?: string;
}) {
  const [own, setRange] = useState("1h");
  const range = fixed ?? own;
  const memberKey = members?.map((m) => `${m.kind}:${m.name}`).join(",");
  const { data, error, loading, reload } = useLoad(
    () =>
      members
        ? Promise.all(members.map((m) => api.processResources(m.kind, m.name, range).catch(() => undefined))).then(sumSeries)
        : api.processResources(kind, name, range),
    [kind, name, range, memberKey],
  );
  // Keep the short ranges moving.
  useEffect(() => {
    if (range !== "15m" && range !== "1h") return;
    const t = setInterval(() => reload(), 15_000);
    return () => clearInterval(t);
  }, [range, reload]);
  const dark = useDarkMode();
  const samples = data?.samples ?? [];
  const last = samples[samples.length - 1];
  const share = (v: number) => (cpus && v >= 0 ? v / cpus : v);
  const s = (get: (x: ResourceSample) => number) =>
    samples.map((x) => [x.t, get(x)] as [number, number]);
  const tracked = (get: (x: ResourceSample) => number) =>
    samples.length > 0 && samples.some((x) => get(x) >= 0);
  // Peaks differ from averages only where samples were rolled up.
  const rolled = samples.some(
    (x) =>
      (x.cpu_max !== undefined && x.cpu_max > x.cpu + 0.05) ||
      (x.mem_max !== undefined && x.mem_max > x.mem),
  );
  const peak = (get: (x: ResourceSample) => number) =>
    samples.reduce((m, x) => Math.max(m, get(x)), -1);
  const common = {
    echarts,
    isDarkMode: dark,
    height: 200,
    xAxisTickFormat: tick(range),
    loading: loading && !data,
  };

  return (
    <>
      <div className="mb-4 flex items-center justify-between gap-3">
        {!fixed && (
          <Select
            aria-label="Time range"
            className="w-44"
            items={resourceRanges}
            value={range}
            onValueChange={(v) => setRange(String(v))}
          />
        )}
        <span className="text-xs text-kumo-subtle">
          {note ??
            (kind === "container"
              ? "Sampled from Podman every 10 seconds"
              : kind === "unit"
                ? "Sampled from systemd every 10 seconds"
                : "Sampled every 10 seconds")}
        </span>
      </div>
      {error && <Banner variant="error">{error.message}</Banner>}
      {data && samples.length === 0 && (
        <Banner variant="default">
          Nothing sampled in this range yet. Homeflare samples running processes
          every 10 seconds; stopped ones have no data.
        </Banner>
      )}
      {last && (
        <div className="flex flex-wrap gap-3">
          <StatTile
            label={cpus ? `CPU (${cpus} cores)` : "CPU"}
            value={formatCPU(share(last.cpu))}
          />
          <StatTile
            label="Memory"
            value={
              last.mem < 0
                ? "—"
                : formatBytes(last.mem) +
                  (cpus && last.mem_limit > 0
                    ? ` of ${formatBytes(last.mem_limit)}`
                    : "")
            }
          />
          {kind !== "host" && (
            <StatTile
              label="Network in / out"
              value={
                last.net_rx < 0
                  ? "—"
                  : `${formatBytes(last.net_rx, true)} / ${formatBytes(last.net_tx, true)}`
              }
            />
          )}
          {last.pids >= 0 && (
            <StatTile label="Processes" value={String(last.pids)} />
          )}
        </div>
      )}

      {samples.length > 0 && (
        <>
          <ChartCard
            title={
              cpus ? "CPU, share of all cores" : "CPU, percent of one core"
            }
            legend={
              <>
                <ChartLegend.SmallItem
                  name="Average"
                  color={blue}
                  value={formatCPU(
                    share(
                      samples.reduce((a, x) => a + Math.max(x.cpu, 0), 0) /
                        samples.length,
                    ),
                  )}
                />
                <ChartLegend.SmallItem
                  name="Peak"
                  color={pink}
                  value={formatCPU(
                    share(peak((x) => Math.max(x.cpu, x.cpu_max ?? -1))),
                  )}
                />
              </>
            }
          >
            <TimeseriesChart
              {...common}
              data={[
                {
                  name: "Average",
                  color: blue,
                  data: s((x) => share(x.cpu)),
                },
                ...(rolled
                  ? [
                      {
                        name: "Peak",
                        color: pink,
                        data: s((x) => share(x.cpu_max ?? x.cpu)),
                      },
                    ]
                  : []),
              ]}
              yAxisTickFormat={(v) => formatCPU(v)}
              tooltipValueFormat={(v) => formatCPU(v)}
              ariaDescription="CPU use over time"
            />
          </ChartCard>

          <ChartCard
            title="Memory"
            legend={
              <>
                <ChartLegend.SmallItem
                  name="In use"
                  color={blue}
                  value={formatBytes(last?.mem ?? -1)}
                />
                <ChartLegend.SmallItem
                  name="Peak"
                  color={pink}
                  value={formatBytes(
                    peak((x) => Math.max(x.mem, x.mem_max ?? -1)),
                  )}
                />
              </>
            }
          >
            {tracked((x) => x.mem) ? (
              <TimeseriesChart
                {...common}
                data={[
                  { name: "In use", color: blue, data: s((x) => x.mem) },
                  ...(rolled
                    ? [
                        {
                          name: "Peak",
                          color: pink,
                          data: s((x) => x.mem_max ?? x.mem),
                        },
                      ]
                    : []),
                ]}
                yAxisTickFormat={(v) => formatBytes(v)}
                tooltipValueFormat={(v) => formatBytes(v)}
                ariaDescription="Memory in use over time"
              />
            ) : (
              <NotTracked what="memory" kind={kind} />
            )}
          </ChartCard>

          {kind !== "host" && (
            <div className="grid gap-x-4 lg:grid-cols-2">
              <ChartCard
                title="Network"
                legend={
                  tracked((x) => x.net_rx) && (
                    <>
                      <ChartLegend.SmallItem name="In" color={blue} value="" />
                      <ChartLegend.SmallItem name="Out" color={pink} value="" />
                    </>
                  )
                }
              >
                {tracked((x) => x.net_rx) ? (
                  <TimeseriesChart
                    {...common}
                    height={160}
                    data={[
                      { name: "In", color: blue, data: s((x) => x.net_rx) },
                      { name: "Out", color: pink, data: s((x) => x.net_tx) },
                    ]}
                    yAxisTickFormat={(v) => formatBytes(v, true)}
                    tooltipValueFormat={(v) => formatBytes(v, true)}
                    ariaDescription="Network traffic in and out over time"
                  />
                ) : (
                  <NotTracked what="network" kind={kind} />
                )}
              </ChartCard>
              <ChartCard
                title="Disk"
                legend={
                  tracked((x) => x.disk_r) && (
                    <>
                      <ChartLegend.SmallItem
                        name="Read"
                        color={blue}
                        value=""
                      />
                      <ChartLegend.SmallItem
                        name="Write"
                        color={pink}
                        value=""
                      />
                    </>
                  )
                }
              >
                {tracked((x) => x.disk_r) ? (
                  <TimeseriesChart
                    {...common}
                    height={160}
                    data={[
                      { name: "Read", color: blue, data: s((x) => x.disk_r) },
                      { name: "Write", color: pink, data: s((x) => x.disk_w) },
                    ]}
                    yAxisTickFormat={(v) => formatBytes(v, true)}
                    tooltipValueFormat={(v) => formatBytes(v, true)}
                    ariaDescription="Disk reads and writes over time"
                  />
                ) : (
                  <NotTracked what="disk" kind={kind} />
                )}
              </ChartCard>
            </div>
          )}
        </>
      )}
    </>
  );
}

function NotTracked({ what, kind }: { what: string; kind: ProcessKind }) {
  return (
    <p className="py-6 text-center text-sm text-kumo-subtle">
      {kind === "unit"
        ? what === "network"
          ? "systemd counts a unit's traffic only with IPAccounting=yes in its [Service] section."
          : `systemd isn't tracking this unit's ${what} use (its accounting is off).`
        : kind === "host"
          ? `The machine's ${what} use isn't sampled here.`
          : `Podman doesn't report this container's ${what} use.`}
    </p>
  );
}

const MAX_LINES = 3000;

const streamClass: Record<string, string> = {
  stderr: "text-kumo-warning",
  error: "text-kumo-danger",
  warn: "text-kumo-warning",
  debug: "text-kumo-subtle",
};

// OutputPanel shows what a process writes: a container's stdout and stderr
// (Podman's logs), or a unit's journal.
export function OutputPanel({
  kind,
  name,
  title = "Output",
  description,
}: {
  kind: "container" | "unit";
  name: string;
  title?: string;
  description?: string;
}) {
  const [lines, setLines] = useState<LogLine[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string>();
  const [live, setLive] = useState(false);
  const [query, setQuery] = useState("");
  const [onlyErrors, setOnlyErrors] = useState("all");
  const [more, setMore] = useState(true);
  const box = useRef<HTMLDivElement>(null);
  const stick = useRef(true);

  const load = async (until?: number) => {
    setLoading(true);
    try {
      const got = await api.processLogs(kind, name, 300, until);
      setError(undefined);
      if (until) {
        setLines((prev) => [...got, ...prev]);
        setMore(got.length >= 300);
      } else {
        setLines(got);
        setMore(got.length >= 300);
        stick.current = true;
      }
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setLoading(false);
    }
  };
  useEffect(() => {
    void load();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [kind, name]);

  useEffect(() => {
    if (!live) return;
    const src = new EventSource(api.processLiveURL(kind, name));
    src.onmessage = (m) => {
      const l = JSON.parse(m.data) as LogLine;
      setLines((prev) => [...prev, l].slice(-MAX_LINES));
    };
    src.addEventListener("end", (m) => {
      const msg = JSON.parse((m as MessageEvent).data).message as string;
      if (msg !== "ended") notifyError(new Error(msg), "Live output stopped");
      setLive(false);
    });
    src.onerror = () => {
      if (src.readyState === EventSource.CLOSED) setLive(false);
    };
    return () => src.close();
  }, [live, kind, name]);

  // Follow the end while the reader is there.
  useEffect(() => {
    const el = box.current;
    if (el && stick.current) el.scrollTop = el.scrollHeight;
  }, [lines]);

  const q = query.trim().toLowerCase();
  const shown = useMemo(
    () =>
      lines.filter(
        (l) =>
          (onlyErrors === "all" ||
            l.stream === "stderr" ||
            l.stream === "error" ||
            l.stream === "warn") &&
          (!q || l.text.toLowerCase().includes(q)),
      ),
    [lines, q, onlyErrors],
  );

  return (
    <Section
      title={title}
      description={
        description ??
        (kind === "container"
          ? "What the container writes to stdout and stderr, from Podman."
          : "The unit's journal, from systemd.")
      }
      actions={
        <div className="flex items-center gap-3">
          <Switch label="Live" checked={live} onCheckedChange={setLive} />
          <Button
            size="sm"
            icon={ArrowClockwiseIcon}
            onClick={() => load()}
            loading={loading && !live}
          >
            Refresh
          </Button>
        </div>
      }
    >
      <div className="flex flex-wrap items-center gap-2 border-b border-kumo-line px-4 py-3">
        <div className="min-w-full flex-1 sm:min-w-64">
          <Input
            className="w-full"
            aria-label="Filter output"
            placeholder="Filter lines"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
          />
        </div>
        <Select
          aria-label="Lines"
          className="w-44"
          items={{
            all: "All lines",
            errors:
              kind === "container" ? "stderr only" : "Warnings and errors",
          }}
          value={onlyErrors}
          onValueChange={(v) => setOnlyErrors(String(v))}
        />
      </div>
      {error && (
        <div className="p-4">
          <Banner variant="error">{error}</Banner>
        </div>
      )}
      {!error && lines.length === 0 ? (
        loading ? (
          <div className="flex justify-center p-8">
            <Loader />
          </div>
        ) : (
          <Empty
            size="sm"
            icon={
              <TerminalWindowIcon size={32} className="text-kumo-inactive" />
            }
            title="No output yet"
            description={
              live
                ? "Waiting for output…"
                : "Turn on Live to follow it as it's written."
            }
          />
        )
      ) : (
        <div
          ref={box}
          onScroll={(e) => {
            const el = e.currentTarget;
            stick.current =
              el.scrollHeight - el.scrollTop - el.clientHeight < 40;
          }}
          className="max-h-[34rem] overflow-auto bg-kumo-tint py-2 font-mono text-xs leading-5"
        >
          {more && !q && onlyErrors === "all" && lines.length > 0 && (
            <div className="px-4 pb-2">
              <button
                type="button"
                className="text-kumo-link hover:underline"
                onClick={() => {
                  stick.current = false;
                  void load(lines[0].t - 1);
                }}
              >
                Load earlier lines
              </button>
            </div>
          )}
          {shown.map((l, i) => (
            <div
              key={i}
              className={`grid grid-cols-[auto_1fr] gap-3 px-4 hover:bg-kumo-base ${streamClass[l.stream] ?? "text-kumo-default"}`}
            >
              <time
                className="select-none whitespace-nowrap text-kumo-subtle"
                dateTime={new Date(l.t).toISOString()}
                title={new Date(l.t).toLocaleString()}
              >
                {new Date(l.t).toLocaleString(undefined, {
                  month: "short",
                  day: "numeric",
                  hour: "2-digit",
                  minute: "2-digit",
                  second: "2-digit",
                })}
              </time>
              <span className="whitespace-pre-wrap break-all">{l.text}</span>
            </div>
          ))}
          {shown.length === 0 && (
            <p className="px-4 py-4 text-kumo-subtle">No lines match.</p>
          )}
        </div>
      )}
    </Section>
  );
}

// sumSeries adds processes' samples taken at the same time (the sampler
// reads them all together), each counter only where it's tracked.
function sumSeries(list: (ResourceSeries | undefined)[]): ResourceSeries {
  const ok = list.filter((x): x is ResourceSeries => !!x);
  const byT = new Map<number, ResourceSample>();
  const keys = ["cpu", "mem", "mem_limit", "net_rx", "net_tx", "disk_r", "disk_w", "pids", "cpu_max", "mem_max"] as const;
  for (const s of ok)
    for (const x of s.samples) {
      const t = byT.get(x.t) ?? { t: x.t, cpu: -1, mem: -1, mem_limit: -1, net_rx: -1, net_tx: -1, disk_r: -1, disk_w: -1, pids: -1 };
      for (const k of keys) {
        const v = x[k];
        if (v === undefined || v < 0) continue;
        t[k] = Math.max(0, t[k] ?? 0) + v;
      }
      byT.set(x.t, t);
    }
  const samples = [...byT.values()].sort((a, b) => a.t - b.t);
  return { since: ok[0]?.since ?? 0, until: ok[0]?.until ?? 0, step_ms: ok[0]?.step_ms ?? 0, samples };
}
