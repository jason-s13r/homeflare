import { TierUsage } from "../components/tier-usage";
import type { UsageReport } from "../api";
import { useState, type FormEvent } from "react";
import { Link, Redirect } from "wouter";
import { Badge, Banner, Breadcrumbs, Button, ClipboardText, Dialog, Input, LayerCard, Loader, Table } from "@cloudflare/kumo";
import { PlusIcon, TrashIcon } from "@phosphor-icons/react";
import { api, type Pool } from "../api";
import { ago, fullDate, notifyError, toasts, useLoad } from "../lib";
import { PageHeader } from "../components/page-header";
import { WranglerSetup } from "../components/account-ids";
import { poolNameError } from "../components/runtime-picker";


// Pools are Homeflare's Cloudflare accounts. A workerd pool runs many
// Workers in one cluster; a celld pool is one Worker, named after it. The
// pool's id is the account id Wrangler deploys with.
export function PoolsPage({ domain }: { domain: string }) {
  const pools = useLoad(api.pools);
  const usage = useLoad(() => api.usage());
  const list = [...(pools.data ?? [])].sort((a, b) => Number(!!a.worker) - Number(!!b.worker) || a.name.localeCompare(b.name));
  return (
    <>
      <PageHeader
        title="Pools"
        description="A pool is an account: deploy into one with its ID as CLOUDFLARE_ACCOUNT_ID, and it decides the runtime. A workerd pool runs many Workers together, sharing its D1, KV and R2. A celld pool is one Worker in a celld fleet of its own, named after it."
        actions={<CreatePool onDone={pools.reload} />}
      />
      {pools.error && <Banner variant="error">{pools.error.message}</Banner>}
      {pools.loading && !pools.data && <Loader />}
      {pools.data && (
        <LayerCard className="mb-6 overflow-x-auto p-0">
          <Table>
            <Table.Header>
              <Table.Row>
                <Table.Head>Pool</Table.Head>
                <Table.Head>Runtime</Table.Head>
                <Table.Head>Status</Table.Head>
                <Table.Head>Workers</Table.Head>
                <Table.Head>Requests today</Table.Head>
                <Table.Head>Account ID</Table.Head>
                <Table.Head>Created</Table.Head>
                <Table.Head />
              </Table.Row>
            </Table.Header>
            <Table.Body>
              {list.map((p) => (
                <Table.Row key={p.id}>
                  <Table.Cell className="whitespace-nowrap font-medium">
                    <Link href={p.worker ? `/workers/${encodeURIComponent(p.worker)}` : `/pools/${encodeURIComponent(p.name)}`} className="text-kumo-link hover:underline">
                      {p.name}
                    </Link>
                  </Table.Cell>
                  <Table.Cell>
                    <Badge variant="secondary">{p.runtime}</Badge>
                  </Table.Cell>
                  <Table.Cell className="whitespace-nowrap">
                    <Status pool={p} />
                  </Table.Cell>
                  <Table.Cell className="text-sm">{p.apps.length}</Table.Cell>
                  <Table.Cell>
                    <TodayRequests report={usage.data} pool={p.name} />
                  </Table.Cell>
                  <Table.Cell>
                    <ClipboardText text={p.id} size="sm" className="font-mono" />
                  </Table.Cell>
                  <Table.Cell title={fullDate(p.created_on)} className="whitespace-nowrap text-sm text-kumo-subtle">
                    {ago(p.created_on)}
                  </Table.Cell>
                  <Table.Cell className="text-right">
                    {!p.worker && p.apps.length + p.d1.length + p.kv.length + p.r2.length === 0 && <DeletePool pool={p} onDone={pools.reload} />}
                  </Table.Cell>
                </Table.Row>
              ))}
            </Table.Body>
          </Table>
        </LayerCard>
      )}
      <div className="mb-6">
        <TierUsage all title="Workers Free usage, all of Homeflare" />
      </div>
      <LayerCard>
        <LayerCard.Secondary>Deploy with Wrangler</LayerCard.Secondary>
        <LayerCard.Primary>
          <WranglerSetup domain={domain} />
        </LayerCard.Primary>
      </LayerCard>
    </>
  );
}

