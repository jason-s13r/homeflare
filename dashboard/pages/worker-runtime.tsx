import { useState } from "react";
import { Link } from "wouter";
import { Badge, Banner, ClipboardText, LayerCard, Loader, Table } from "@cloudflare/kumo";
import {
  CheckCircleIcon,
  MinusCircleIcon,
  WarningCircleIcon,
  XCircleIcon,
} from "@phosphor-icons/react";
import { api, type App, type RuntimeInfo, type RuntimeNode } from "../api";
import { storeLabel } from "../components/worker-diagram";
import { useLoad } from "../lib";
import { bytes } from "./r2";
import { OutputPanel, ResourcesPanel } from "../components/process-views";
import { PowerSection } from "./worker-settings";

function Verdict({ v }: { v: string }) {
  switch (v) {
    case "ok":
      return <CheckCircleIcon className="text-kumo-success" aria-label="OK" />;
    case "skip":
      return (
        <MinusCircleIcon className="text-kumo-subtle" aria-label="Skipped" />
      );
    case "warn":
      return (
        <WarningCircleIcon className="text-kumo-warning" aria-label="Warning" />
      );
    default:
      return <XCircleIcon className="text-kumo-danger" aria-label="Failed" />;
  }
}

function Card(props: {
  title: string;
  description?: string;
  children: React.ReactNode;
}) {
  return (
    <LayerCard className="mb-4 p-0">
      <LayerCard.Secondary>
        <div className="font-medium">{props.title}</div>
        {props.description && (
          <div className="text-sm text-kumo-subtle">{props.description}</div>
        )}
      </LayerCard.Secondary>
      <LayerCard.Primary className="p-0">{props.children}</LayerCard.Primary>
    </LayerCard>
  );
}

function NodeRow({ n }: { n: RuntimeNode }) {
  const s = n.stats ?? {};
  return (
    <Table.Row>
      <Table.Cell>
        <div className="font-mono text-xs">
          {n.id.replace(/^node_/, "").slice(0, 12)}
        </div>
        {n.address && (
          <div className="text-xs text-kumo-subtle">{n.address}</div>
        )}
      </Table.Cell>
      <Table.Cell>
        {n.live ? (
          <Badge variant="green">Live</Badge>
        ) : (
          <Badge variant="outline">{n.detail || n.verdict}</Badge>
        )}
      </Table.Cell>
      <Table.Cell className="tabular-nums">
        {s.rss_bytes ? bytes(Number(s.rss_bytes)) : "—"}
      </Table.Cell>
      <Table.Cell className="tabular-nums">
        {s.cpu_percent ? `${s.cpu_percent}%` : "—"}
      </Table.Cell>
      <Table.Cell className="tabular-nums">{s.owned_cells ?? "—"}</Table.Cell>
      <Table.Cell className="tabular-nums">{s.websockets ?? "—"}</Table.Cell>
      <Table.Cell>
        {s.pressured === "true" ? (
          <Badge variant="orange">Pressured</Badge>
        ) : s.pressured ? (
          "No"
        ) : (
          "—"
        )}
      </Table.Cell>
    </Table.Row>
  );
}

