import { TierUsage } from "../components/tier-usage";
import { useEffect, useState, type FormEvent } from "react";
import { Link } from "wouter";
import { Badge, Banner, Breadcrumbs, Button, Empty, LayerCard, Loader, Table, Tabs, Textarea } from "@cloudflare/kumo";
import { CaretLeftIcon, CaretRightIcon, DatabaseIcon, PlayIcon, TableIcon } from "@phosphor-icons/react";
import { api, type D1Result } from "../api";
import { ago, fullDate, useLoad } from "../lib";
import { PageHeader } from "../components/page-header";
import { CreateStore } from "../components/create-store";
import { PoolTag } from "../components/pool-tag";

export function useAccountId() {
  return useLoad(api.account).data?.id;
}

export function D1Page() {
  const acct = useAccountId();
  const { data, error, loading, reload } = useLoad(async () => (acct ? api.d1List(acct) : undefined), [acct]);
  return (
    <>
      <PageHeader
        title="D1 SQL databases"
        description="Created here, by wrangler d1 create, or on first deploy. In a workerd pool a database is shared by the pool's Workers; otherwise it lives with the celld Worker that binds it."
        actions={<CreateStore kind="d1" onDone={reload} />}
      />
      <div className="mb-6">
        <TierUsage all metrics={["d1_rows_read", "d1_rows_written"]} title="Workers Free usage, all of Homeflare" />
      </div>
      {error && <Banner variant="error">{error.message}</Banner>}
      {(loading || !acct) && !data && <Loader />}
      {data && data.length === 0 && (
        <LayerCard>
          <LayerCard.Primary>
            <Empty icon={<DatabaseIcon size={40} className="text-kumo-inactive" />} title="No databases yet" description="Bind a D1 database in a Worker's Wrangler config and deploy it." />
          </LayerCard.Primary>
        </LayerCard>
      )}
      {data && data.length > 0 && (
        <LayerCard className="p-0">
          <Table>
            <Table.Header>
              <Table.Row>
                <Table.Head>Name</Table.Head>
                <Table.Head>Worker</Table.Head>
                <Table.Head>ID</Table.Head>
                <Table.Head>Created</Table.Head>
              </Table.Row>
            </Table.Header>
            <Table.Body>
              {data.map((db) => (
                <Table.Row key={db.uuid}>
                  <Table.Cell>
                    <Link href={`/d1/${db.uuid}`} className="font-medium text-kumo-link hover:underline">
                      {db.name}
                    </Link>
                  </Table.Cell>
                  <Table.Cell>
                    {db.homeflare_pool ? <PoolTag pool={db.homeflare_pool} /> : <WorkerLink name={db.homeflare_worker} />}
                  </Table.Cell>
                  <Table.Cell className="font-mono text-xs text-kumo-subtle">{db.uuid}</Table.Cell>
                  <Table.Cell title={fullDate(db.created_at)} className="text-sm text-kumo-subtle">
                    {ago(db.created_at)}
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

export function WorkerLink({ name }: { name?: string }) {
  if (!name) return <span className="text-sm text-kumo-subtle">Not bound yet</span>;
  return (
    <Link href={`/workers/${name}`} className="text-sm text-kumo-link hover:underline">
      {name}
    </Link>
  );
}

const PAGE = 50;
const quote = (name: string) => `"${name.replace(/"/g, '""')}"`;

export function D1DatabasePage({ id }: { id: string }) {
  const acct = useAccountId();
  const db = useLoad(async () => (acct ? api.d1Get(acct, id) : undefined), [acct, id]);
  const [tab, setTab] = useState("tables");
  const name = db.data?.name ?? id;

  return (
    <>
      <PageHeader
        above={
          <Breadcrumbs>
            <Breadcrumbs.Link href="/d1">D1</Breadcrumbs.Link>
            <Breadcrumbs.Separator />
            <Breadcrumbs.Current>{name}</Breadcrumbs.Current>
          </Breadcrumbs>
        }
        title={name}
        description={
          db.data && (
            <span className="flex flex-wrap items-center gap-x-4 gap-y-1">
              <span className="font-mono text-xs">{db.data.uuid}</span>
              <span>
                {db.data.homeflare_pool ? <PoolTag pool={db.data.homeflare_pool} /> : <>Worker: <WorkerLink name={db.data.homeflare_worker} /></>}
              </span>
            </span>
          )
        }
      />
      {db.error && <Banner variant="error">{db.error.message}</Banner>}
      {db.data && !db.data.homeflare_worker && !db.data.homeflare_pool && (
        <Banner variant="default">No Worker binds this database yet, so it has no data. Bind it in a Wrangler config and deploy.</Banner>
      )}
      {acct && (db.data?.homeflare_worker || db.data?.homeflare_pool) && (
        <>
          <Tabs
            variant="underline"
            value={tab}
            onValueChange={(v) => setTab(String(v))}
            tabs={[
              { value: "tables", label: "Tables" },
              { value: "console", label: "Console" },
            ]}
          />
          <div className="mt-6">
            {tab === "tables" && <TablesView acct={acct} id={id} />}
            {tab === "console" && <Console acct={acct} id={id} />}
          </div>
        </>
      )}
      {db.data && (db.data.homeflare_pool || db.data.homeflare_worker) && (
        <div className="mt-6">
          <TierUsage
            title={db.data.homeflare_pool ? `D1 in the pool ${db.data.homeflare_pool}: Workers Free usage` : `D1 for ${db.data.homeflare_worker}: Workers Free usage`}
            pool={db.data.homeflare_pool}
            app={db.data.homeflare_pool ? undefined : db.data.homeflare_worker}
            metrics={["d1_rows_read", "d1_rows_written"]}
          />
        </div>
      )}
    </>
  );
}

function TablesView({ acct, id }: { acct: string; id: string }) {
  const tables = useLoad(async () => {
    const [res] = await api.d1Query(
      acct,
      id,
      // Hide SQLite's, D1's and celld's (Litestream) own tables; _ is a LIKE wildcard, hence ESCAPE.
      "SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite\\_%' ESCAPE '\\' " +
        "AND name NOT LIKE '\\_cf\\_%' ESCAPE '\\' AND name NOT LIKE '\\_litestream\\_%' ESCAPE '\\' AND name != 'd1_migrations' ORDER BY name",
    );
    return res.results.map((r) => String(r.name));
  }, [acct, id]);
  const [table, setTable] = useState<string>();
  useEffect(() => {
    if (!table && tables.data?.length) setTable(tables.data[0]);
  }, [tables.data, table]);

  if (tables.error) return <Banner variant="error">{tables.error.message}</Banner>;
  if (!tables.data) return <Loader />;
  if (tables.data.length === 0)
    return (
      <LayerCard>
        <LayerCard.Primary>
          <Empty icon={<TableIcon size={32} className="text-kumo-inactive" />} title="No tables" description="Create some with migrations or the Console." />
        </LayerCard.Primary>
      </LayerCard>
    );
  return (
    <div className="grid grid-cols-[13rem_1fr] gap-4">
      <LayerCard className="h-fit p-0">
        <div className="flex flex-col p-1">
          {tables.data.map((t) => (
            <button
              key={t}
              type="button"
              onClick={() => setTable(t)}
              className={`flex items-center gap-2 rounded-md px-3 py-2 text-left font-mono text-sm ${t === table ? "bg-kumo-tint font-semibold text-kumo-default" : "text-kumo-subtle hover:bg-kumo-tint"}`}
            >
              <TableIcon className="shrink-0" />
              <span className="truncate">{t}</span>
            </button>
          ))}
        </div>
      </LayerCard>
      {table && <Rows key={table} acct={acct} id={id} table={table} />}
    </div>
  );
}

function Rows({ acct, id, table }: { acct: string; id: string; table: string }) {
  const [page, setPage] = useState(0);
  const meta = useLoad(async () => {
    const [cols] = await api.d1Query(acct, id, `PRAGMA table_info(${quote(table)})`);
    const [count] = await api.d1Query(acct, id, `SELECT COUNT(*) AS n FROM ${quote(table)}`);
    return { columns: cols.results.map((c) => ({ name: String(c.name), type: String(c.type), pk: Number(c.pk) > 0 })), count: Number(count.results[0]?.n ?? 0) };
  }, [acct, id, table]);
  const rows = useLoad(async () => {
    const [res] = await api.d1Query(acct, id, `SELECT * FROM ${quote(table)} LIMIT ${PAGE} OFFSET ${page * PAGE}`);
    return res.results;
  }, [acct, id, table, page]);

  const total = meta.data?.count ?? 0;
  const pages = Math.max(1, Math.ceil(total / PAGE));
  return (
    <LayerCard className="min-w-0 p-0">
      <LayerCard.Secondary className="flex items-center justify-between gap-4">
        <div>
          <div className="font-mono font-medium">{table}</div>
          <div className="text-sm text-kumo-subtle">
            {meta.data ? `${total.toLocaleString()} row${total === 1 ? "" : "s"} · ${meta.data.columns.length} columns` : "…"}
          </div>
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
        {(meta.error || rows.error) && <Banner variant="error">{(meta.error ?? rows.error)!.message}</Banner>}
        {rows.data && meta.data ? (
          <ResultTable
            rows={rows.data}
            columns={meta.data.columns.map((c) => c.name)}
            header={(c) => {
              const col = meta.data!.columns.find((x) => x.name === c);
              return (
                <span className="flex items-center gap-1.5">
                  {c}
                  {col?.pk && <Badge variant="outline">PK</Badge>}
                  {col?.type && <span className="font-normal text-kumo-subtle">{col.type.toLowerCase()}</span>}
                </span>
              );
            }}
          />
        ) : (
          !rows.error && (
            <div className="flex justify-center p-8">
              <Loader />
            </div>
          )
        )}
      </LayerCard.Primary>
    </LayerCard>
  );
}

function Value({ v }: { v: unknown }) {
  if (v === null || v === undefined) return <span className="italic text-kumo-inactive">NULL</span>;
  if (typeof v === "object") return <>{JSON.stringify(v)}</>;
  return <>{String(v)}</>;
}

export function ResultTable({ rows, columns, header }: { rows: Record<string, unknown>[]; columns?: string[]; header?: (c: string) => React.ReactNode }) {
  const cols = columns ?? Array.from(new Set(rows.flatMap((r) => Object.keys(r))));
  if (rows.length === 0) return <p className="px-4 py-6 text-center text-sm text-kumo-subtle">No rows.</p>;
  return (
    <div className="overflow-x-auto">
      <table className="w-full border-collapse text-sm">
        <thead>
          <tr className="border-b border-kumo-line bg-kumo-tint text-left">
            {cols.map((c) => (
              <th key={c} className="whitespace-nowrap px-3 py-2 font-mono text-xs font-semibold">
                {header ? header(c) : c}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {rows.map((r, i) => (
            <tr key={i} className="border-b border-kumo-line last:border-0 hover:bg-kumo-tint">
              {cols.map((c) => (
                <td key={c} className="max-w-md truncate px-3 py-1.5 font-mono text-xs" title={r[c] === null ? "NULL" : String(r[c])}>
                  <Value v={r[c]} />
                </td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

function Console({ acct, id }: { acct: string; id: string }) {
  const [sql, setSql] = useState("SELECT name, type FROM sqlite_master ORDER BY name;");
  const [busy, setBusy] = useState(false);
  const [result, setResult] = useState<{ res: D1Result[]; ms: number }>();
  const [error, setError] = useState<string>();

  const run = async (e?: FormEvent) => {
    e?.preventDefault();
    setBusy(true);
    setError(undefined);
    const start = performance.now();
    try {
      const res = await api.d1Query(acct, id, sql);
      setResult({ res, ms: performance.now() - start });
    } catch (err) {
      setResult(undefined);
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  };

  const rows = result?.res.flatMap((r) => r.results) ?? [];
  return (
    <>
      <LayerCard className="mb-4 p-0">
        <form onSubmit={run}>
          <Textarea
            aria-label="SQL"
            value={sql}
            onChange={(e) => setSql(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) void run();
            }}
            rows={6}
            className="w-full resize-y rounded-none border-0 font-mono text-sm"
          />
          <div className="flex items-center justify-between gap-3 border-t border-kumo-line px-4 py-2">
            <span className="text-xs text-kumo-subtle">Runs through the Worker's runtime. Ctrl+Enter runs it.</span>
            <Button type="submit" variant="primary" size="sm" icon={PlayIcon} loading={busy}>
              Run
            </Button>
          </div>
        </form>
      </LayerCard>
      {error && <Banner variant="error">{error}</Banner>}
      {result && (
        <LayerCard className="p-0">
          <LayerCard.Secondary className="text-sm text-kumo-subtle">
            {rows.length} row{rows.length === 1 ? "" : "s"} · {Math.round(result.ms)} ms
          </LayerCard.Secondary>
          <LayerCard.Primary className="p-0">
            <ResultTable rows={rows} />
          </LayerCard.Primary>
        </LayerCard>
      )}
    </>
  );
}
