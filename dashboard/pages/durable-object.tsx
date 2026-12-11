import { TierUsage } from "../components/tier-usage";
import { useEffect, useState, type FormEvent } from "react";
import { useLocation, useSearch } from "wouter";
import { Banner, Breadcrumbs, Button, ClipboardText, Empty, Input, LayerCard, Loader, Select, Table, Tabs, Textarea } from "@cloudflare/kumo";
import { CaretLeftIcon, CaretRightIcon, CubeIcon, DatabaseIcon, KeyIcon, PlayIcon, TableIcon } from "@phosphor-icons/react";
import { api, type DOInvocation, type DOQueryResult } from "../api";
import { ago, fullDate, useLoad } from "../lib";
import { bytes } from "./r2";
import { PageHeader } from "../components/page-header";
import { PoolTag } from "../components/pool-tag";
import { ResultTable, useAccountId, WorkerLink } from "./d1";

// One Durable Object class: its objects, what they've been asked, and (in a
// workerd pool) what each one stores.

const PAGE = 50;
const ranges: Record<string, string> = { "1": "Last hour", "24": "Last 24 hours", "168": "Last 7 days", "720": "Last 30 days" };
const quote = (name: string) => `"${name.replaceAll('"', '""')}"`;
const ms = (v: number) => (v >= 1000 ? `${(v / 1000).toFixed(2)} s` : `${v.toFixed(1)} ms`);

export function DurableObjectPage({ id }: { id: string }) {
  const acct = useAccountId();
  const search = new URLSearchParams(useSearch());
  const [, navigate] = useLocation();
  const nss = useLoad(async () => (acct ? api.doNamespaces(acct) : undefined), [acct]);
  const ns = nss.data?.find((n) => n.id === id);
  const apps = useLoad(api.apps);
  const app = apps.data?.find((a) => a.name === ns?.script);
  const pool = app?.runtime_name === "pool" ? (app.pool ?? "default") : undefined;
  const tab = search.get("tab") ?? "overview";
  const object = search.get("object") ?? undefined;
  const go = (t: string, obj?: string) => {
    const q = new URLSearchParams({ tab: t });
    if (obj) q.set("object", obj);
    navigate(`/durable-objects/${encodeURIComponent(id)}?${q}`);
  };

  if (nss.error) return <Banner variant="error">{nss.error.message}</Banner>;
  if (!nss.data) return <Loader />;
  if (!ns) return <Banner variant="error">No Durable Object namespace {id}.</Banner>;
  return (
    <>
      <PageHeader
        above={
          <Breadcrumbs>
            <Breadcrumbs.Link href="/durable-objects">Durable Objects</Breadcrumbs.Link>
            <Breadcrumbs.Separator />
            <Breadcrumbs.Current>{ns.class}</Breadcrumbs.Current>
          </Breadcrumbs>
        }
        title={ns.class}
        description={
          <span className="flex flex-wrap items-center gap-x-3 gap-y-1">
            Worker <WorkerLink name={ns.script} />
            <PoolTag pool={pool} />
          </span>
        }
      />
      <Tabs
        variant="underline"
        value={tab}
        onValueChange={(v) => go(String(v), object)}
        tabs={[
          { value: "overview", label: "Overview" },
          { value: "data", label: "Data" },
        ]}
      />
      <div className="mt-6">
        {tab === "overview" && acct && <Overview acct={acct} nsId={id} app={ns.script} cls={ns.class} pool={pool} onBrowse={(o) => go("data", o)} />}
        {tab === "data" &&
          (pool ? (
            <DataView acct={acct} nsId={id} app={ns.script} cls={ns.class} object={object} onPick={(o) => go("data", o)} />
          ) : (
            <Banner variant="default">
              A Durable Object's storage can be browsed in a workerd pool. {ns.script} runs on celld: move it to a pool in its Settings to browse it here.
            </Banner>
          ))}
      </div>
    </>
  );
}