export function RuntimeTab({ app, onChange }: { app: App; onChange: () => void }) {
  const {
    data: rt,
    error,
    loading,
    reload,
  } = useLoad(() => api.runtimeInfo(app.name), [app.name]);
  const [showExpired, setShowExpired] = useState(false);
  if (error) return <Banner variant="error">{error.message}</Banner>;
  if (!rt) return <Loader />;
  // celld keeps a record for every node that ever ran (a tombstone once its
  // lease runs out) and retires them itself, so expired ones are history,
  // not problems: they're hidden unless asked for.
  const all = rt.nodes ?? [];
  const expired = all.filter((n) => !n.live && n.verdict === "skip");
  const nodes = showExpired ? all : all.filter((n) => !expired.includes(n));
  if (rt.runtime === "workerd") {
    return <WorkerdRuntime app={app} rt={rt} reload={reload} onChange={onChange} />;
  }
  if (rt.runtime === "pool") {
    return (
      <>
        <PowerSection app={app} onChange={() => { onChange(); reload(); }} />
        <PoolCard app={app} rt={rt} />
      </>
    );
  }
  return (
    <>
      <PowerSection app={app} onChange={() => { onChange(); reload(); }} />
      <Card
        title="Fleet"
        description="This Worker runs as its own celld fleet."
      >
        <dl className="grid grid-cols-[8rem_minmax(0,1fr)] gap-x-3 gap-y-2 px-4 py-3 text-sm md:grid-cols-[10rem_1fr]">
          <dt className="text-kumo-subtle">Storage</dt>
          <dd className="break-all">
            <span className="font-mono">{rt.bucket}</span>{" "}
            <span className="text-kumo-subtle">({rt.bucket_scope})</span>{" "}
            <Link
              href={`/storage?app=${app.name}`}
              className="text-kumo-link hover:underline"
            >
              Browse
            </Link>
          </dd>
          <dt className="text-kumo-subtle">systemd unit</dt>
          <dd className="font-mono">
            {rt.unit}{" "}
            {rt.status && (
              <span className="font-sans text-kumo-subtle">
                ({rt.status.state})
              </span>
            )}
          </dd>
          {rt.runtime_version && (
            <>
              <dt className="text-kumo-subtle">celld version ID</dt>
              <dd className="font-mono">{rt.runtime_version}</dd>
            </>
          )}
          <dt className="text-kumo-subtle">Durable Objects</dt>
          <dd>
            {rt.durable_objects?.length
              ? rt.durable_objects
                  .map((d) => `${d.class}: ${d.instances.toLocaleString()}`)
                  .join(" · ")
              : "None stored"}
          </dd>
        </dl>
      </Card>

      <Card
        title="Nodes"
        description="From celld diagnose: each node's lease, probed directly."
      >
        {nodes.length === 0 ? (
          <p className="px-4 py-3 text-sm text-kumo-subtle">
            {loading
              ? "Checking…"
              : "No nodes hold a lease: the runtime isn't running."}
          </p>
        ) : (
          <div className="overflow-x-auto">
            <Table>
              <Table.Header>
                <Table.Row>
                  <Table.Head>Node</Table.Head>
                  <Table.Head>State</Table.Head>
                  <Table.Head>Memory</Table.Head>
                  <Table.Head>CPU</Table.Head>
                  <Table.Head>Cells</Table.Head>
                  <Table.Head>WebSockets</Table.Head>
                  <Table.Head>Pressured</Table.Head>
                </Table.Row>
              </Table.Header>
              <Table.Body>
                {nodes.map((n) => (
                  <NodeRow key={n.id} n={n} />
                ))}
              </Table.Body>
            </Table>
          </div>
        )}
        {expired.length > 0 && (
          <div className="border-t border-kumo-line px-4 py-2 text-sm text-kumo-subtle">
            {showExpired ? "Showing" : "Hiding"} {expired.length} expired lease
            {expired.length === 1 ? "" : "s"} from past restarts; celld retires them on its own.{" "}
            <button
              type="button"
              onClick={() => setShowExpired(!showExpired)}
              className="text-kumo-link hover:underline"
            >
              {showExpired ? "Hide" : "Show"}
            </button>
          </div>
        )}
      </Card>

      <Card
        title="Checks"
        description="Storage reachability and the fleet's leases."
      >
        {rt.diagnose_error && (
          <Banner variant="error">{rt.diagnose_error}</Banner>
        )}
        <ul className="divide-y divide-kumo-line text-sm">
          {(rt.checks ?? []).map((c) => (
            <li key={c.check} className="flex items-start gap-2 px-4 py-2.5">
              <span className="mt-0.5">
                <Verdict v={c.verdict} />
              </span>
              <span className="min-w-0">
                <span className="break-all font-mono text-xs">{c.check}</span>
                {c.detail && (
                  <span className="block text-xs text-kumo-subtle">
                    {c.detail}
                  </span>
                )}
              </span>
            </li>
          ))}
        </ul>
        <div className="border-t border-kumo-line px-4 py-2 text-right">
          <button
            type="button"
            onClick={reload}
            className="text-sm text-kumo-link hover:underline"
          >
            Check again
          </button>
        </div>
      </Card>

      <h2 className="mb-3 mt-8 text-base font-semibold">Resources</h2>
      <ResourcesPanel
        kind="container"
        name={`homeflare-runtime-${app.name}`}
        note={`The homeflare-runtime-${app.name} container, sampled every 10 seconds`}
      />
      <div className="mt-6">
        <OutputPanel
          kind="container"
          name={`homeflare-runtime-${app.name}`}
          title="celld output"
          description="What the runtime itself writes (startup, leases, errors). Your Worker's console output is on the Logs tab."
        />
      </div>
    </>
  );
}

