import { useMemo } from "react";
import { Link, useLocation, useSearch } from "wouter";
import { Badge, Banner, Empty, LayerCard, Loader, Select, Table } from "@cloudflare/kumo";
import { PlugIcon } from "@phosphor-icons/react";
import { api } from "../api";
import { useLoad, workerPath } from "../lib";
import { PageHeader } from "../components/page-header";
import { bindingKinds } from "../components/worker-diagram";

type Row = { worker: string; name: string; type: string; target?: string; id?: string };

// Bindings: what every Worker is bound to, by type. The cross-Worker view
// of each kind, including those with no page of their own (rate limits,
// email, service bindings, static assets).
export function BindingsPage() {
  const apps = useLoad(api.apps);
  const search = useSearch();
  const [, navigate] = useLocation();
  const type = new URLSearchParams(search).get("type") ?? "all";

  const rows = useMemo(() => {
    const out: Row[] = [];
    for (const a of apps.data ?? []) if (!a.archived) for (const b of a.bindings ?? []) out.push({ worker: a.name, ...b });
    return out;
  }, [apps.data]);
  const types = useMemo(() => [...new Set(rows.map((r) => r.type))].sort((a, b) => label(a).localeCompare(label(b))), [rows]);
  const shown = type === "all" ? types : types.filter((t) => t === type);

  return (
    <>
      <PageHeader title="Bindings" description="What each Worker is bound to, by type. Open one to see the resource, or the Worker it's in." />
      <div className="mb-4">
        <Select
          aria-label="Binding type"
          className="w-60"
          items={{ all: "All types", ...Object.fromEntries(types.map((t) => [t, label(t)])) }}
          value={type}
          onValueChange={(v) => navigate(v === "all" ? "/bindings" : `/bindings?type=${v}`)}
        />
      </div>
      {apps.error && <Banner variant="error">{apps.error.message}</Banner>}
      {!apps.data && !apps.error && <Loader />}
      {apps.data && shown.length === 0 && (
        <LayerCard>
          <LayerCard.Primary>
            <Empty icon={<PlugIcon size={40} className="text-kumo-inactive" />} title="No bindings" description="Bindings in a Worker's Wrangler config show up here once it's deployed." />
          </LayerCard.Primary>
        </LayerCard>
      )}
      {shown.map((t) => {
        const k = bindingKinds[t];
        const list = rows.filter((r) => r.type === t).sort((a, b) => a.worker.localeCompare(b.worker) || a.name.localeCompare(b.name));
        const Icon = k?.icon ?? PlugIcon;
        return (
          <section key={t} className="mb-6">
            <h2 className="mb-2 flex items-center gap-2 text-base font-semibold">
              <Icon /> {label(t)} <Badge variant="secondary">{list.length}</Badge>
            </h2>
            <LayerCard className="p-0">
              <Table>
                <Table.Header>
                  <Table.Row>
                    <Table.Head>Worker</Table.Head>
                    <Table.Head>Binding</Table.Head>
                    <Table.Head>{t === "service" ? "Calls" : t === "ratelimit" ? "Limit" : "Resource"}</Table.Head>
                  </Table.Row>
                </Table.Header>
                <Table.Body>
                  {list.map((r) => {
                    const href = r.target ? k?.href?.(r.target, r.id) : undefined;
                    return (
                      <Table.Row key={`${r.worker}:${r.name}`}>
                        <Table.Cell>
                          <Link href={workerPath(r.worker)} className="text-kumo-link hover:underline">
                            {r.worker}
                          </Link>
                        </Table.Cell>
                        <Table.Cell className="font-mono text-sm">{r.name}</Table.Cell>
                        <Table.Cell className="text-sm">
                          {href ? (
                            <Link href={href} className="text-kumo-link hover:underline">
                              {r.target}
                            </Link>
                          ) : (
                            <span className="text-kumo-subtle">{r.target ?? "—"}</span>
                          )}
                        </Table.Cell>
                      </Table.Row>
                    );
                  })}
                </Table.Body>
              </Table>
            </LayerCard>
          </section>
        );
      })}
    </>
  );
}

const label = (t: string) => bindingKinds[t]?.label ?? t;