function Overview({ acct, nsId, app, cls, pool, onBrowse }: { acct: string; nsId: string; app: string; cls: string; pool?: string; onBrowse: (o: string) => void }) {
  const [hours, setHours] = useState("24");
  const [filter, setFilter] = useState("");
  const inv = useLoad(() => api.doInvocations(app, cls, Number(hours)), [app, cls, hours]);
  const stored = useLoad(() => api.doObjects(acct, nsId), [acct, nsId]);
  // Objects that ran in the range, then stored ones that didn't.
  const rows: (DOInvocation & { stored?: boolean })[] = [...(inv.data ?? [])];
  const storedIds = new Set((stored.data ?? []).filter((o) => o.hasStoredData).map((o) => o.id));
  for (const r of rows) r.stored = storedIds.has(r.id);
  for (const o of stored.data ?? [])
    if (!rows.some((r) => r.id === o.id)) rows.push({ id: o.id, requests: 0, errors: 0, alarms: 0, p50_ms: 0, p90_ms: 0, p99_ms: 0, wall_ms: 0, last: 0, stored: o.hasStoredData });
  const shown = rows.filter((r) => !filter || r.id.includes(filter.toLowerCase()));
  const sum = (f: (r: DOInvocation) => number) => (inv.data ?? []).reduce((a, r) => a + f(r), 0);
  const requests = sum((r) => r.requests);
  const all = sum((r) => r.requests + r.alarms);
  const slowest = Math.max(0, ...(inv.data ?? []).map((r) => r.p99_ms));
  return (
    <div className="grid gap-4 lg:grid-cols-[1fr_20rem]">
      <div className="flex min-w-0 flex-col gap-4">
        <div className="flex flex-wrap items-end gap-2">
          <Input label="Object" placeholder="Filter by ID" className="w-72 font-mono" value={filter} onChange={(e) => setFilter(e.target.value.trim())} />
          <Select label="Range" className="w-44" items={ranges} value={hours} onValueChange={(v) => setHours(String(v))} />
        </div>
        <div className="grid grid-cols-2 gap-3 md:grid-cols-4">
          <Stat label="Requests" value={requests.toLocaleString()} />
          <Stat label="Alarms" value={sum((r) => r.alarms).toLocaleString()} />
          <Stat label="Errors" value={sum((r) => r.errors).toLocaleString()} tone={sum((r) => r.errors) ? "error" : undefined} sub={all ? `${((sum((r) => r.errors) / all) * 100).toFixed(1)}%` : undefined} />
          <Stat label="Slowest p99" value={slowest ? ms(slowest) : "—"} sub={sum((r) => r.wall_ms) ? `${ms(sum((r) => r.wall_ms))} wall time in all` : "Alarms' times aren't recorded"} />
        </div>
        {(inv.error || stored.error) && <Banner variant="error">{(inv.error ?? stored.error)!.message}</Banner>}
        <LayerCard className="overflow-x-auto p-0">
          {!inv.data || !stored.data ? (
            <div className="flex justify-center p-8">
              <Loader />
            </div>
          ) : shown.length === 0 ? (
            <Empty icon={<CubeIcon size={32} className="text-kumo-inactive" />} title="No objects" description={filter ? "None match the filter." : "None ran in this range, and none store anything."} />
          ) : (
            <Table>
              <Table.Header>
                <Table.Row>
                  <Table.Head>Object</Table.Head>
                  <Table.Head className="text-right">Requests</Table.Head>
                  <Table.Head className="text-right">Alarms</Table.Head>
                  <Table.Head className="text-right">Error rate</Table.Head>
                  <Table.Head className="text-right">p50</Table.Head>
                  <Table.Head className="text-right">p90</Table.Head>
                  <Table.Head className="text-right">p99</Table.Head>
                  <Table.Head>Last active</Table.Head>
                  <Table.Head />
                </Table.Row>
              </Table.Header>
              <Table.Body>
                {shown.slice(0, 200).map((r) => {
                  const n = r.requests + r.alarms;
                  return (
                    <Table.Row key={r.id}>
                      <Table.Cell className="max-w-[14rem]">
                        <span className="block truncate font-mono text-xs" title={r.id}>
                          {r.id}
                        </span>
                        {r.stored && <span className="text-xs text-kumo-subtle">stores data</span>}
                      </Table.Cell>
                      <Table.Cell className="whitespace-nowrap text-right tabular-nums">{r.requests.toLocaleString()}</Table.Cell>
                      <Table.Cell className="whitespace-nowrap text-right tabular-nums">{r.alarms.toLocaleString()}</Table.Cell>
                      <Table.Cell className={`text-right tabular-nums ${r.errors ? "text-kumo-danger" : ""}`}>{n ? `${((r.errors / n) * 100).toFixed(0)}%` : "—"}</Table.Cell>
                      <Table.Cell className="whitespace-nowrap text-right tabular-nums">{r.wall_ms ? ms(r.p50_ms) : "—"}</Table.Cell>
                      <Table.Cell className="whitespace-nowrap text-right tabular-nums">{r.wall_ms ? ms(r.p90_ms) : "—"}</Table.Cell>
                      <Table.Cell className="whitespace-nowrap text-right tabular-nums">{r.wall_ms ? ms(r.p99_ms) : "—"}</Table.Cell>
                      <Table.Cell className="whitespace-nowrap text-sm text-kumo-subtle" title={r.last ? fullDate(new Date(r.last).toISOString()) : undefined}>
                        {r.last ? ago(new Date(r.last).toISOString()) : "—"}
                      </Table.Cell>
                      <Table.Cell className="text-right">
                        {pool && (
                          <Button size="sm" variant="ghost" shape="square" icon={DatabaseIcon} aria-label="Browse its data" title="Browse its data" onClick={() => onBrowse(r.id)} />
                        )}
                      </Table.Cell>
                    </Table.Row>
                  );
                })}
              </Table.Body>
            </Table>
          )}
        </LayerCard>
        {shown.length > 200 && <p className="text-sm text-kumo-subtle">Showing 200 of {shown.length.toLocaleString()}: filter by ID to find others.</p>}
      </div>
      <div className="flex h-fit flex-col gap-4">
      <LayerCard>
        <LayerCard.Secondary>Namespace</LayerCard.Secondary>
        <LayerCard.Primary>
          <dl className="grid grid-cols-[6rem_minmax(0,1fr)] gap-x-3 gap-y-3 text-sm">
            <dt className="text-kumo-subtle">Class</dt>
            <dd className="font-mono">{cls}</dd>
            <dt className="text-kumo-subtle">ID</dt>
            <dd>
              <ClipboardText text={nsId} size="sm" className="font-mono" />
            </dd>
            <dt className="text-kumo-subtle">Worker</dt>
            <dd>
              <WorkerLink name={app} />
            </dd>
            <dt className="text-kumo-subtle">Runs in</dt>
            <dd>{pool ? `workerd pool ${pool}` : "celld pool"}</dd>
            <dt className="text-kumo-subtle">Stored</dt>
            <dd>{stored.data ? `${storedIds.size.toLocaleString()} object${storedIds.size === 1 ? "" : "s"}` : "…"}</dd>
          </dl>
        </LayerCard.Primary>
      </LayerCard>
      <DOUsage app={app} cls={cls} />
      </div>
    </div>
  );
}