// A workerd app: one process, its data in a volume on this machine.
function WorkerdRuntime({ app, rt, reload, onChange }: { app: App; rt: RuntimeInfo; reload: () => void; onChange: () => void }) {
  const stores = rt.state?.stores ?? [];
  const total = stores.reduce((a, s) => a + s.bytes, 0);
  return (
    <>
      <PowerSection app={app} onChange={() => { onChange(); reload(); }} />
      <Card title="workerd" description="This Worker runs on workerd: one process on this machine.">
        <dl className="grid grid-cols-[8rem_minmax(0,1fr)] gap-x-3 gap-y-2 px-4 py-3 text-sm md:grid-cols-[10rem_1fr]">
          <dt className="text-kumo-subtle">workerd</dt>
          <dd>{rt.state?.version ?? "—"}</dd>
          <dt className="text-kumo-subtle">systemd unit</dt>
          <dd className="font-mono">
            {rt.unit} {rt.status && <span className="font-sans text-kumo-subtle">({rt.status.state})</span>}
          </dd>
          {rt.runtime_version && (
            <>
              <dt className="text-kumo-subtle">Deployment</dt>
              <dd className="font-mono">{rt.runtime_version}</dd>
            </>
          )}
          <dt className="text-kumo-subtle">Data volume</dt>
          <dd>
            <span className="font-mono">{rt.state?.volume ?? `homeflare-workerd-${app.name}`}</span>
            {stores.length > 0 && <span className="text-kumo-subtle"> ({bytes(total)})</span>}
          </dd>
        </dl>
      </Card>
      <Card title="Storage" description="What workerd keeps in the data volume: Durable Objects, D1 databases and R2 objects.">
        {rt.state_error && <Banner variant="error">{rt.state_error}</Banner>}
        {stores.length === 0 ? (
          <p className="px-4 py-3 text-sm text-kumo-subtle">{rt.state_error ? "" : "Nothing stored yet."}</p>
        ) : (
          <div className="overflow-x-auto">
            <Table>
              <Table.Header>
                <Table.Row>
                  <Table.Head>Store</Table.Head>
                  <Table.Head>Objects</Table.Head>
                  <Table.Head>Size</Table.Head>
                </Table.Row>
              </Table.Header>
              <Table.Body>
                {stores.map((s) => (
                  <Table.Row key={s.name}>
                    <Table.Cell>{storeLabel(s)}</Table.Cell>
                    <Table.Cell className="tabular-nums">{s.kind === "cache" ? "—" : s.objects.toLocaleString()}</Table.Cell>
                    <Table.Cell className="tabular-nums">{bytes(s.bytes)}</Table.Cell>
                  </Table.Row>
                ))}
              </Table.Body>
            </Table>
          </div>
        )}
        <div className="border-t border-kumo-line px-4 py-2 text-right">
          <button type="button" onClick={reload} className="text-sm text-kumo-link hover:underline">
            Check again
          </button>
        </div>
      </Card>

      <h2 className="mb-3 mt-8 text-base font-semibold">Resources</h2>
      <ResourcesPanel
        kind="container"
        name={`homeflare-runtime-${app.name}`}
        note={`The homeflare-runtime-${app.name} container, sampled every 10 seconds`}
      />
      <div className="mt-6">
        <OutputPanel
          kind="container"
          name={`homeflare-runtime-${app.name}`}
          title="workerd output"
          description="What the runtime itself writes (startup and errors). Your Worker's console output is on the Logs tab."
        />
      </div>
    </>
  );
}

// The pool a Worker runs in: its account, its other Workers, its storage.
function PoolCard({ app, rt }: { app: App; rt: RuntimeInfo }) {
  const pools = useLoad(api.pools);
  const pool = pools.data?.find((p) => p.name === rt.pool);
  const others = (pool?.apps ?? []).filter((a) => a !== app.name);
  return (
    <Card title="Pool" description="This Worker runs in a workerd pool, with the pool's other Workers. Their D1, KV and R2 are the pool's.">
      <dl className="grid grid-cols-[8rem_minmax(0,1fr)] items-center gap-x-3 gap-y-2 px-4 py-3 text-sm md:grid-cols-[10rem_1fr]">
        <dt className="text-kumo-subtle">Pool</dt>
        <dd>
          <Link href={`/pools#${encodeURIComponent(rt.pool ?? "")}`} className="text-kumo-link hover:underline">
            {rt.pool}
          </Link>
        </dd>
        {pool && (
          <>
            <dt className="text-kumo-subtle">Account ID</dt>
            <dd>
              <ClipboardText text={pool.id} size="sm" className="font-mono" />
            </dd>
          </>
        )}
        <dt className="text-kumo-subtle">Other Workers</dt>
        <dd>
          {others.length === 0 ? (
            <span className="text-kumo-subtle">None</span>
          ) : (
            others.map((a, i) => (
              <span key={a}>
                {i > 0 && ", "}
                <Link href={`/workers/${encodeURIComponent(a)}`} className="text-kumo-link hover:underline">
                  {a}
                </Link>
              </span>
            ))
          )}
        </dd>
        <dt className="text-kumo-subtle">Instances</dt>
        <dd className="font-mono">
          {rt.unit} {rt.status && <span className="font-sans text-kumo-subtle">({rt.status.state})</span>}
        </dd>
        {rt.runtime_version && (
          <>
            <dt className="text-kumo-subtle">Version</dt>
            <dd className="font-mono" title="The workerd config this Worker's current deployment runs as">
              {rt.runtime_version.slice(0, 12)}
            </dd>
          </>
        )}
        <dt className="text-kumo-subtle">Storage</dt>
        <dd className="break-all font-mono">{rt.bucket}</dd>
      </dl>
    </Card>
  );
}
