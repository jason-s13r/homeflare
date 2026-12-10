import { useEffect, useState } from "react";
import { Link } from "wouter";
import { Banner, Button, Empty, Input, LayerCard, Loader, Select } from "@cloudflare/kumo";
import { ArrowClockwiseIcon, TerminalIcon } from "@phosphor-icons/react";
import { api, type LogLine } from "../api";
import { useLoad } from "../lib";

const ranges: Record<string, string> = { "15m": "Last 15 minutes", "1h": "Last hour", "6h": "Last 6 hours", "24h": "Last 24 hours" };
const rangeMs: Record<string, number> = { "15m": 15 * 60e3, "1h": 3600e3, "6h": 6 * 3600e3, "24h": 24 * 3600e3 };

type Line = LogLine & { kind: "container" | "unit"; name: string };

// Every container's and user service's output on this machine, merged
// newest first: what Podman and the journal have, not Worker events.
export function ProcessOutput({ only }: { only?: string[] } = {}) {
  const procs = useLoad(api.processes);
  const [range, setRange] = useState("1h");
  const [source, setSource] = useState("all");
  const [query, setQuery] = useState("");
  const [search, setSearch] = useState("");
  const [tick, setTick] = useState(0);
  const [lines, setLines] = useState<Line[]>();
  const [error, setError] = useState<string>();
  const [loading, setLoading] = useState(false);

  useEffect(() => {
    let stale = false;
    setLoading(true);
    setError(undefined);
    api
      .allProcessLogs({ since: Date.now() - rangeMs[range], q: search || undefined, processes: source === "all" ? only?.join(",") : source, limit: 500 })
      .then((l) => !stale && setLines(l))
      .catch((e) => !stale && setError(e instanceof Error ? e.message : String(e)))
      .finally(() => !stale && setLoading(false));
    return () => {
      stale = true;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [range, source, search, tick, only?.join(",")]);

  const list = (procs.data?.processes ?? []).filter((p) => !only || only.includes(`${p.kind}:${p.name}`));
  const counts = new Map<string, number>();
  for (const l of lines ?? []) counts.set(`${l.kind}:${l.name}`, (counts.get(`${l.kind}:${l.name}`) ?? 0) + 1);
  const busiest = [...counts].sort((a, b) => b[1] - a[1]).slice(0, 6);
  const total = lines?.length ?? 0;

  return (
    <LayerCard className="p-0">
      <LayerCard.Secondary className="flex items-center justify-between gap-3">
        <div>
          <div className="font-medium">Process output</div>
          <div className="text-sm text-kumo-subtle">Containers and systemd user services on this machine, merged newest first (up to 500 lines).</div>
        </div>
        <Button size="sm" icon={ArrowClockwiseIcon} loading={loading} onClick={() => setTick((t) => t + 1)}>
          Refresh
        </Button>
      </LayerCard.Secondary>
      <LayerCard.Primary className="p-0">
        <form
          className="flex flex-wrap items-center gap-2 border-b border-kumo-line px-4 py-3"
          onSubmit={(e) => {
            e.preventDefault();
            setSearch(query.trim());
          }}
        >
          <div className="min-w-full flex-1 sm:min-w-56">
            <Input className="w-full" aria-label="Search output" placeholder="Search output" value={query} onChange={(e) => setQuery(e.target.value)} onBlur={() => setSearch(query.trim())} />
          </div>
          <Select
            aria-label="Process"
            className="w-56"
            items={{ all: "All processes", ...Object.fromEntries(list.map((p) => [`${p.kind}:${p.name}`, `${p.kind === "unit" ? "unit" : "container"} ${p.name}`])) }}
            value={source}
            onValueChange={(v) => setSource(String(v))}
          />
          <Select aria-label="Time range" className="w-40" items={ranges} value={range} onValueChange={(v) => setRange(String(v))} />
        </form>
        {busiest.length > 1 && source === "all" && (
          <div className="border-b border-kumo-line px-4 py-2">
            <div className="mb-1 text-xs text-kumo-subtle">Loudest in these lines</div>
            <div className="flex flex-wrap gap-1.5">
              {busiest.map(([k, n]) => (
                <button key={k} type="button" onClick={() => setSource(k)} className="relative overflow-hidden rounded-full px-2.5 py-0.5 text-xs ring ring-kumo-line hover:ring-(--hf-accent)">
                  <span className="absolute inset-y-0 left-0 bg-(--hf-accent)/15" style={{ width: `${(n / total) * 100}%` }} />
                  <span className="relative font-mono">{k.split(":")[1]}</span> <span className="relative tabular-nums text-kumo-subtle">{n}</span>
                </button>
              ))}
            </div>
          </div>
        )}
        {error && <Banner variant="error">{error}</Banner>}
        {!lines && loading && (
          <div className="flex justify-center p-8">
            <Loader />
          </div>
        )}
        {lines && lines.length === 0 && <Empty size="sm" icon={<TerminalIcon size={32} className="text-kumo-inactive" />} title="No output" description="Nothing was written in this range." />}
        {lines && lines.length > 0 && (
          <div className="max-h-[70vh] overflow-auto font-mono text-xs">
            {lines.map((l, i) => (
              <div key={i} className="grid grid-cols-[auto_1fr] gap-x-3 border-b border-kumo-line/60 px-4 py-1 md:grid-cols-[9rem_12rem_1fr]">
                <span className="whitespace-nowrap text-kumo-subtle" title={new Date(l.t).toLocaleString()}>
                  {new Date(l.t).toLocaleString(undefined, { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit", second: "2-digit" })}
                </span>
                <Link href={`/processes/${l.kind}/${encodeURIComponent(l.name)}?tab=output`} className="truncate text-kumo-link hover:underline" title={l.name}>
                  {l.name}
                </Link>
                <span
                  className={`col-span-2 whitespace-pre-wrap break-all md:col-span-1 ${l.stream === "stderr" || l.stream === "error" ? "text-kumo-danger" : l.stream === "warn" ? "text-kumo-warning" : ""}`}
                >
                  {l.text}
                </span>
              </div>
            ))}
          </div>
        )}
      </LayerCard.Primary>
    </LayerCard>
  );
}