// DOUsage is the class's last 24 hours against Workers Free's Durable
// Object requests (100,000 a day, alarms included), which the usage report
// doesn't meter.
function DOUsage({ app, cls }: { app: string; cls: string }) {
  const day = useLoad(() => api.doInvocations(app, cls, 24), [app, cls]);
  const n = (day.data ?? []).reduce((a, r) => a + r.requests + r.alarms, 0);
  return <TierUsage title="Workers Free usage" metrics={[]} extra={day.data ? [{ label: "Durable Object requests", value: n, limit: 100_000, per: "day" }] : []} />;
}

function Stat({ label, value, sub, tone }: { label: string; value: string; sub?: string; tone?: "error" }) {
  return (
    <LayerCard className="h-full">
      <LayerCard.Primary className="flex h-full flex-col gap-1">
        <span className="text-sm text-kumo-subtle">{label}</span>
        <span className={`text-2xl font-semibold tabular-nums ${tone === "error" ? "text-kumo-danger" : ""}`}>{value}</span>
        {sub && <span className="text-xs text-kumo-subtle">{sub}</span>}
      </LayerCard.Primary>
    </LayerCard>
  );
}

const asRows = (r: DOQueryResult) => r.rows.map((row) => Object.fromEntries(r.columns.map((c, i) => [c, row[i]])));

function DataView({ acct, nsId, app, cls, object, onPick }: { acct?: string; nsId: string; app: string; cls: string; object?: string; onPick: (o: string) => void }) {
  const stored = useLoad(async () => (acct ? api.doObjects(acct, nsId) : undefined), [acct, nsId]);
  const [typed, setTyped] = useState(object ?? "");
  useEffect(() => setTyped(object ?? ""), [object]);
  const ids = (stored.data ?? []).filter((o) => o.hasStoredData).map((o) => o.id);
  useEffect(() => {
    if (!object && ids.length) onPick(ids[0]);
  }, [object, ids.length]);
  return (
    <div className="flex flex-col gap-4">
      <form
        className="flex flex-wrap items-end gap-2"
        onSubmit={(e) => {
          e.preventDefault();
          if (/^[0-9a-f]{64}$/.test(typed)) onPick(typed);
        }}
      >
        <Input
          label={`Object (${ids.length.toLocaleString()} store${ids.length === 1 ? "s" : ""} data)`}
          placeholder="An object ID: 64 hex characters"
          className="w-[36rem] max-w-full font-mono"
          list="do-objects"
          value={typed}
          onChange={(e) => setTyped(e.target.value.trim())}
        />
        <datalist id="do-objects">
          {ids.map((i) => (
            <option key={i} value={i} />
          ))}
        </datalist>
        <Button type="submit" disabled={!/^[0-9a-f]{64}$/.test(typed) || typed === object}>
          Open
        </Button>
      </form>
      {stored.data && ids.length === 0 && !object && <Banner variant="default">No object of {cls} stores anything yet.</Banner>}
      {object && <ObjectData key={object} app={app} cls={cls} id={object} />}
    </div>
  );
}

