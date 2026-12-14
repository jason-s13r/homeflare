import { bounds, custom, isCustom, presetMs, TimeRangePicker } from "../components/time-range";
import {
  Fragment,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type FormEvent,
} from "react";
import {
  Badge,
  Banner,
  Button,
  Dialog,
  DropdownMenu,
  Empty,
  Input,
  Loader,
  Select,
  Switch,
} from "@cloudflare/kumo";
import {
  ArrowClockwiseIcon,
  BookmarkSimpleIcon,
  CaretDownIcon,
  ChartLineIcon,
  LinkSimpleIcon,
  TrashIcon,
  CaretRightIcon,
  ListMagnifyingGlassIcon,
  FunnelSimpleIcon,
  MagnifyingGlassIcon,
  PlusIcon,
  XIcon,
} from "@phosphor-icons/react";
import {
  api,
  type App,
  type LogEvent,
  type LogFilter,
  type LogStats,
  type GroupField,
  groupFields,
  type TraceSpan,
} from "../api";
import { notify, notifyError, useLoad } from "../lib";
import { ChartEditor, specToQuery, chartTitle, type ChartSpec } from "../components/series-chart";
import { EventsHistogram, formatMs } from "../components/charts";
import { Section } from "./worker";

// Result: the outcome, or the response status's class.
const results: Record<string, string> = {
  all: "Any result",
  ok: "Succeeded",
  exception: "Exceptions",
  "4xx,5xx": "4xx or 5xx",
  "2xx": "2xx",
  "3xx": "3xx",
  "4xx": "4xx",
  "5xx": "5xx",
};
const types: Record<string, string> = {
  all: "Any type",
  fetch: "Requests",
  scheduled: "Cron runs",
  alarm: "Alarms",
  startup: "Startups",
};
const levels: Record<string, string> = {
  all: "Any log level",
  error: "Errors",
  warn: "Warnings and up",
  log: "Logs and up",
};
const durations: Record<string, string> = {
  "0": "Any duration",
  "10": "≥ 10 ms",
  "100": "≥ 100 ms",
  "500": "≥ 500 ms",
  "1000": "≥ 1 s",
  "5000": "≥ 5 s",
};
const sorts: Record<string, string> = { newest: "Newest first", oldest: "Oldest first", slowest: "Slowest first" };
const levelSets: Record<string, string[]> = {
  error: ["error"],
  warn: ["warn", "error"],
  log: ["log", "warn", "error"],
};
const PAGE = 50;
const MAX_LIVE = 500;

