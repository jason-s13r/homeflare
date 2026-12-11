import { TierUsage } from "../components/tier-usage";
import { useEffect, useState } from "react";
import { Link } from "wouter";
import { Banner, Breadcrumbs, Button, Empty, Input, LayerCard, Loader, Table } from "@cloudflare/kumo";
import { KeyIcon } from "@phosphor-icons/react";
import { api, type KVKey } from "../api";
import { useLoad } from "../lib";
import { PageHeader } from "../components/page-header";
import { CreateStore } from "../components/create-store";
import { useAccountId, WorkerLink } from "./d1";
import { PoolTag } from "../components/pool-tag";

export function KVPage() {
  const acct = useAccountId();
  const { data, error, loading, reload } = useLoad(async () => (acct ? api.kvNamespaces(acct) : undefined), [acct]);
  return (
    <>
      <PageHeader
        title="KV namespaces"
        description="Created here, by wrangler kv namespace create, or on first deploy. In a workerd pool a namespace is shared by the pool's Workers; otherwise its keys live with the celld Worker that binds it."
        actions={<CreateStore kind="kv" onDone={reload} />}
      />
      <div className="mb-6">
        <TierUsage all metrics={["kv_reads", "kv_writes", "kv_deletes", "kv_lists"]} title="Workers Free usage, all of Homeflare" />
      </div>
      {error && <Banner variant="error">{error.message}</Banner>}
      {(loading || !acct) && !data && <Loader />}
      {data && data.length === 0 && (
        <LayerCard>
          <LayerCard.Primary>
            <Empty icon={<KeyIcon size={40} className="text-kumo-inactive" />} title="No KV namespaces yet" description="Bind a KV namespace in a Worker's Wrangler config and deploy it." />
          </LayerCard.Primary>
        </LayerCard>
      )}
      {data && data.length > 0 && (
        <LayerCard className="p-0">
          <Table>
            <Table.Header>
              <Table.Row>
                <Table.Head>Title</Table.Head>
                <Table.Head>Worker</Table.Head>
                <Table.Head>ID</Table.Head>
              </Table.Row>
            </Table.Header>
            <Table.Body>
              {data.map((n) => (
                <Table.Row key={n.id}>
                  <Table.Cell>
                    <Link href={`/kv/${n.id}`} className="font-medium text-kumo-link hover:underline">
                      {n.title}
                    </Link>
                  </Table.Cell>
                  <Table.Cell>
                    {n.homeflare_pool ? <PoolTag pool={n.homeflare_pool} /> : <WorkerLink name={n.homeflare_worker} />}
                  </Table.Cell>
                  <Table.Cell className="font-mono text-xs text-kumo-subtle">{n.id}</Table.Cell>
                </Table.Row>
              ))}
            </Table.Body>
          </Table>
        </LayerCard>
      )}
    </>
  );
}

