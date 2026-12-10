import { useEffect, useMemo, useState } from "react";
import { Link } from "wouter";
import { Banner, Button, LayerCard, Loader, Table } from "@cloudflare/kumo";
import { ArrowClockwiseIcon } from "@phosphor-icons/react";
import { api } from "../api";
import { ago, podPath, useLoad } from "../lib";
import { PageHeader } from "../components/page-header";
import { formatBytes } from "../components/process-views";
import { groupProcesses } from "../components/process-groups";
import { GroupIcon } from "../components/group-icon";

const TOP = 12;

// Disk usage: what's on this machine's disks, by what put it there.
export function DiskPage() {
  const du = useLoad(() => api.diskUsage(false));
  const procs = useLoad(api.processes);
  const [measuring, setMeasuring] = useState(false);
  const s = du.data?.snapshot;
  // While a measurement runs, look again every few seconds.
  const busy = measuring || !!du.data?.measuring;
  const { setData } = du;
  useEffect(() => {
    if (!busy) return;
    const t = setInterval(async () => {
      const d = await api.diskUsage(false).catch(() => undefined);
      if (!d) return;
      setData(d);
      if (!d.measuring) setMeasuring(false);
    }, 4000);
    return () => clearInterval(t);
  }, [busy, setData]);

  // Each app or pod's volumes, and what its containers wrote.
  const byGroup = useMemo(() => {
    if (!s || !procs.data) return [];
    const { groups } = groupProcesses(procs.data.processes, procs.data.quadlets);
    const rw = new Map(s.containers.map((c) => [c.name, c.rw_size]));
    return groups
      .map((g) => {
        const names = new Set(g.members.map((m) => m.name));
        const vols = s.volumes.filter((v) => v.containers.some((c) => names.has(c)));
        const volumes = vols.reduce((n, v) => n + v.size, 0);
        const written = g.members.reduce((n, m) => n + (rw.get(m.name) ?? 0), 0);
        return { g, volumes, written, count: vols.length, total: volumes + written };
      })
      .filter((x) => x.total > 0)
      .sort((a, b) => b.total - a.total);
  }, [s, procs.data]);

  const unused = s ? s.images.filter((i) => i.containers === 0) : [];
  const unusedSize = unused.reduce((n, i) => n + i.unique_size, 0);
  // Untagged images (old builds) are many and nameless: one row for all.
  const named = s ? s.images.filter((i) => i.repository !== "<none>" && i.repository !== "") : [];
  const untagged = s ? s.images.filter((i) => i.repository === "<none>" || i.repository === "") : [];
  const volumes = s ? s.volumes.reduce((n, v) => n + v.size, 0) : 0;
  const buckets = s ? s.buckets.reduce((n, b) => n + b.size, 0) : 0;

  return (
    <>
      <PageHeader
        title="Disk usage"
        description="What's on this machine's disks: containers' images and volumes, RustFS's buckets and Homeflare's own data. Measured every 10 minutes."
        actions={
          <Button
            variant="secondary"
            icon={ArrowClockwiseIcon}
            loading={busy}
            onClick={async () => {
              setMeasuring(true);
              await api.diskUsage(true).catch(() => undefined);
            }}
          >
            Measure now
          </Button>
        }
      />
      {du.error && <Banner variant="error">{du.error.message}</Banner>}
      {!du.data && !du.error && <Loader />}
      {du.data && !s && <Banner variant="default">Measuring for the first time. This takes a few seconds to a minute.</Banner>}
      {s && (
        <>
          <p className="-mt-2 mb-4 text-xs text-kumo-subtle">
            Measured {ago(new Date(s.at).toISOString())}, in {(s.took_ms / 1000).toFixed(1)}s
            {s.errors && ` · couldn't measure ${Object.keys(s.errors).join(", ")}`}
          </p>
          <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
            {s.disk && <DiskTile label="This machine's disk" used={s.disk.used} total={s.disk.total} />}
            {s.rustfs && <DiskTile label="RustFS's disk" used={s.rustfs.used} total={s.rustfs.total} sub={`${formatBytes(buckets)} in ${s.buckets.length} buckets`} />}
            <Tile label="Container images" value={formatBytes(s.images_size)} sub={`${unused.length} unused hold ${formatBytes(unusedSize)}`} />
            <Tile label="Volumes" value={formatBytes(volumes)} sub={`${s.volumes.length} volumes`} />
          </div>

          {byGroup.length > 0 && (
            <Section title="By app" note="Its volumes, and what its containers wrote outside them">
              <Table>
                <Table.Header>
                  <Table.Row>
                    <Table.Head>App or pod</Table.Head>
                    <Table.Head className="text-right">Volumes</Table.Head>
                    <Table.Head className="hidden text-right sm:table-cell">Written by containers</Table.Head>
                    <Table.Head className="text-right">Total</Table.Head>
                  </Table.Row>
                </Table.Header>
                <Table.Body>
                  {byGroup.map(({ g, volumes, written, count, total }) => (
                    <Table.Row key={`${g.kind}:${g.name}`}>
                      <Table.Cell>
                        <Link href={g.name === "homeflare" ? "/system" : podPath(g.name)} className="inline-flex items-center gap-2 text-kumo-link hover:underline">
                          <GroupIcon g={g} /> {g.name === "homeflare" ? "Homeflare" : g.name}
                        </Link>
                      </Table.Cell>
                      <Table.Cell className="text-right tabular-nums">
                        {formatBytes(volumes)} <span className="text-xs text-kumo-subtle">({count})</span>
                      </Table.Cell>
                      <Table.Cell className="hidden text-right tabular-nums sm:table-cell">{formatBytes(written)}</Table.Cell>
                      <Table.Cell className="text-right font-medium tabular-nums">{formatBytes(total)}</Table.Cell>
                    </Table.Row>
                  ))}
                </Table.Body>
              </Table>
            </Section>
          )}

          <Section title="Volumes" note={`${s.volumes.length} volumes, ${formatBytes(volumes)}`}>
            <Table>
              <Table.Header>
                <Table.Row>
                  <Table.Head>Volume</Table.Head>
                  <Table.Head className="hidden sm:table-cell">Used by</Table.Head>
                  <Table.Head className="text-right">Size</Table.Head>
                </Table.Row>
              </Table.Header>
              <Table.Body>
                <More items={s.volumes} render={(v) => (
                  <Table.Row key={v.name}>
                    <Table.Cell className="max-w-0">
                      <div className="truncate font-mono text-sm">{v.name}</div>
                      {v.containers.length === 0 && <div className="text-xs text-kumo-subtle">unused</div>}
                    </Table.Cell>
                    <Table.Cell className="hidden text-sm sm:table-cell">
                      {v.containers.map((c, i) => (
                        <span key={c}>
                          {i > 0 && ", "}
                          <Link href={`/processes/container/${encodeURIComponent(c)}`} className="text-kumo-link hover:underline">
                            {c}
                          </Link>
                        </span>
                      ))}
                    </Table.Cell>
                    <Table.Cell className="text-right tabular-nums">{formatBytes(v.size)}</Table.Cell>
                  </Table.Row>
                )} />
              </Table.Body>
            </Table>
          </Section>

          {s.buckets.length > 0 && (
            <Section title="Buckets" note={`RustFS, ${formatBytes(buckets)}`}>
              <Table>
                <Table.Header>
                  <Table.Row>
                    <Table.Head>Bucket</Table.Head>
                    <Table.Head className="text-right">Objects</Table.Head>
                    <Table.Head className="text-right">Size</Table.Head>
                  </Table.Row>
                </Table.Header>
                <Table.Body>
                  <More items={s.buckets} render={(b) => (
                    <Table.Row key={b.name}>
                      <Table.Cell className="font-mono text-sm">
                        {b.name}
                        {b.error && <span className="ml-2 text-xs text-kumo-danger">{b.error}</span>}
                      </Table.Cell>
                      <Table.Cell className="text-right tabular-nums">
                        {b.objects.toLocaleString()}
                        {b.partial ? "+" : ""}
                      </Table.Cell>
                      <Table.Cell className="text-right tabular-nums">
                        {b.partial ? "at least " : ""}
                        {formatBytes(b.size)}
                      </Table.Cell>
                    </Table.Row>
                  )} />
                </Table.Body>
              </Table>
            </Section>
          )}

          {s.data.length > 0 && (
            <Section title="Homeflare's data" note="The platform's data directory: logs, resource samples, builds, state">
              <Table>
                <Table.Body>
                  {s.data.map((e) => (
                    <Table.Row key={e.name}>
                      <Table.Cell className="font-mono text-sm">{e.name}</Table.Cell>
                      <Table.Cell className="text-right tabular-nums">{formatBytes(e.size)}</Table.Cell>
                    </Table.Row>
                  ))}
                </Table.Body>
              </Table>
            </Section>
          )}

          <Section title="Largest images" note={`Unused images can be removed with podman image prune -a (${formatBytes(unusedSize)} only they use)`}>
            <Table>
              <Table.Header>
                <Table.Row>
                  <Table.Head>Image</Table.Head>
                  <Table.Head className="hidden text-right sm:table-cell">Size</Table.Head>
                  <Table.Head className="text-right">Only its own</Table.Head>
                </Table.Row>
              </Table.Header>
              <Table.Body>
                <More items={named} step={TOP} render={(i) => (
                  <Table.Row key={i.id}>
                    <Table.Cell className="max-w-0" title={`${i.repository}:${i.tag}`}>
                      <div className="truncate font-mono text-sm">{i.repository}:{i.tag}</div>
                      {i.containers === 0 && <div className="text-xs text-kumo-subtle">unused</div>}
                    </Table.Cell>
                    <Table.Cell className="hidden text-right tabular-nums sm:table-cell">{formatBytes(i.size)}</Table.Cell>
                    <Table.Cell className="text-right tabular-nums">{formatBytes(i.unique_size)}</Table.Cell>
                  </Table.Row>
                )} />
                {untagged.length > 0 && (
                  <Table.Row>
                    <Table.Cell className="max-w-0">
                      <div className="truncate text-sm">{untagged.length} untagged images</div>
                      <div className="text-xs text-kumo-subtle">Old builds and replaced versions, removed by podman image prune</div>
                    </Table.Cell>
                    <Table.Cell className="hidden text-right tabular-nums sm:table-cell" />
                    <Table.Cell className="text-right tabular-nums">{formatBytes(untagged.reduce((n, i) => n + i.unique_size, 0))}</Table.Cell>
                  </Table.Row>
                )}
              </Table.Body>
            </Table>
          </Section>
        </>
      )}
    </>
  );
}

