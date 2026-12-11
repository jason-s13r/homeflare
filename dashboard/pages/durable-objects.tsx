import { TierUsage } from "../components/tier-usage";
import { Fragment, useState } from "react";
import { Link } from "wouter";
import { Banner, Empty, LayerCard, Loader, Table } from "@cloudflare/kumo";
import { CaretDownIcon, CaretRightIcon, CubeIcon } from "@phosphor-icons/react";
import { api, type DONamespace } from "../api";
import { useLoad } from "../lib";
import { PageHeader } from "../components/page-header";
import { PoolTag } from "../components/pool-tag";
import { useAccountId, WorkerLink } from "./d1";

export function DurableObjectsPage() {
  const acct = useAccountId();
  const { data, error, loading } = useLoad(async () => (acct ? api.doNamespaces(acct) : undefined), [acct]);
  const [open, setOpen] = useState<string>();
  const apps = useLoad(api.apps);
  const poolOf = (script: string) => apps.data?.find((a) => a.name === script && a.runtime_name === "pool")?.pool;
  return (
    <>
      <PageHeader title="Durable Objects" description="Each Worker's Durable Object classes and their stored instances: in the Worker's fleet bucket on celld, in the pool's bucket in a pool." />
      {data && data.length > 0 && <DOUsage list={data} />}
      {error && <Banner variant="error">{error.message}</Banner>}
      {(loading || !acct) && !data && <Loader />}
      {data && data.length === 0 && (
        <LayerCard>
          <LayerCard.Primary>
            <Empty icon={<CubeIcon size={40} className="text-kumo-inactive" />} title="No Durable Object classes" description="Workers that declare Durable Objects show up here after they deploy." />
          </LayerCard.Primary>
        </LayerCard>
      )}
      {data && data.length > 0 && acct && (
        <LayerCard className="p-0">
          <Table>
            <Table.Header>
              <Table.Row>
                <Table.Head>Class</Table.Head>
                <Table.Head>Worker</Table.Head>
                <Table.Head>Namespace ID</Table.Head>
              </Table.Row>
            </Table.Header>
            <Table.Body>
              {data.map((ns) => (
                <Fragment key={ns.id}>
                  <Table.Row>
                    <Table.Cell>
                      <span className="flex items-center gap-2">
                        <button type="button" onClick={() => setOpen(open === ns.id ? undefined : ns.id)} aria-expanded={open === ns.id} aria-label="Show stored objects">
                          {open === ns.id ? <CaretDownIcon /> : <CaretRightIcon />}
                        </button>
                        <Link href={`/durable-objects/${encodeURIComponent(ns.id)}`} className="font-medium text-kumo-link hover:underline">
                          {ns.class}
                        </Link>
                      </span>
                    </Table.Cell>
                    <Table.Cell>
                      <WorkerLink name={ns.script} />
                      <PoolTag pool={poolOf(ns.script)} />
                    </Table.Cell>
                    <Table.Cell className="font-mono text-xs text-kumo-subtle">{ns.id}</Table.Cell>
                  </Table.Row>
                  {open === ns.id && (
                    <Table.Row>
                      <Table.Cell colSpan={3} className="bg-kumo-tint">
                        <Instances acct={acct} ns={ns} />
                      </Table.Cell>
                    </Table.Row>
                  )}
                </Fragment>
              ))}
            </Table.Body>
          </Table>
        </LayerCard>
      )}
    </>
  );
}

function Instances({ acct, ns }: { acct: string; ns: DONamespace }) {
  const { data, error } = useLoad(() => api.doObjects(acct, ns.id), [acct, ns.id]);
  if (error) return <Banner variant="error">{error.message}</Banner>;
  if (!data) return <Loader />;
  if (data.length === 0) return <p className="py-2 pl-6 text-sm text-kumo-subtle">No instances stored yet.</p>;
  return (
    <div className="py-1 pl-6">
      <div className="mb-2 text-sm text-kumo-subtle">
        {data.length.toLocaleString()} instance{data.length === 1 ? "" : "s"}
        {data.length >= 1000 && " (first 1000)"}
      </div>
      <ul className="space-y-1 font-mono text-xs">
        {data.map((o) => (
          <li key={o.id} className="break-all">
            {o.id}
          </li>
        ))}
      </ul>
    </div>
  );
}

// DOUsage is every class's last 24 hours against Workers Free's Durable
// Object requests (100,000 a day, alarms included).
function DOUsage({ list }: { list: DONamespace[] }) {
  const apps = [...new Set(list.map((n) => n.script))];
  const day = useLoad(() => Promise.all(apps.map((a) => api.doClassInvocations(a, 24).catch(() => []))), [apps.join(",")]);
  const n = (day.data ?? []).flat().reduce((a, r) => a + r.requests + r.alarms, 0);
  return (
    <div className="mb-6">
      <TierUsage title="Workers Free usage, all of Homeflare" metrics={["requests"]} all extra={day.data ? [{ label: "Durable Object requests (24 h)", value: n, limit: 100_000, per: "day" }] : []} />
    </div>
  );
}
