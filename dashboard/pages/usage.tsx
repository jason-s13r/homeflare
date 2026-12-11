import { Banner, Loader } from "@cloudflare/kumo";
import { Link } from "wouter";
import { api } from "../api";
import { useLoad } from "../lib";
import { PageHeader } from "../components/page-header";
import { TierUsage } from "../components/tier-usage";

// Usage against Cloudflare's Workers Free limits: Homeflare as a whole, then
// each pool (a Cloudflare account). A guide for moving to Cloudflare only:
// Homeflare costs nothing and limits nothing by it.
export function UsagePage() {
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
                      <span className="font-semibold">{g.pool}</span>
                      <span className="text-sm text-kumo-subtle">
                        {g.apps.length === 1 && g.apps[0] === g.pool ? (
                          <>celld · <Link href={`/workers/${encodeURIComponent(g.pool)}`} className="text-kumo-link hover:underline">Worker</Link></>
                        ) : (
                          `workerd · ${g.apps.length} Worker${g.apps.length === 1 ? "" : "s"}`
                        )}
                      </span>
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