// ObjectData is one object's storage: its SQL tables, its key-value pairs,
// and a console that runs SQL inside it.
function ObjectData({ app, cls, id }: { app: string; cls: string; id: string }) {
  const tables = useLoad(
    () =>
      api
        .doQuery(app, cls, id, "SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite\\_%' ESCAPE '\\' AND name NOT LIKE '\\_cf\\_%' ESCAPE '\\' ORDER BY name")
        .then((r) => ({ names: r.rows.map((x) => String(x[0])), size: r.database_size }))
        .catch((e) => (String(e?.message ?? e).includes("no SQL storage") ? { names: [] as string[], size: 0, kvOnly: true } : Promise.reject(e))),
    [app, cls, id],
  );
  const [pick, setPick] = useState<string>();
  const sel = pick ?? tables.data?.names[0] ?? "@kv";
  if (tables.error) return <Banner variant="error">{tables.error.message}</Banner>;
  if (!tables.data) return <Loader />;
  const item = (key: string, icon: React.ReactNode, label: string) => (
    <button
      key={key}
      type="button"
      onClick={() => setPick(key)}
      className={`flex items-center gap-2 rounded-md px-3 py-2 text-left font-mono text-sm ${key === sel ? "bg-kumo-tint font-semibold text-kumo-default" : "text-kumo-subtle hover:bg-kumo-tint"}`}
    >
      {icon}
      <span className="truncate">{label}</span>
    </button>
  );
  return (
    <div className="grid gap-4 md:grid-cols-[13rem_minmax(0,1fr)]">
      <LayerCard className="h-fit p-0">
        <div className="flex flex-col p-1">
          {tables.data.names.map((t) => item(t, <TableIcon className="shrink-0" />, t))}
          {item("@kv", <KeyIcon className="shrink-0" />, "key-value")}
          {"kvOnly" in tables.data ? null : item("@sql", <PlayIcon className="shrink-0" />, "query")}
        </div>
        {tables.data.size > 0 && <div className="border-t border-kumo-line px-4 py-2 text-xs text-kumo-subtle">{bytes(tables.data.size)} stored</div>}
      </LayerCard>
      {sel === "@kv" ? <KVEntries app={app} cls={cls} id={id} /> : sel === "@sql" ? <Console app={app} cls={cls} id={id} /> : <Rows key={sel} app={app} cls={cls} id={id} table={sel} />}
    </div>
  );
}

function Rows({ app, cls, id, table }: { app: string; cls: string; id: string; table: string }) {
  const [page, setPage] = useState(0);
  const count = useLoad(() => api.doQuery(app, cls, id, `SELECT COUNT(*) FROM ${quote(table)}`).then((r) => Number(r.rows[0]?.[0] ?? 0)), [app, cls, id, table]);
  const rows = useLoad(() => api.doQuery(app, cls, id, `SELECT * FROM ${quote(table)} LIMIT ${PAGE} OFFSET ${page * PAGE}`), [app, cls, id, table, page]);
  const total = count.data ?? 0;
  const pages = Math.max(1, Math.ceil(total / PAGE));
  return (
    <LayerCard className="min-w-0 p-0">
      <LayerCard.Secondary className="flex items-center justify-between gap-4">
        <div>
          <div className="font-mono font-medium">{table}</div>
          <div className="text-sm text-kumo-subtle">{count.data !== undefined ? `${total.toLocaleString()} row${total === 1 ? "" : "s"}` : "…"}</div>
        </div>
        <div className="flex items-center gap-2 text-sm text-kumo-subtle">
          <span className="tabular-nums">
            Page {page + 1} of {pages}
          </span>
          <Button size="sm" shape="square" icon={CaretLeftIcon} aria-label="Previous page" disabled={page === 0} onClick={() => setPage(page - 1)} />
          <Button size="sm" shape="square" icon={CaretRightIcon} aria-label="Next page" disabled={page + 1 >= pages} onClick={() => setPage(page + 1)} />
        </div>
      </LayerCard.Secondary>
      <LayerCard.Primary className="p-0">
        {rows.error && <Banner variant="error">{rows.error.message}</Banner>}
        {rows.data ? <ResultTable rows={asRows(rows.data)} columns={rows.data.columns} /> : !rows.error && <div className="flex justify-center p-8"><Loader /></div>}
      </LayerCard.Primary>
    </LayerCard>
  );
}