// One namespace: its keys, by prefix, and a key's value.
export function KVNamespacePage({ id }: { id: string }) {
  const acct = useAccountId();
  const list = useLoad(async () => (acct ? api.kvNamespaces(acct) : undefined), [acct]);
  const ns = list.data?.find((n) => n.id === id);
  const [prefix, setPrefix] = useState("");
  const [search, setSearch] = useState("");
  const [keys, setKeys] = useState<KVKey[]>([]);
  const [cursor, setCursor] = useState<string>();
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string>();
  const [open, setOpen] = useState<string>();

  const load = async (more?: string) => {
    if (!acct) return;
    setLoading(true);
    setError(undefined);
    try {
      const page = await api.kvKeys(acct, id, search, more);
      setKeys((k) => (more ? [...k, ...page.keys] : page.keys));
      setCursor(page.cursor);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setLoading(false);
    }
  };
  useEffect(() => {
    void load();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [acct, id, search]);

  return (
    <>
      <PageHeader
        title={ns?.title ?? id}
        above={
          <Breadcrumbs>
            <Breadcrumbs.Link href="/kv">KV namespaces</Breadcrumbs.Link>
            <Breadcrumbs.Separator />
            <Breadcrumbs.Current>{ns?.title ?? id}</Breadcrumbs.Current>
          </Breadcrumbs>
        }
        description={
          <span>
            Read-only here; Workers write through their binding, or use <code>wrangler kv key put --remote</code>.{" "}
            {ns?.homeflare_worker && (
              <>
                Lives with <WorkerLink name={ns.homeflare_worker} />.
              </>
            )}
            {ns?.homeflare_pool && (
              <>
                Shared by the Workers of <PoolTag pool={ns.homeflare_pool} />
              </>
            )}
          </span>
        }
      />
      <LayerCard className="p-0">
        <form
          className="flex gap-2 border-b border-kumo-line p-3"
          onSubmit={(e) => {
            e.preventDefault();
            setSearch(prefix.trim());
          }}
        >
          <Input className="w-full" aria-label="Key prefix" placeholder="Filter by key prefix" value={prefix} onChange={(e) => setPrefix(e.target.value)} />
          <Button type="submit" variant="secondary">
            Search
          </Button>
        </form>
        {error && <Banner variant="error">{error}</Banner>}
        {keys.length === 0 && loading && (
          <div className="flex justify-center p-6">
            <Loader />
          </div>
        )}
        {keys.length === 0 && !loading && !error && <Empty size="sm" title={search ? "No keys with that prefix" : "No keys"} />}
        <div className="divide-y divide-kumo-line">
          {keys.map((k) => (
            <div key={k.name}>
              <button
                type="button"
                onClick={() => setOpen(open === k.name ? undefined : k.name)}
                className="flex w-full items-center justify-between gap-3 px-4 py-2 text-left hover:bg-kumo-tint/50"
              >
                <code className="min-w-0 truncate font-mono text-sm">{k.name}</code>
                {k.expiration && (
                  <span className="shrink-0 text-xs text-kumo-subtle">expires {new Date(k.expiration * 1000).toLocaleString()}</span>
                )}
              </button>
              {open === k.name && acct && <Value url={api.kvValueURL(acct, id, k.name)} metadata={k.metadata} />}
            </div>
          ))}
        </div>
        {cursor && (
          <div className="flex justify-center border-t border-kumo-line p-3">
            <Button size="sm" loading={loading} onClick={() => load(cursor)}>
              Load more
            </Button>
          </div>
        )}
      </LayerCard>
      {ns && (ns.homeflare_pool || ns.homeflare_worker) && (
        <div className="mt-6">
          <TierUsage
            title={ns.homeflare_pool ? `KV in the pool ${ns.homeflare_pool}: Workers Free usage` : `KV for ${ns.homeflare_worker}: Workers Free usage`}
            pool={ns.homeflare_pool}
            app={ns.homeflare_pool ? undefined : ns.homeflare_worker}
            metrics={["kv_reads", "kv_writes", "kv_deletes", "kv_lists"]}
          />
        </div>
      )}
    </>
  );
}

const MAX_SHOWN = 64 * 1024;

function Value({ url, metadata }: { url: string; metadata?: unknown }) {
  const [text, setText] = useState<string>();
  const [info, setInfo] = useState("");
  useEffect(() => {
    let stale = false;
    fetch(url, { credentials: "same-origin" })
      .then(async (r) => {
        const b = await r.arrayBuffer();
        if (stale) return;
        const bytes = new Uint8Array(b);
        const t = new TextDecoder("utf-8", { fatal: false }).decode(bytes.slice(0, MAX_SHOWN));
        const binary = /[\u0000-\u0008\u000e-\u001f]/.test(t.slice(0, 2048));
        let shown = binary ? "(binary value)" : t;
        try {
          if (!binary && bytes.length <= MAX_SHOWN) shown = JSON.stringify(JSON.parse(t), null, 2);
        } catch {
          // not JSON: as is
        }
        setText(shown);
        setInfo(`${bytes.length.toLocaleString()} bytes${bytes.length > MAX_SHOWN ? `, first ${MAX_SHOWN / 1024} KB shown` : ""}`);
      })
      .catch((e) => !stale && setText(`Couldn't read the value: ${e}`));
    return () => {
      stale = true;
    };
  }, [url]);
  return (
    <div className="bg-kumo-tint/30 px-4 pb-3 pt-1">
      {text === undefined ? (
        <Loader />
      ) : (
        <>
          <div className="mb-1 flex justify-between text-xs text-kumo-subtle">
            <span>{info}</span>
            <a href={url} download className="text-kumo-link hover:underline">
              Download
            </a>
          </div>
          <pre className="max-h-96 overflow-auto rounded bg-kumo-base p-3 font-mono text-xs ring ring-kumo-line">{text}</pre>
          {metadata != null && (
            <pre className="mt-2 overflow-auto rounded bg-kumo-base p-2 font-mono text-xs text-kumo-subtle ring ring-kumo-line">
              metadata: {JSON.stringify(metadata)}
            </pre>
          )}
        </>
      )}
    </div>
  );
}

export function WorkflowsPage() {
  const acct = useAccountId();
  const { data, error, loading } = useLoad(async () => (acct ? api.workflows(acct) : undefined), [acct]);
  const apps = useLoad(api.apps);
  const poolOf = (script: string) => apps.data?.find((a) => a.name === script && a.runtime_name === "pool")?.pool;
  return (
    <>
      <PageHeader
        title="Workflows"
        description="Registered by wrangler deploy. On celld a Workflow's instances are cells in its Worker's fleet; in a pool they run in the Worker's own Workflow engine, and only there can a Workflow run on a schedule. Their runs show in the Worker's logs."
      />
      {error && <Banner variant="error">{error.message}</Banner>}
      {(loading || !acct) && !data && <Loader />}
      {data && data.length === 0 && (
        <LayerCard>
          <LayerCard.Primary>
            <Empty title="No Workflows yet" description="Add a workflows entry to a Worker's Wrangler config and deploy it." />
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
                <Table.Head>Class</Table.Head>
                <Table.Head>Schedule</Table.Head>
                <Table.Head>Runs</Table.Head>
              </Table.Row>
            </Table.Header>
            <Table.Body>
              {data.map((w) => (
                <Table.Row key={w.id}>
                  <Table.Cell className="font-medium">{w.name}</Table.Cell>
                  <Table.Cell>
                    <WorkerLink name={w.script_name} />
                    <PoolTag pool={poolOf(w.script_name)} />
                  </Table.Cell>
                  <Table.Cell className="font-mono text-xs">{w.class_name}</Table.Cell>
                  <Table.Cell className="font-mono text-xs">
                    {w.schedules?.length ? w.schedules.map((s) => s.cron).join(", ") : <span className="font-sans text-kumo-subtle">—</span>}
                  </Table.Cell>
                  <Table.Cell>
                    <Link
                      href={
                        poolOf(w.script_name)
                          ? `/workers/${encodeURIComponent(w.script_name)}/logs`
                          : `/workers/${encodeURIComponent(w.script_name)}/logs?where=${encodeURIComponent(`cell=__Workflow.${w.script_name}`)}`
                      }
                      className="text-sm text-kumo-link hover:underline"
                    >
                      Logs
                    </Link>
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
