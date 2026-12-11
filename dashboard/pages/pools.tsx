import { useState, type FormEvent } from "react";
import { Link } from "wouter";
import { Badge, Banner, Button, ClipboardText, Empty, Input, LayerCard, Loader, Select } from "@cloudflare/kumo";
import { CirclesThreeIcon, PlusIcon } from "@phosphor-icons/react";
import { api, type Pool } from "../api";
import { ago, fullDate, notifyError, toasts, useLoad } from "../lib";
import { PageHeader } from "../components/page-header";
import { AccountIdTable, WranglerSetup } from "../components/account-ids";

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
        description="Workers in a pool run together in a workerd cluster and share its D1 databases, KV namespaces and R2 buckets. A pool is what Cloudflare calls an account: deploy into one with its id as CLOUDFLARE_ACCOUNT_ID."
      />
      {pools.error && <Banner variant="error">{pools.error.message}</Banner>}
      <h2 className="mb-2 text-base font-semibold">Account IDs</h2>
      <LayerCard className="mb-4 p-0">
        <AccountIdTable pools={pools.data} />
      </LayerCard>
      <LayerCard className="mb-8">
        <LayerCard.Secondary>Deploy with Wrangler</LayerCard.Secondary>
        <LayerCard.Primary>
          <WranglerSetup domain={domain} />
        </LayerCard.Primary>
      </LayerCard>
      <h2 className="mb-2 text-base font-semibold">Pools</h2>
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
        {pools.data?.map((p) => <PoolCard key={p.id} pool={p} onChange={pools.reload} />)}
      </div>
      <form onSubmit={create} className="mt-6 flex items-end gap-2">
        <Input label="New pool" placeholder="shop" className="w-64 font-mono" value={name} onChange={(e) => setName(e.target.value)} />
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
            <span className="flex items-center gap-1" title="The account id for Wrangler and the API">
              Account ID <ClipboardText text={pool.id} size="sm" className="font-mono" />
            </span>
            <span title={fullDate(pool.created_on)}>created {ago(pool.created_on)}</span>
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