function KVEntries({ app, cls, id }: { app: string; cls: string; id: string }) {
  const [starts, setStarts] = useState<string[]>([""]);
  const start = starts[starts.length - 1];
  const list = useLoad(() => api.doKV(app, cls, id, start || undefined, PAGE), [app, cls, id, start]);
  const kv = list.data?.kv ?? [];
  return (
    <LayerCard className="min-w-0 p-0">
      <LayerCard.Secondary className="flex items-center justify-between gap-4">
        <div>
          <div className="font-medium">Key-value storage</div>
          <div className="text-sm text-kumo-subtle">
            {list.data?.alarm ? <>Alarm set for {fullDate(new Date(list.data.alarm).toISOString())}</> : "No alarm set"}
          </div>
        </div>
        <div className="flex items-center gap-2">
          <Button size="sm" shape="square" icon={CaretLeftIcon} aria-label="Previous page" disabled={starts.length === 1} onClick={() => setStarts(starts.slice(0, -1))} />
          <Button size="sm" shape="square" icon={CaretRightIcon} aria-label="Next page" disabled={kv.length < PAGE} onClick={() => setStarts([...starts, kv[kv.length - 1][0]])} />
        </div>
      </LayerCard.Secondary>
      <LayerCard.Primary className="p-0">
        {list.error && <Banner variant="error">{list.error.message}</Banner>}
        {!list.data ? (
          !list.error && <div className="flex justify-center p-8"><Loader /></div>
        ) : (
          <ResultTable rows={kv.map(([key, value]) => ({ key, value: typeof value === "object" ? JSON.stringify(value) : value }))} columns={["key", "value"]} />
        )}
      </LayerCard.Primary>
    </LayerCard>
  );
}

function Console({ app, cls, id }: { app: string; cls: string; id: string }) {
  const [sql, setSql] = useState("SELECT name, type FROM sqlite_master ORDER BY name;");
  const [busy, setBusy] = useState(false);
  const [result, setResult] = useState<{ r: DOQueryResult; ms: number }>();
  const [error, setError] = useState<string>();
  const run = async (e?: FormEvent) => {
    e?.preventDefault();
    setBusy(true);
    setError(undefined);
    const t = performance.now();
    try {
      setResult({ r: await api.doQuery(app, cls, id, sql), ms: performance.now() - t });
    } catch (err) {
      setResult(undefined);
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  };
  return (
    <div className="flex min-w-0 flex-col gap-4">
      <LayerCard className="p-0">
        <form onSubmit={run}>
          <Textarea
            aria-label="SQL"
            value={sql}
            onChange={(e) => setSql(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) void run();
            }}
            rows={5}
            className="w-full resize-y rounded-none border-0 font-mono text-sm"
          />
          <div className="flex items-center justify-between gap-3 border-t border-kumo-line px-4 py-2">
            <span className="text-xs text-kumo-subtle">Runs inside the object, one statement at a time; changes are real. Ctrl+Enter runs it.</span>
            <Button type="submit" variant="primary" size="sm" icon={PlayIcon} loading={busy}>
              Run
            </Button>
          </div>
        </form>
      </LayerCard>
      {error && <Banner variant="error">{error}</Banner>}
      {result && (
        <LayerCard className="p-0">
          <LayerCard.Secondary className="flex flex-wrap gap-x-4 text-sm text-kumo-subtle">
            <span>
              {result.r.rows.length} row{result.r.rows.length === 1 ? "" : "s"}
            </span>
            <span>{result.r.rows_read.toLocaleString()} read</span>
            <span>{result.r.rows_written.toLocaleString()} written</span>
            <span>{Math.round(result.ms)} ms</span>
          </LayerCard.Secondary>
          <LayerCard.Primary className="p-0">
            <ResultTable rows={asRows(result.r)} columns={result.r.columns} />
          </LayerCard.Primary>
        </LayerCard>
      )}
    </div>
  );
}