function Status({ pool }: { pool: Pool }) {
  if (pool.running === undefined) return <span className="text-sm text-kumo-subtle">—</span>;
  if (pool.running === pool.instances) return <Badge variant="green">Running</Badge>;
  if (pool.running > 0)
    return (
      <Badge variant="orange">
        {pool.running}/{pool.instances} running
      </Badge>
    );
  return <Badge variant="secondary">Stopped</Badge>;
}

// Creates a workerd pool. A celld pool comes with its Worker (Create a
// Worker, New pool, celld).
function CreatePool({ onDone }: { onDone: () => void }) {
  const [open, setOpen] = useState(false);
  const [name, setName] = useState("");
  const [busy, setBusy] = useState(false);
  const error = poolNameError(name);
  const create = async (e: FormEvent) => {
    e.preventDefault();
    setBusy(true);
    try {
      await api.createPool(name.trim());
      toasts.add({ title: `Pool ${name.trim()} created`, variant: "success" });
      setOpen(false);
      setName("");
      onDone();
    } catch (err) {
      notifyError(err, "Couldn't create the pool");
    } finally {
      setBusy(false);
    }
  };
  return (
    <Dialog.Root open={open} onOpenChange={setOpen}>
      <Dialog.Trigger
        render={(p) => (
          <Button {...p} variant="primary" icon={PlusIcon}>
            Create
          </Button>
        )}
      />
      <Dialog size="base" className="p-6">
        <Dialog.Title className="mb-4 text-lg font-semibold">Create a workerd pool</Dialog.Title>
        <form onSubmit={create} className="flex flex-col gap-4">
          <Input label="Name" placeholder="shop" className="w-full font-mono" value={name} onChange={(e) => setName(e.target.value.toLowerCase())} error={error} autoFocus />
          <p className="text-sm text-kumo-subtle">
            A celld pool comes with its Worker: create the Worker and pick New pool, celld, or deploy with {"CLOUDFLARE_ACCOUNT_ID=celld_<worker>"}.
          </p>
          <div className="flex justify-end gap-2">
            <Button type="button" onClick={() => setOpen(false)}>
              Cancel
            </Button>
            <Button type="submit" variant="primary" loading={busy} disabled={!name.trim() || !!error}>
              Create
            </Button>
          </div>
        </form>
      </Dialog>
    </Dialog.Root>
  );
}

// Deletes an empty pool: its instances stop, and its bucket (with any
// Durable Objects left by Workers deleted without their data) goes.
function DeletePool({ pool, onDone }: { pool: Pool; onDone: () => void }) {
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const del = async () => {
    setBusy(true);
    try {
      await api.deletePool(pool.name);
      toasts.add({ title: `Pool ${pool.name} deleted`, variant: "success" });
      setOpen(false);
      onDone();
    } catch (e) {
      notifyError(e, `Couldn't delete the pool ${pool.name}`);
    } finally {
      setBusy(false);
    }
  };
  return (
    <Dialog.Root open={open} onOpenChange={setOpen}>
      <Dialog.Trigger
        render={(p) => (
          <Button {...p} size="sm" variant="secondary-destructive" icon={TrashIcon}>
            Delete
          </Button>
        )}
      />
      <Dialog size="base" className="p-6">
        <Dialog.Title className="mb-2 text-lg font-semibold">Delete the pool {pool.name}?</Dialog.Title>
        <p className="text-sm">
          Its workerd instances stop, and its bucket is deleted with anything left in it, such as Durable Objects of Workers deleted without their
          data. Its account ID stops working.
        </p>
        <div className="mt-4 flex justify-end gap-2">
          <Button onClick={() => setOpen(false)}>Cancel</Button>
          <Button variant="destructive" loading={busy} onClick={del}>
            Delete pool
          </Button>
        </div>
      </Dialog>
    </Dialog.Root>
  );
}

