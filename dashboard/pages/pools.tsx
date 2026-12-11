import { useState, type FormEvent } from "react";
import { Link } from "wouter";
import { Badge, Banner, Button, ClipboardText, Dialog, Empty, Input, LayerCard, Loader, Select } from "@cloudflare/kumo";
import { CirclesThreeIcon, PlusIcon, TrashIcon } from "@phosphor-icons/react";
import { api, type Pool } from "../api";
import { ago, fullDate, notifyError, toasts, useLoad } from "../lib";
import { PageHeader } from "../components/page-header";
import { PoolTable, WranglerSetup } from "../components/account-ids";

const kinds = { d1: "D1 database", kv: "KV namespace", r2: "R2 bucket" } as const;
type Kind = keyof typeof kinds;

// Pools are Homeflare's Cloudflare accounts: Workers in a pool share one
// workerd cluster and its D1, KV and R2. The pool's id is the account id
// Wrangler deploys with.
export function PoolsPage({ domain }: { domain: string }) {
  const pools = useLoad(api.pools);
  const [name, setName] = useState("");
  const [busy, setBusy] = useState(false);
  const create = async (e: FormEvent) => {
    e.preventDefault();
    setBusy(true);
    try {
      await api.createPool(name.trim());
      toasts.add({ title: `Pool ${name.trim()} created`, variant: "success" });
      setName("");
      pools.reload();
    } catch (err) {
      notifyError(err, "Couldn't create the pool");
    } finally {
      setBusy(false);
    }
  };
  return (
    <>
      <PageHeader
        title="Pools"
        description="A pool is an account: deploy into one with its ID as CLOUDFLARE_ACCOUNT_ID, and it decides the runtime. A workerd pool runs many Workers together in a workerd cluster, sharing its D1, KV and R2. A celld pool is one Worker in a celld fleet of its own, named after it."
      />
      {pools.error && <Banner variant="error">{pools.error.message}</Banner>}
      <LayerCard className="mb-4 p-0">
        <PoolTable pools={pools.data} />
      </LayerCard>
      <LayerCard className="mb-8">
        <LayerCard.Secondary>Deploy with Wrangler</LayerCard.Secondary>
        <LayerCard.Primary>
          <WranglerSetup domain={domain} />
        </LayerCard.Primary>
      </LayerCard>
      <h2 className="mb-2 text-base font-semibold">workerd pools</h2>
      {pools.loading && !pools.data && <Loader />}
      {pools.data && pools.data.length === 0 && (
        <LayerCard>
          <LayerCard.Primary>
            <Empty
              icon={<CirclesThreeIcon size={40} className="text-kumo-inactive" />}
              title="No pools yet"
              description="Create one below, or move a Worker into the pool default from its Settings."
            />
          </LayerCard.Primary>
        </LayerCard>
      )}
      <div className="flex flex-col gap-4">
        {pools.data?.filter((p) => !p.worker).map((p) => <PoolCard key={p.id} pool={p} onChange={pools.reload} />)}
      </div>
      <form onSubmit={create} className="mt-6 flex items-end gap-2">
        <Input label="New workerd pool" placeholder="shop" className="w-64 font-mono" value={name} onChange={(e) => setName(e.target.value)} />
        <Button type="submit" icon={PlusIcon} loading={busy} disabled={!name.trim()}>
          Create pool
        </Button>
      </form>
    </>
  );
}

function PoolCard({ pool, onChange }: { pool: Pool; onChange: () => void }) {
  const [kind, setKind] = useState<Kind>("d1");
  const [name, setName] = useState("");
  const [busy, setBusy] = useState(false);
  const create = async (e: FormEvent) => {
    e.preventDefault();
    setBusy(true);
    try {
      await api.createStore(pool.id, kind, name.trim());
      toasts.add({ title: `${kinds[kind]} ${name.trim()} created in ${pool.name}`, variant: "success" });
      setName("");
      onChange();
    } catch (err) {
      notifyError(err, `Couldn't create the ${kinds[kind]}`);
    } finally {
      setBusy(false);
    }
  };
  const empty = pool.apps.length + pool.d1.length + pool.kv.length + pool.r2.length === 0;
  const list = (title: string, items: string[], href: (x: string) => string | undefined) => (
    <div>
      <div className="mb-1 text-xs font-medium uppercase tracking-wide text-kumo-subtle">{title}</div>
      {items.length === 0 ? (
        <span className="text-sm text-kumo-subtle">None</span>
      ) : (
        <div className="flex flex-wrap gap-1">
          {items.map((x) => {
            const to = href(x);
            return to ? (
              <Link key={x} href={to}>
                <Badge variant="outline">{x}</Badge>
              </Link>
            ) : (
              <Badge key={x} variant="outline">
                {x}
              </Badge>
            );
          })}
        </div>
      )}
    </div>
  );
  return (
    <LayerCard id={pool.name}>
      <LayerCard.Secondary>
        <div className="flex flex-wrap items-center justify-between gap-2">
          <span className="font-semibold">{pool.name}</span>
          <span className="flex flex-wrap items-center gap-3 text-sm text-kumo-subtle">
            <span>
              {pool.instances} instance{pool.instances === 1 ? "" : "s"} of {pool.runtime}
            </span>
            {pool.running !== undefined &&
              (pool.running === pool.instances ? (
                <Badge variant="green">Running</Badge>
              ) : pool.running > 0 ? (
                <Badge variant="orange">
                  {pool.running}/{pool.instances} running
                </Badge>
              ) : (
                <Badge variant="secondary">Stopped</Badge>
              ))}
            <span className="flex items-center gap-1" title="The account id for Wrangler and the API">
              Account ID <ClipboardText text={pool.id} size="sm" className="font-mono" />
            </span>
            <span title={fullDate(pool.created_on)}>created {ago(pool.created_on)}</span>
            {empty && <DeletePool pool={pool} onDone={onChange} />}
          </span>
        </div>
      </LayerCard.Secondary>
      <LayerCard.Primary>
        <div className="grid gap-4 md:grid-cols-4">
          {list("Workers", pool.apps, (a) => `/workers/${a}`)}
          {list("D1", pool.d1, () => "/d1")}
          {list("KV", pool.kv, () => "/kv")}
          {list("R2", pool.r2, (b) => `/r2/${b}`)}
        </div>
        <form onSubmit={create} className="mt-4 flex flex-wrap items-end gap-2 border-t border-kumo-line pt-4">
          <Select label="New" className="w-44" items={kinds} value={kind} onValueChange={(v) => setKind(v as Kind)} />
          <Input
            label="Name"
            className="w-64 font-mono"
            placeholder={kind === "kv" ? "SESSIONS" : "my-data"}
            value={name}
            onChange={(e) => setName(e.target.value)}
          />
          <Button type="submit" loading={busy} disabled={!name.trim()}>
            Create in {pool.name}
          </Button>
          <span className="text-xs text-kumo-subtle">Any Worker of the pool can bind it.</span>
        </form>
      </LayerCard.Primary>
    </LayerCard>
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