function Section({ title, note, children }: { title: string; note?: string; children: React.ReactNode }) {
  return (
    <section className="mt-8">
      <div className="mb-2 flex flex-wrap items-baseline justify-between gap-2">
        <h2 className="text-base font-semibold">{title}</h2>
        {note && <span className="text-xs text-kumo-subtle">{note}</span>}
      </div>
      <LayerCard className="p-0">{children}</LayerCard>
    </section>
  );
}

// More shows the first TOP rows and a row to show the rest.
function More<T>({ items, render, step }: { items: T[]; render: (t: T) => React.ReactNode; step?: number }) {
  const [n, setN] = useState(TOP);
  const left = items.length - n;
  return (
    <>
      {items.slice(0, n).map(render)}
      {left > 0 && (
        <Table.Row>
          <Table.Cell colSpan={4}>
            <button type="button" className="text-sm text-kumo-link hover:underline" onClick={() => setN(step ? n + step : items.length)}>
              {step && left > step ? `Show ${step} more (${left} left)` : `Show all ${items.length}`}
            </button>
          </Table.Cell>
        </Table.Row>
      )}
    </>
  );
}

function Tile({ label, value, sub }: { label: string; value: string; sub?: string }) {
  return (
    <div className="rounded-lg bg-kumo-base p-3 ring ring-kumo-line">
      <div className="text-xs text-kumo-subtle">{label}</div>
      <div className="mt-1 text-xl font-semibold tabular-nums">{value}</div>
      {sub && <div className="truncate text-xs text-kumo-subtle">{sub}</div>}
    </div>
  );
}