// TodayRequests is a pool's requests today against Workers Free's 100,000.
function TodayRequests({ report, pool }: { report?: UsageReport; pool: string }) {
  const n = report?.groups.find((g) => g.pool === pool)?.metrics.requests?.today;
  const limit = report?.tiers.find((t) => t.name === "min")?.daily?.requests ?? 100_000;
  if (n === undefined) return <span className="text-kumo-subtle">—</span>;
  const pct = (n / limit) * 100;
  const tone = pct >= 100 ? "bg-kumo-danger" : pct >= 70 ? "bg-kumo-warning" : "bg-kumo-success";
  return (
    <div className="flex w-28 flex-col gap-1" title={`${n.toLocaleString()} of Workers Free's ${limit.toLocaleString()} a day`}>
      <span className="text-sm tabular-nums">{n.toLocaleString()}</span>
      <div className="h-1 w-full overflow-hidden rounded-full bg-kumo-tint">
        <div className={`h-full rounded-full ${tone}`} style={{ width: `${Math.min(100, Math.max(n > 0 ? 3 : 0, pct))}%` }} />
      </div>
    </div>
  );
}

/** One workerd pool: its account, Workers, storage and instances. */
export function PoolPage({ name }: { name: string }) {
  const pools = useLoad(api.pools);
  const usage = useLoad(() => api.usage());
  const p = pools.data?.find((x) => x.name === name || x.id === name);
  if (p?.worker) return <Redirect replace to={`/workers/${encodeURIComponent(p.worker)}`} />;
  const list = (items: string[], href?: (s: string) => string) =>
    items.length === 0 ? (
      <span className="text-kumo-subtle">None</span>
    ) : (
      items.map((s, i) => (
        <span key={s}>
          {i > 0 && ", "}
          {href ? (
            <Link href={href(s)} className="text-kumo-link hover:underline">
              {s}
            </Link>
          ) : (
            <span className="font-mono">{s}</span>
          )}
        </span>
      ))
    );
  return (
    <>
      <PageHeader
        above={
          <Breadcrumbs>
            <Breadcrumbs.Link href="/pools">Pools</Breadcrumbs.Link>
            <Breadcrumbs.Separator />
            <Breadcrumbs.Current>{name}</Breadcrumbs.Current>
          </Breadcrumbs>
        }
        title={
          <span className="flex items-center gap-3">
            {name}
            {p && <Status pool={p} />}
          </span>
        }
        description={p && `A ${p.runtime} pool: its Workers run together and share its D1, KV and R2. Restarting one of its Workers (its Settings) restarts the whole pool, one instance at a time.`}
      />
      {pools.error && <Banner variant="error">{pools.error.message}</Banner>}
      {pools.loading && !pools.data && <Loader />}
      {pools.data && !p && <Banner variant="error">There's no pool called {name}.</Banner>}
      {p && (
        <LayerCard className="mb-6">
          <LayerCard.Primary>
            <dl className="grid grid-cols-[7rem_minmax(0,1fr)] items-center gap-x-3 gap-y-3 text-sm md:grid-cols-[10rem_1fr]">
              <dt className="text-kumo-subtle">Account ID</dt>
              <dd className="min-w-0">
                <ClipboardText text={p.id} size="sm" className="max-w-full font-mono" />
              </dd>
              <dt className="text-kumo-subtle">Workers</dt>
              <dd>{list(p.apps, (a) => `/workers/${encodeURIComponent(a)}`)}</dd>
              <dt className="text-kumo-subtle">Requests today</dt>
              <dd>
                <TodayRequests report={usage.data} pool={p.name} />
              </dd>
              <dt className="text-kumo-subtle">D1</dt>
              <dd>{list(p.d1)}</dd>
              <dt className="text-kumo-subtle">KV</dt>
              <dd>{list(p.kv)}</dd>
              <dt className="text-kumo-subtle">R2</dt>
              <dd>{list(p.r2)}</dd>
              <dt className="text-kumo-subtle">Instances</dt>
              <dd className="break-all font-mono">{list(p.units ?? [])}</dd>
              <dt className="text-kumo-subtle">Storage</dt>
              <dd className="break-all font-mono">{p.bucket}</dd>
              <dt className="text-kumo-subtle">Created</dt>
              <dd title={fullDate(p.created_on)}>{ago(p.created_on)}</dd>
            </dl>
          </LayerCard.Primary>
        </LayerCard>
      )}
      {p && <TierUsage pool={p.name} title="Workers Free usage, this pool" />}
    </>
  );
}
