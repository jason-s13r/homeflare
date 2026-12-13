import { Banner, Loader } from "@cloudflare/kumo";
import { Link } from "wouter";
import { api, type Pool } from "../api";
import { useLoad } from "../lib";
import { PageHeader } from "../components/page-header";
import { TierUsage } from "../components/tier-usage";

// A pool's name and runtime, linking to its page (or its Worker's, for a
// celld pool of one).
function PoolTitle({ name, apps, pool }: { name: string; apps: string[]; pool?: Pool }) {
  const worker = pool?.worker;
  return (
    <>
      <Link href={worker ? `/workers/${encodeURIComponent(worker)}` : `/pools/${encodeURIComponent(name)}`} className="font-semibold text-kumo-link hover:underline">
        {name}
      </Link>
      <span className="text-sm text-kumo-subtle">
        {worker ? `${pool?.runtime ?? "celld"} · Worker` : `${pool?.runtime ?? "workerd"} · ${apps.length} Worker${apps.length === 1 ? "" : "s"}`}
      </span>
    </>
  );
}

// Usage against Cloudflare's Workers Free limits: Homeflare as a whole, then
// each pool (a Cloudflare account). A guide for moving to Cloudflare only:
// Homeflare costs nothing and limits nothing by it.
export function UsagePage() {
  const pools = useLoad(api.pools);
  const report = useLoad(() => api.usage());
  const r = report.data;
  return (
    <>
      <PageHeader title="Usage" description="Each pool's usage against Cloudflare's Workers Free limits, as a guide to whether its Workers would fit there. Homeflare never limits Workers by it." />
      {report.error && <Banner variant="error">{report.error.message}</Banner>}
      {report.loading && !r && <Loader />}
      {r && (
        <>
          <p className="mb-4 text-sm text-kumo-subtle">
            {r.month}, day {Math.ceil(r.days_elapsed)} of {r.days_in_month}. {r.metered} Limits as of {r.tiers_as_of}. Daily figures are today's (UTC); a Worker's share is of the month.
          </p>
          <div className="flex flex-col gap-6">
            <TierUsage all title="All of Homeflare, pools added together" link={false} footer={false} />
            <div className="grid gap-6 lg:grid-cols-2">
              {r.groups.map((g) => (
                <TierUsage
                  key={g.pool}
                  pool={g.pool}
                  link={false}
                  footer={false}
                  title={
                    <span className="flex flex-wrap items-baseline gap-2">
                      <PoolTitle name={g.pool} apps={g.apps} pool={pools.data?.find((p) => p.name === g.pool)} />
                    </span>
                  }
                />
              ))}
            </div>
          </div>
        </>
      )}
    </>
  );
}