// DiskTile: used of total, with a bar that turns orange past 80% and red
// past 90%.
function DiskTile({ label, used, total, sub }: { label: string; used: number; total: number; sub?: string }) {
  const pct = total > 0 ? (used / total) * 100 : 0;
  const color = pct >= 90 ? "bg-kumo-danger" : pct >= 80 ? "bg-kumo-warning" : "bg-kumo-brand";
  return (
    <div className="rounded-lg bg-kumo-base p-3 ring ring-kumo-line">
      <div className="text-xs text-kumo-subtle">{label}</div>
      <div className="mt-1 text-xl font-semibold tabular-nums">
        {formatBytes(used)} <span className="text-sm font-normal text-kumo-subtle">of {formatBytes(total)}</span>
      </div>
      <div className="mt-2 h-1.5 overflow-hidden rounded-full bg-kumo-tint" role="meter" aria-valuenow={Math.round(pct)} aria-valuemin={0} aria-valuemax={100} aria-label={`${label} ${Math.round(pct)}% used`}>
        <div className={`h-full ${color}`} style={{ width: `${Math.min(100, pct)}%` }} />
      </div>
      <div className="mt-1 truncate text-xs text-kumo-subtle">
        {Math.round(pct)}% used{sub ? ` · ${sub}` : ""}
      </div>
    </div>
  );
}
