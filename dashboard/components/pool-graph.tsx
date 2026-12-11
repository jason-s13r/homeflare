import type { ReactNode } from "react";
import {
  CirclesThreeIcon,
  CodeIcon,
  DatabaseIcon,
  GlobeHemisphereWestIcon,
  HouseIcon,
  KeyIcon,
  PackageIcon,
  ShippingContainerIcon,
} from "@phosphor-icons/react";
import { api, type App, type Pool, type Process } from "../api";
import { useLoad, workerPath } from "../lib";
import { Card, Diagram, Item, Rows, Section, Status, Sub, plural, upDot } from "./graph";
import { isUp } from "./process-groups";
import { ProcessGraph, stateDot } from "./process-diagram";
import { WorkerGraph } from "./worker-diagram";

/** A Worker as one box that opens to its diagram. */
export function WorkerSub({ app }: { app: App }) {
  const ok = app.runtime?.active && !app.stopped;
  return (
    <Sub
      icon={CodeIcon}
      title={app.name}
      href={workerPath(app.name)}
      meta={<Status label={ok ? "Running" : app.stopped ? "Stopped" : (app.runtime?.state ?? "—")} dot={ok ? "bg-kumo-success" : "bg-kumo-danger"} />}
      summary={`${plural(app.domains.length + (app.default_domain ? 1 : 0), "domain")} · ${plural(app.bindings.length, "binding")} · ${app.runtime_name === "pool" ? `pool ${app.pool ?? "default"}` : "celld"}`}
    >
      {() => <WorkerGraph app={app} />}
    </Sub>
  );
}

/** A container (or unit) as one box that opens to its diagram. */
export function ProcessSub({ p, label }: { p: Process; label?: ReactNode }) {
  return (
    <Sub
      icon={ShippingContainerIcon}
      title={label ?? p.name}
      href={`/processes/${p.kind}/${encodeURIComponent(p.name)}`}
      meta={<Status label={p.state} dot={isUp(p) ? "bg-kumo-success" : stateDot(p.state)} />}
      summary={<span className="font-mono">{p.image ?? p.description ?? p.kind}</span>}
    >
      {() => <ProcessGraph kind={p.kind} name={p.name} inPod />}
    </Sub>
  );
}

/** A workerd pool as one box that opens to its diagram. */
export function PoolSub({ pool }: { pool: Pool }) {
  return (
    <Sub
      icon={CirclesThreeIcon}
      title={`Pool ${pool.name}`}
      href="/pools"
      meta={<Status label={`${pool.running ?? 0}/${pool.instances} running`} dot={upDot(pool.running ?? 0, pool.instances)} />}
      summary={[plural(pool.apps.length, "Worker"), pool.d1.length && `${pool.d1.length} D1`, pool.kv.length && `${pool.kv.length} KV`, pool.r2.length && `${pool.r2.length} R2`].filter(Boolean).join(" · ")}
    >
      {() => <PoolGraph name={pool.name} />}
    </Sub>
  );
}

/**
 * A workerd pool: its Workers' domains on the left, the pool with each of
 * its Workers (each opening to its own diagram) in the middle, the data
 * its Workers share and the instances that run them on the right.
 */
export function PoolGraph({ name }: { name: string }) {
  const pools = useLoad(api.pools);
  const apps = useLoad(api.apps);
  const procs = useLoad(api.processes);
  const pool = pools.data?.find((p) => p.name === name);
  if (!pool || !apps.data) return <div className="h-24 w-72 animate-pulse rounded-lg bg-kumo-tint/40" />;
  const workers = pool.apps.map((a) => apps.data!.find((x) => x.name === a)).filter(Boolean) as App[];
  const domains = workers.flatMap((a) => [
    ...(a.default_domain ? [{ key: `${a.name}:d`, name: a.url.replace(/^https:\/\//, ""), app: a.name, public: false }] : []),
    ...a.domains.map((d) => ({ key: d.id, name: d.name, app: a.name, public: d.exposure === "public" })),
  ]);
  const instances = (procs.data?.processes ?? []).filter((p) => p.homeflare && new RegExp(`^homeflare-pool-${name}-\\d+$`).test(p.name));
  const stores = pool.d1.length + pool.kv.length + pool.r2.length;
  // A database's or namespace's page, through a Worker's binding to it.
  const idOf = (type: string, name: string) => workers.flatMap((a) => a.bindings).find((b) => b.type === type && b.target === name && b.id)?.id;
  const d1Href = (n: string) => (idOf("d1", n) ? `/d1/${idOf("d1", n)}` : "/d1");
  const kvHref = (n: string) => (idOf("kv_namespace", n) ? `/kv/${idOf("kv_namespace", n)}` : "/kv");
  const right: ReactNode[] = [
    <Card key="data" title="Data" count={stores}>
      {pool.d1.length > 0 && (
        <Section label="D1 databases">
          {pool.d1.map((n) => (
            <Item key={n} icon={DatabaseIcon} href={d1Href(n)}>{n}</Item>
          ))}
        </Section>
      )}
      {pool.kv.length > 0 && (
        <Section label="KV namespaces">
          {pool.kv.map((n) => (
            <Item key={n} icon={KeyIcon} href={kvHref(n)}>{n}</Item>
          ))}
        </Section>
      )}
      {pool.r2.length > 0 && (
        <Section label="R2 buckets">
          {pool.r2.map((n) => (
            <Item key={n} icon={PackageIcon} href={`/r2/${encodeURIComponent(n)}`}>{n}</Item>
          ))}
        </Section>
      )}
    </Card>,
    ...instances.map((p) => <ProcessSub key={p.key} p={p} />),
  ];
  return (
    <Diagram
      left={[
        <Card key="domains" title="Domains" count={domains.length}>
          <Section>
            {domains.map((d) => (
              <Item key={d.key} icon={d.public ? GlobeHemisphereWestIcon : HouseIcon} href={`https://${d.name}`} label={d.app}>
                {d.name}
              </Item>
            ))}
          </Section>
        </Card>,
      ]}
      center={[
        <Card key="pool" icon={CirclesThreeIcon} title={`workerd pool ${pool.name}`} href="/pools" meta={<Status label={`${pool.running ?? 0}/${pool.instances} running`} dot={upDot(pool.running ?? 0, pool.instances)} />}>
          <Rows rows={[["Account ID", <span className="font-mono text-xs">{pool.id}</span>], ["Workers", pool.apps.length]]} />
        </Card>,
        ...workers.map((a) => <WorkerSub key={a.name} app={a} />),
      ]}
      right={right}
    />
  );
}