// LogsTab shows one Worker's logs, or every Worker's without app.
export function LogsTab({
  app,
  apps,
  service,
  only,
}: {
  app?: App;
  apps?: string[];
  service?: string;
  // Only these sources (Workers, or services as "@<host>"), as for a pod.
  only?: string[];
}) {
  // Every filter is in the address, so a link (or a saved filter) opens
  // the same view.
  const [init] = useState(() => new URLSearchParams(window.location.search));
  const param = (k: string, d: string) => init.get(k) ?? d;
  const [worker, setWorker] = useState(() => param("worker", "all"));
  const name = service ? `@${service}` : (app?.name ?? "");
  const [query, setQuery] = useState(() => param("q", ""));
  const [search, setSearch] = useState(query);
  const [result, setResult] = useState(() => param("outcome", "all"));
  const [type, setType] = useState(() => param("type", "all"));
  const [level, setLevel] = useState(() => param("level", "all"));
  const [minMs, setMinMs] = useState(() => param("min_ms", "0"));
  const [sort, setSort] = useState(() => param("sort", "newest"));
  // Phones show the filters on demand; wider screens always.
  const [showFilters, setShowFilters] = useState(false);
  const [adding, setAdding] = useState(false);
  // From an issue's "View its events": only events showing that issue.
  const [issue, setIssue] = useState(() => param("issue", ""));
  // The time window: a range back from now, or a zoomed-in stretch.
  const [range, setRange] = useState(() => param("range", "24h"));
  const [zoom, setZoom] = useState<{ since: number; until: number } | undefined>(() =>
    init.get("from") && init.get("to") ? { since: Number(init.get("from")), until: Number(init.get("to")) } : undefined,
  );
  const [where, setWhere] = useState<string[]>(() => init.getAll("where"));
  const [group, setGroup] = useState<GroupField | "">(() => param("group", "") as GroupField | "");
  // The view as a query string, kept in the address bar.
  const viewQuery = useMemo(() => {
    const p = new URLSearchParams();
    const set = (k: string, v: string, d: string) => v !== d && p.set(k, v);
    if (!app && !service) set("worker", worker, "all");
    set("q", search, "");
    set("outcome", result, "all");
    set("type", type, "all");
    set("level", level, "all");
    set("min_ms", minMs, "0");
    set("sort", sort, "newest");
    set("issue", issue, "");
    if (zoom) {
      p.set("from", String(zoom.since));
      p.set("to", String(zoom.until));
    } else set("range", range, "24h");
    for (const w of where) p.append("where", w);
    set("group", group, "");
    return p.toString();
  }, [app, service, worker, search, result, type, level, minMs, sort, issue, zoom, range, where, group]);
  useEffect(() => {
    const url = `${window.location.pathname}${viewQuery ? `?${viewQuery}` : ""}`;
    if (url !== window.location.pathname + window.location.search) window.history.replaceState(window.history.state, "", url);
  }, [viewQuery]);
  const applyView = (q: string) => {
    const p = new URLSearchParams(q);
    const g = (k: string, d: string) => p.get(k) ?? d;
    if (!app && !service) setWorker(g("worker", "all"));
    setQuery(g("q", ""));
    setSearch(g("q", ""));
    setResult(g("outcome", "all"));
    setType(g("type", "all"));
    setLevel(g("level", "all"));
    setMinMs(g("min_ms", "0"));
    setSort(g("sort", "newest"));
    setIssue(g("issue", ""));
    setRange(g("range", "24h"));
    setZoom(p.get("from") && p.get("to") ? { since: Number(p.get("from")), until: Number(p.get("to")) } : undefined);
    setWhere(p.getAll("where"));
    setGroup(g("group", "") as GroupField | "");
  };
  const viewPage = app ? `worker:${app.name}` : service ? `service:${service}` : only ? `sources:${[...only].sort().join(",")}` : "logs";
  const [stats, setStats] = useState<LogStats>();
  const [tick, setTick] = useState(0);
  const [live, setLive] = useState(false);
  const [events, setEvents] = useState<LogEvent[]>([]);
  const [loading, setLoading] = useState(true);
  const [more, setMore] = useState(false);
  const [error, setError] = useState<string>();
  const [open, setOpen] = useState<Set<string>>(new Set());

  const filter: LogFilter = {
    // "workers" and "services" pick every source of that kind (services'
    // logs are "@<hostname>").
    apps:
      app || service
        ? undefined
        : worker === "all"
          ? only?.join(",")
        : worker === "workers"
          ? (apps ?? []).filter((a) => !a.startsWith("@")).join(",")
          : worker === "services"
            ? (apps ?? []).filter((a) => a.startsWith("@")).join(",")
            : worker,
    q: search || undefined,
    outcome: result === "ok" || result === "exception" ? result : undefined,
    status: /xx/.test(result) ? result : undefined,
    type: type === "all" ? undefined : type,
    min_ms: minMs === "0" ? undefined : Number(minMs),
    level: level === "all" ? undefined : levelSets[level].join(","),
    issue: issue || undefined,
    where: where.length ? where : undefined,
  };
  // eslint-disable-next-line react-hooks/exhaustive-deps
  const win = useMemo(() => zoom ?? { since: Date.now() - presetMs(range), until: 0 }, [zoom, range, tick]);
  filter.since = win.since;
  const key = JSON.stringify(filter) + win.until;
  const sortKey = key + sort;

  // Newest first pages back in time; the other orders page by offset.
  const load = useCallback(
    async (next?: { before?: number; offset?: number }) => {
      setLoading(true);
      setError(undefined);
      try {
        const page = await api.logs(name, {
          ...filter,
          before: next?.before ?? (win.until || undefined),
          offset: next?.offset,
          sort: sort === "newest" ? undefined : sort,
          limit: PAGE,
        });
        setEvents((prev) => (next ? [...prev, ...page] : page));
        setMore(page.length === PAGE);
      } catch (e) {
        setError(e instanceof Error ? e.message : String(e));
      } finally {
        setLoading(false);
      }
    },
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [name, sortKey],
  );

  useEffect(() => {
    void load();
  }, [load]);

  // The histogram and group-by table, for the same filter and window.
  useEffect(() => {
    let stale = false;
    api
      .logStats(name, { ...filter, until: win.until || undefined, group: group || undefined })
      .then((s) => !stale && setStats(s))
      .catch(() => !stale && setStats(undefined));
    return () => {
      stale = true;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [name, key, group]);
  const onZoom = useCallback((since: number, until: number) => setZoom({ since, until }), []);
  // Adding field=value drops the field's other conditions; field!=value
  // adds to its other exclusions.
  const addWhere = (cond: string) =>
    setWhere((w) => {
      const [field] = cond.split(/!?=/);
      const only = !cond.startsWith(`${field}!=`);
      return [...w.filter((x) => x !== cond && !(x.split(/!?=/)[0] === field && (only || !x.startsWith(`${field}!=`)))), cond];
    });

  // Live: new events arrive over Server-Sent Events and go on top.
  const seen = useRef(new Set<string>());
  useEffect(() => {
    seen.current = new Set(events.map((e) => e.id));
  }, [events]);
  useEffect(() => {
    if (!live) return;
    const src = new EventSource(api.liveLogsURL(name, filter));
    src.onmessage = (m) => {
      const ev = JSON.parse(m.data) as LogEvent;
      if (seen.current.has(ev.id)) return;
      seen.current.add(ev.id);
      setEvents((prev) => [ev, ...prev].slice(0, MAX_LIVE));
    };
    src.onerror = () => {
      if (src.readyState === EventSource.CLOSED) {
        notifyError(new Error("The live stream closed."), "Live logs stopped");
        setLive(false);
      }
    };
    return () => src.close();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [live, name, key]);

  const submit = (e: FormEvent) => {
    e.preventDefault();
    setSearch(query.trim());
  };
  // Live adds events on top, so it reads newest first.
  const setLiveOn = (on: boolean) => {
    if (on) setSort("newest");
    setLive(on);
  };
  const setSortBy = (v: string) => {
    if (v !== "newest") setLive(false);
    setSort(v);
  };
  const narrowed = (result !== "all" ? 1 : 0) + (type !== "all" ? 1 : 0) + (level !== "all" ? 1 : 0) + (minMs !== "0" ? 1 : 0) + where.length;
  const clearAll = () => {
    setQuery("");
    setSearch("");
    setResult("all");
    setType("all");
    setLevel("all");
    setMinMs("0");
    setWhere([]);
    setIssue("");
    setZoom(undefined);
  };
  const filtered = !!(search || issue || zoom || narrowed);
  const toggle = (id: string) =>
    setOpen((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });

  return (
    <Section
      title="Logs"
      description={
        service
          ? "Requests to this service, from Caddy's access log."
          : app
            ? "Requests, cron runs and alarms, with console output and exceptions."
            : "Every Worker's requests, cron runs and alarms, newest first."
      }
      actions={
        <div className="flex items-center gap-3">
          <SavedFilters
            page={viewPage}
            query={viewQuery}
            onApply={applyView}
            chart={() => {
              // The filter, as a chart on the matching Metrics page.
              const f = new URLSearchParams();
              for (const k of ["q", "outcome", "type", "level", "min_ms"]) {
                const v = new URLSearchParams(viewQuery).get(k);
                if (v) f.set(k === "outcome" && /xx/.test(v) ? "status" : k, v);
              }
              if (!app && !service && worker !== "all" && worker !== "workers" && worker !== "services") f.append("where", `app=${worker}`);
              for (const w of where) f.append("where", w);
              return {
                page: app ? `worker:${app.name}` : service ? `service:${service}` : only ? viewPage : "analytics",
                spec: { measure: "invocations", group: group || undefined, filter: f.toString() || undefined, style: "line" } as ChartSpec,
              };
            }}
          />
          <Switch label="Live" checked={live} onCheckedChange={setLiveOn} />
          <Button
            size="sm"
            icon={ArrowClockwiseIcon}
            onClick={() => (zoom ? load() : setTick((t) => t + 1))}
            loading={loading && !live}
          >
            Refresh
          </Button>
        </div>
      }
    >
      <form onSubmit={submit} className="space-y-2 border-b border-kumo-line px-4 py-3">
        <div className="flex gap-2">
          <div className="relative min-w-0 flex-1">
            <MagnifyingGlassIcon className="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-kumo-subtle" />
            <Input
              className="w-full pl-8"
              aria-label="Search logs"
              title="Messages, exceptions, URLs, trace ids and Durable Object ids"
              placeholder="Search logs"
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              onBlur={() => setSearch(query.trim())}
            />
          </div>
          <Button
            type="button"
            variant="secondary"
            icon={FunnelSimpleIcon}
            className="md:hidden"
            aria-expanded={showFilters}
            onClick={() => setShowFilters((v) => !v)}
          >
            Filters{narrowed ? ` · ${narrowed}` : ""}
          </Button>
        </div>
        <div className="grid grid-cols-2 gap-2 md:flex md:flex-wrap">
          <TimeRangePicker
            className="w-full md:w-48"
            value={zoom ? custom(zoom.since, zoom.until) : range}
            onChange={(r) => {
              if (isCustom(r)) return setZoom(bounds(r));
              setZoom(undefined);
              setRange(r);
            }}
          />
          <Select aria-label="Sort" className="w-full md:w-36" items={sorts} value={sort} onValueChange={(v) => setSortBy(String(v))} />
          <div className={`col-span-2 grid grid-cols-2 gap-2 md:contents ${showFilters ? "" : "hidden"}`}>
            {!app && !service && apps && (
              <Select
                aria-label="Source"
                className="w-full md:w-48"
                items={{
                  all: "Workers and services",
                  workers: "All Workers",
                  services: "All services",
                  ...Object.fromEntries(apps.map((a) => [a, a.startsWith("@") ? `Service ${a.slice(1)}` : a])),
                }}
                value={worker}
                onValueChange={(v) => setWorker(String(v))}
              />
            )}
            <Select aria-label="Result" className="w-full md:w-36" items={results} value={result} onValueChange={(v) => setResult(String(v))} />
            {!service && (
              <>
                <Select aria-label="Type" className="w-full md:w-36" items={types} value={type} onValueChange={(v) => setType(String(v))} />
                <Select aria-label="Log level" className="w-full md:w-44" items={levels} value={level} onValueChange={(v) => setLevel(String(v))} />
              </>
            )}
            <Select aria-label="Duration" className="w-full md:w-36" items={durations} value={minMs} onValueChange={(v) => setMinMs(String(v))} />
            <Button type="button" variant="ghost" icon={PlusIcon} className="justify-start" onClick={() => setAdding((v) => !v)}>
              Field filter
            </Button>
          </div>
        </div>
        {adding && (
          <WhereForm
            fields={app || service ? Object.keys(groupFields).filter((f) => f !== "app") : Object.keys(groupFields)}
            onAdd={(cond) => {
              addWhere(cond);
              setAdding(false);
            }}
            onCancel={() => setAdding(false)}
          />
        )}
      </form>
      {filtered && (
        <div className="flex flex-wrap items-center gap-2 border-b border-kumo-line px-4 py-2">
          {search && (
            <Chip onRemove={() => (setQuery(""), setSearch(""))}>
              Search <span className="font-mono">“{search}”</span>
            </Chip>
          )}
          {issue && (
            <Chip onRemove={() => setIssue("")}>
              Issue <span className="font-mono">{issue}</span>
            </Chip>
          )}
          {zoom && (
            <Chip onRemove={() => setZoom(undefined)}>
              {new Date(zoom.since).toLocaleString(undefined, { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" })} –{" "}
              {new Date(zoom.until).toLocaleString(undefined, { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" })}
            </Chip>
          )}
          {result !== "all" && <Chip onRemove={() => setResult("all")}>{results[result]}</Chip>}
          {type !== "all" && <Chip onRemove={() => setType("all")}>{types[type]}</Chip>}
          {level !== "all" && <Chip onRemove={() => setLevel("all")}>Logs: {levels[level].toLowerCase()}</Chip>}
          {minMs !== "0" && <Chip onRemove={() => setMinMs("0")}>{durations[minMs]}</Chip>}
          {where.map((w) => {
            const [, f, op, v] = /^(\w+)(!?=)(.*)$/.exec(w) ?? [];
            return (
              <Chip key={w} onRemove={() => setWhere((x) => x.filter((y) => y !== w))}>
                {groupFields[f as GroupField] ?? f} {op === "!=" ? "≠" : "="} <span className="font-mono">{v}</span>
              </Chip>
            );
          })}
          <button type="button" onClick={clearAll} className="text-xs text-kumo-link hover:underline">
            Clear all
          </button>
        </div>
      )}
      {stats && (
        <div className="border-b border-kumo-line px-4 pb-2 pt-3">
          <div className="mb-1 flex flex-wrap items-center justify-between gap-2">
            <div className="text-sm text-kumo-subtle">
              <span className="font-medium tabular-nums text-kumo-default">{stats.total.events.toLocaleString()}</span> events ·{" "}
              <span className={`tabular-nums ${stats.total.errors ? "text-kumo-danger" : ""}`}>{stats.total.errors.toLocaleString()} failed</span>
              <span className="ml-2 hidden text-xs sm:inline">Drag across the chart, or tap a bar, to zoom in.</span>
            </div>
            <Select
              aria-label="Group by"
              className="w-48"
              items={{ "": "Group by…", ...groupFields }}
              value={group}
              onValueChange={(v) => setGroup(String(v) as GroupField | "")}
            />
          </div>
          <EventsHistogram buckets={stats.buckets} bucketMs={stats.bucket_ms} onZoom={onZoom} />
          {group && stats.groups && <GroupTable field={group} stats={stats} onWhere={addWhere} />}
        </div>
      )}
      {error && <Banner variant="error">{error}</Banner>}
      {events.length === 0 ? (
        loading ? (
          <div className="flex justify-center p-8">
            <Loader />
          </div>
        ) : (
          <Empty
            size="sm"
            icon={
              <ListMagnifyingGlassIcon
                size={32}
                className="text-kumo-inactive"
              />
            }
            title={
              filtered
                ? "No matching events"
                : "No logs yet"
            }
            description={
              live
                ? "Waiting for requests…"
                : "Events show up here a second or two after a request. Turn on Live to follow them as they happen."
            }
          />
        )
      ) : (
        <div className="divide-y divide-kumo-line">
          {events.map((ev) => (
            <Fragment key={ev.id}>
              <EventRow
                ev={ev}
                showApp={!app && !service}
                open={open.has(ev.id)}
                onToggle={() => toggle(ev.id)}
              />
              {open.has(ev.id) && <EventDetail ev={ev} />}
            </Fragment>
          ))}
        </div>
      )}
      {more && !live && (
        <div className="flex justify-center border-t border-kumo-line p-3">
          <Button
            size="sm"
            loading={loading}
            onClick={() =>
              load(sort === "newest" ? { before: events[events.length - 1]?.timestamp } : { offset: events.length })
            }
          >
            Load older
          </Button>
        </div>
      )}
    </Section>
  );
}

function time(ms: number) {
  const d = new Date(ms);
  return d.toLocaleString(undefined, {
    month: "short",
    day: "numeric",
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
  });
}

function duration(ms: number) {
  if (ms < 1) return "<1 ms";
  if (ms < 1000) return `${Math.round(ms)} ms`;
  return `${(ms / 1000).toFixed(2)} s`;
}

function StatusBadge({ ev }: { ev: LogEvent }) {
  if (ev.outcome === "exception") return <Badge variant="red">Error</Badge>;
  const status = ev.response?.status;
  if (status === undefined)
    return (
      <Badge variant="outline">
        {ev.outcome === "unknown" ? "No answer" : "OK"}
      </Badge>
    );
  const variant = status >= 500 ? "red" : status >= 400 ? "orange" : "green";
  return <Badge variant={variant}>{status}</Badge>;
}

function summary(ev: LogEvent) {
  if (ev.request) {
    let path = ev.request.url;
    try {
      const u = new URL(ev.request.url);
      path = u.host + u.pathname + u.search;
    } catch {
      /* keep the raw URL */
    }
    return (
      <>
        <span className="font-semibold">{ev.request.method}</span>{" "}
        <span className="break-all">{path}</span>
      </>
    );
  }
  if (ev.type === "scheduled")
    return <>Cron {ev.cron && <code className="font-mono">{ev.cron}</code>}</>;
  if (ev.type === "alarm")
    return (
      <>
        Alarm{" "}
        {ev.cell && (
          <span className="text-kumo-subtle">{ev.cell.split(":")[0]}</span>
        )}
      </>
    );
  if (ev.type === "startup")
    return (
      <>
        Startup{" "}
        {ev.cell && (
          <span className="text-kumo-subtle">{ev.cell.split(":")[0]}</span>
        )}
      </>
    );
  return <>{ev.type}</>;
}

function EventRow({
  ev,
  open,
  onToggle,
  showApp,
}: {
  ev: LogEvent;
  open: boolean;
  onToggle: () => void;
  showApp?: boolean;
}) {
  const errors =
    ev.logs.filter((l) => l.level === "error").length + ev.exceptions.length;
  const first = ev.exceptions[0]
    ? `${ev.exceptions[0].name}: ${ev.exceptions[0].message}`
    : ev.logs[0]?.message;
  return (
    <button
      type="button"
      onClick={onToggle}
      aria-expanded={open}
      className="grid w-full grid-cols-[1rem_auto_1fr] items-start gap-x-3 gap-y-1 px-4 py-2.5 text-left text-sm hover:bg-kumo-tint md:grid-cols-[1rem_9.5rem_5.5rem_1fr_auto]"
    >
      <span className="pt-0.5 text-kumo-subtle">
        {open ? <CaretDownIcon /> : <CaretRightIcon />}
      </span>
      <span className="font-mono text-xs text-kumo-subtle tabular-nums leading-5">
        {time(ev.timestamp)}
      </span>
      <span className="justify-self-end md:justify-self-start">
        <StatusBadge ev={ev} />
      </span>
      <span className="col-span-2 col-start-2 min-w-0 md:col-span-1 md:col-start-auto">
        <span className="block">
          {showApp && (
            <span className="mr-2 rounded bg-kumo-tint px-1.5 py-0.5 font-mono text-xs">
              {ev.app.startsWith("@") ? ev.app.slice(1) : ev.app}
            </span>
          )}
          {summary(ev)}
        </span>
        {first && !open && (
          <span
            className={`block truncate font-mono text-xs ${ev.exceptions.length ? "text-kumo-danger" : "text-kumo-subtle"}`}
          >
            {first}
          </span>
        )}
      </span>
      <span className="col-span-2 col-start-2 flex items-center gap-2 whitespace-nowrap text-xs text-kumo-subtle tabular-nums md:col-span-1 md:col-start-auto">
        {ev.logs.length > 0 && (
          <span>
            {ev.logs.length} log{ev.logs.length === 1 ? "" : "s"}
            {errors > 0 && (
              <span className="text-kumo-danger">
                {" "}
                · {errors} error{errors === 1 ? "" : "s"}
              </span>
            )}
          </span>
        )}
        <span>{duration(ev.duration_ms)}</span>
      </span>
    </button>
  );
}

const levelClass: Record<string, string> = {
  error: "text-kumo-danger",
  warn: "text-kumo-warning",
  debug: "text-kumo-subtle",
  log: "",
};

function EventDetail({ ev }: { ev: LogEvent }) {
  return (
    <div className="bg-kumo-tint px-4 py-3 text-sm md:pl-11">
      {ev.exceptions.map((x, i) => (
        <pre
          key={i}
          className="mb-3 whitespace-pre-wrap rounded-md border border-kumo-danger/40 bg-kumo-base p-3 font-mono text-xs text-kumo-danger"
        >
          {x.name}: {x.message}
          {x.stack && "\n" + x.stack}
        </pre>
      ))}
      {ev.logs.length > 0 ? (
        <div className="mb-3 overflow-x-auto rounded-md border border-kumo-line bg-kumo-base font-mono text-xs">
          {ev.logs.map((l, i) => (
            <div
              key={i}
              className={`grid grid-cols-[3.5rem_1fr] gap-3 px-3 py-1 ${levelClass[l.level] ?? ""}`}
            >
              <span className="uppercase opacity-70">{l.level}</span>
              <span className="whitespace-pre-wrap break-all">{l.message}</span>
            </div>
          ))}
        </div>
      ) : ev.app.startsWith("@") ? null : (
        <p className="mb-3 text-kumo-subtle">No console output.</p>
      )}
      {ev.spans && ev.spans.length > 0 && <TraceView spans={ev.spans} />}
      <dl className="grid grid-cols-[6rem_1fr] gap-x-3 gap-y-1 text-xs md:grid-cols-[8rem_1fr]">
        {ev.request && (
          <>
            <dt className="text-kumo-subtle">URL</dt>
            <dd className="break-all font-mono">{ev.request.url}</dd>
            {ev.request.client_ip && (
              <>
                <dt className="text-kumo-subtle">Client</dt>
                <dd className="font-mono">{ev.request.client_ip}</dd>
              </>
            )}
            {ev.request.headers?.["user-agent"] && (
              <>
                <dt className="text-kumo-subtle">User agent</dt>
                <dd className="break-all">
                  {ev.request.headers["user-agent"]}
                </dd>
              </>
            )}
          </>
        )}
        {ev.cell && (
          <>
            <dt className="text-kumo-subtle">Durable Object</dt>
            <dd className="break-all font-mono">{ev.cell}</dd>
          </>
        )}
        <dt className="text-kumo-subtle">Duration</dt>
        <dd>{duration(ev.duration_ms)}</dd>
        {ev.trace_id && (
          <>
            <dt className="text-kumo-subtle">Trace</dt>
            <dd className="font-mono">{ev.trace_id}</dd>
          </>
        )}
      </dl>
    </div>
  );
}

// TraceView draws an event's spans as a waterfall: each on its own row,
// indented under its parent, its bar placed in the trace's time.
function TraceView({ spans }: { spans: TraceSpan[] }) {
  const t0 = Math.min(...spans.map((s) => s.start));
  const end = Math.max(...spans.map((s) => s.start + s.duration_ms));
  const total = Math.max(end - t0, 0.001);
  const ids = new Set(spans.map((s) => s.id));
  const depth = (s: TraceSpan): number => {
    let d = 0;
    let p = s.parent;
    for (let guard = 0; p && ids.has(p) && guard < 20; guard++) {
      d++;
      p = spans.find((x) => x.id === p)?.parent;
    }
    return d;
  };
  return (
    <div className="mb-3 rounded-md border border-kumo-line bg-kumo-base text-xs">
      <div className="flex justify-between border-b border-kumo-line px-3 py-1.5 text-kumo-subtle">
        <span>Trace · {spans.length} spans</span>
        <span className="tabular-nums">{formatDuration(total)}</span>
      </div>
      <div className="py-1">
        {spans.map((s) => {
          const left = ((s.start - t0) / total) * 100;
          const width = Math.max((s.duration_ms / total) * 100, 0.4);
          const attrs = Object.entries(s.attrs ?? {})
            .map(([k, v]) => `${k}: ${v}`)
            .join("\n");
          return (
            <div
              key={s.id + s.start}
              className="grid grid-cols-[minmax(9rem,16rem)_1fr_4.5rem] items-center gap-2 px-3 py-0.5 hover:bg-kumo-tint"
              title={[s.name, s.error && `Error: ${s.error}`, attrs]
                .filter(Boolean)
                .join("\n")}
            >
              <span
                className={`truncate font-mono ${s.error ? "text-kumo-danger" : ""}`}
                style={{ paddingLeft: `${depth(s) * 0.75}rem` }}
              >
                {s.name}
              </span>
              <span className="relative h-3 rounded-sm bg-kumo-tint">
                <span
                  className={`absolute inset-y-0 rounded-sm ${s.error ? "bg-kumo-danger" : s.name.startsWith("caddy") ? "bg-kumo-inactive" : "bg-kumo-brand"}`}
                  style={{ left: `${left}%`, width: `${width}%` }}
                />
              </span>
              <span className="text-right tabular-nums text-kumo-subtle">
                {formatDuration(s.duration_ms)}
              </span>
            </div>
          );
        })}
      </div>
    </div>
  );
}

function formatDuration(ms: number) {
  if (ms < 1) return `${Math.round(ms * 1000)} µs`;
  if (ms < 1000) return `${ms < 10 ? ms.toFixed(2) : Math.round(ms)} ms`;
  return `${(ms / 1000).toFixed(2)} s`;
}

function Chip(props: { children: React.ReactNode; onRemove: () => void }) {
  return (
    <span className="inline-flex items-center gap-1 rounded-full bg-kumo-tint py-0.5 pl-2.5 pr-1 text-xs text-kumo-default ring ring-kumo-line">
      {props.children}
      <button type="button" onClick={props.onRemove} aria-label="Remove" className="rounded-full p-0.5 hover:bg-kumo-line">
        <XIcon />
      </button>
    </span>
  );
}

// GroupTable: the matching events counted by one field, busiest first. A row
// filters to (=) or excludes (≠) its value.
function GroupTable(props: { field: GroupField; stats: LogStats; onWhere: (cond: string) => void }) {
  const groups = props.stats.groups ?? [];
  const max = Math.max(1, ...groups.map((g) => g.events));
  if (!groups.length) return <div className="py-3 text-sm text-kumo-subtle">No values for {groupFields[props.field]}.</div>;
  return (
    <div className="mt-2 max-h-80 overflow-auto">
      <table className="w-full text-sm">
        <thead className="sticky top-0 bg-kumo-base text-left text-xs text-kumo-subtle">
          <tr>
            <th className="w-full py-1.5 pr-3 font-medium">{groupFields[props.field]}</th>
            <th className="py-1.5 pr-3 text-right font-medium">Events</th>
            <th className="py-1.5 pr-3 text-right font-medium">Failed</th>
            <th className="hidden py-1.5 pr-3 text-right font-medium sm:table-cell">p50</th>
            <th className="hidden py-1.5 pr-3 text-right font-medium md:table-cell">p90</th>
            <th className="hidden py-1.5 pr-3 text-right font-medium md:table-cell">p95</th>
            <th className="hidden py-1.5 pr-3 text-right font-medium sm:table-cell">p99</th>
            <th />
          </tr>
        </thead>
        <tbody>
          {groups.map((g) => (
            <tr key={g.key} className="border-t border-kumo-line">
              <td className="max-w-0 py-1.5 pr-3">
                <div className="relative">
                  <div className="absolute inset-y-0 left-0 rounded bg-(--hf-accent)/15" style={{ width: `${(g.events / max) * 100}%` }} />
                  <div className="relative truncate px-1.5 font-mono text-xs leading-6" title={g.key}>
                    {g.key || "(empty)"}
                  </div>
                </div>
              </td>
              <td className="py-1.5 pr-3 text-right tabular-nums">{g.events.toLocaleString()}</td>
              <td className={`py-1.5 pr-3 text-right tabular-nums ${g.errors ? "text-kumo-danger" : "text-kumo-subtle"}`}>{g.errors.toLocaleString()}</td>
              <td className="hidden whitespace-nowrap py-1.5 pr-3 text-right tabular-nums text-kumo-subtle sm:table-cell">{formatMs(g.p50_ms)}</td>
              <td className="hidden whitespace-nowrap py-1.5 pr-3 text-right tabular-nums text-kumo-subtle md:table-cell">{formatMs(g.p90_ms)}</td>
              <td className="hidden whitespace-nowrap py-1.5 pr-3 text-right tabular-nums text-kumo-subtle md:table-cell">{formatMs(g.p95_ms)}</td>
              <td className="hidden whitespace-nowrap py-1.5 pr-3 text-right tabular-nums text-kumo-subtle sm:table-cell">{formatMs(g.p99_ms)}</td>
              <td className="whitespace-nowrap py-1 text-right">
                <button type="button" className="rounded px-1.5 py-0.5 text-xs text-kumo-link hover:bg-kumo-tint" onClick={() => props.onWhere(`${props.field}=${g.key}`)} title="Only these">
                  =
                </button>
                <button type="button" className="rounded px-1.5 py-0.5 text-xs text-kumo-link hover:bg-kumo-tint" onClick={() => props.onWhere(`${props.field}!=${g.key}`)} title="Exclude these">
                  ≠
                </button>
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

// WhereForm adds one field condition: field is, or isn't, a value.
function WhereForm(props: { fields: string[]; onAdd: (cond: string) => void; onCancel: () => void }) {
  const [field, setField] = useState(props.fields[0]);
  const [op, setOp] = useState("=");
  const [value, setValue] = useState("");
  const add = () => value.trim() && props.onAdd(`${field}${op}${value.trim()}`);
  return (
    <div className="grid grid-cols-2 gap-2 rounded-lg bg-kumo-tint p-2 md:flex md:flex-wrap md:items-center">
      <Select
        aria-label="Field"
        className="w-full md:w-44"
        items={Object.fromEntries(props.fields.map((f) => [f, groupFields[f as GroupField]]))}
        value={field}
        onValueChange={(v) => setField(String(v))}
      />
      <Select aria-label="Operator" className="w-full md:w-28" items={{ "=": "is", "!=": "is not" }} value={op} onValueChange={(v) => setOp(String(v))} />
      <Input
        className="col-span-2 w-full md:w-56"
        aria-label="Value"
        placeholder="Value"
        value={value}
        onChange={(e) => setValue(e.target.value)}
        onKeyDown={(e) => {
          if (e.key === "Enter") {
            e.preventDefault();
            add();
          }
        }}
      />
      <div className="col-span-2 flex gap-2">
        <Button type="button" variant="primary" disabled={!value.trim()} onClick={add}>
          Add
        </Button>
        <Button type="button" variant="ghost" onClick={props.onCancel}>
          Cancel
        </Button>
      </div>
    </div>
  );
}

// SavedFilters: named filters for this page, a link to the current one, and
// the current one as a chart on the Metrics page.
function SavedFilters(props: { page: string; query: string; onApply: (q: string) => void; chart: () => { page: string; spec: ChartSpec } }) {
  const views = useLoad(() => api.views(props.page), [props.page]);
  const saved = (views.data ?? []).filter((v) => v.kind === "filter");
  const current = saved.find((v) => v.query === props.query);
  const [naming, setNaming] = useState(false);
  const [name, setName] = useState("");
  const [charting, setCharting] = useState<{ page: string; spec: ChartSpec }>();
  const save = async () => {
    try {
      await api.saveView({ kind: "filter", page: props.page, name: name.trim(), query: props.query });
      setNaming(false);
      setName("");
      views.reload();
    } catch (e) {
      notifyError(e);
    }
  };
  return (
    <>
      <DropdownMenu>
        <DropdownMenu.Trigger
          render={(p) => (
            <Button {...p} size="sm" icon={BookmarkSimpleIcon}>
              <span className="hidden sm:inline">{current ? current.name : "Saved"}</span>
            </Button>
          )}
        />
        <DropdownMenu.Content align="end" className="max-w-80">
          {saved.length === 0 && <div className="px-3 py-2 text-sm text-kumo-subtle">No saved filters yet</div>}
          {saved.map((v) => (
            <DropdownMenu.Item key={v.id} onClick={() => props.onApply(v.query)}>
              <span className={`truncate ${v.id === current?.id ? "font-semibold" : ""}`}>{v.name}</span>
            </DropdownMenu.Item>
          ))}
          <DropdownMenu.Separator />
          <DropdownMenu.Item icon={BookmarkSimpleIcon} onClick={() => setNaming(true)} disabled={!props.query || !!current}>
            Save these filters…
          </DropdownMenu.Item>
          <DropdownMenu.Item
            icon={LinkSimpleIcon}
            onClick={() =>
              navigator.clipboard
                .writeText(window.location.href)
                .then(() => notify("Link copied", "It opens this view, with these filters and time range."))
                .catch(notifyError)
            }
          >
            Copy link to this view
          </DropdownMenu.Item>
          <DropdownMenu.Item icon={ChartLineIcon} onClick={() => setCharting(props.chart())}>
            Chart these events…
          </DropdownMenu.Item>
          {current && (
            <DropdownMenu.Item
              icon={TrashIcon}
              onClick={() =>
                api
                  .deleteView(current.id)
                  .then(() => views.reload())
                  .catch(notifyError)
              }
            >
              Delete “{current.name}”
            </DropdownMenu.Item>
          )}
        </DropdownMenu.Content>
      </DropdownMenu>
      {naming && (
        <Dialog.Root open onOpenChange={(o) => !o && setNaming(false)}>
          <Dialog size="sm" className="p-6">
            <Dialog.Title className="mb-4 text-lg font-semibold">Save these filters</Dialog.Title>
            <form
              onSubmit={(e) => {
                e.preventDefault();
                if (name.trim()) void save();
              }}
            >
              <Input label="Name" autoFocus placeholder="e.g. Slow API errors" value={name} onChange={(e) => setName(e.target.value)} />
              <p className="mt-2 text-xs text-kumo-subtle">Saved for you, on this page. A saved time range stays relative, as “Last 24 hours”.</p>
              <div className="mt-6 flex justify-end gap-2">
                <Button type="button" onClick={() => setNaming(false)}>
                  Cancel
                </Button>
                <Button type="submit" variant="primary" disabled={!name.trim()}>
                  Save
                </Button>
              </div>
            </form>
          </Dialog>
        </Dialog.Root>
      )}
      {charting && (
        <ChartEditor
          initial={charting.spec}
          onClose={() => setCharting(undefined)}
          onSave={(spec) => {
            const title = spec.title?.trim() || chartTitle(spec);
            api
              .saveView({ kind: "chart", page: charting.page, name: title, query: specToQuery({ ...spec, title }) })
              .then(() => {
                setCharting(undefined);
                notify("Chart saved", "It's under “Your charts” on the Metrics page.");
              })
              .catch(notifyError);
          }}
        />
      )}
    </>
  );
}
