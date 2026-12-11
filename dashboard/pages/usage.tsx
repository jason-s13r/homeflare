import { Badge, Banner, LayerCard, Loader, Table } from "@cloudflare/kumo";
import { CheckCircleIcon, WarningCircleIcon } from "@phosphor-icons/react";
import { api, type UsageReport, type UsageVerdict } from "../api";
import { useLoad } from "../lib";
import { PageHeader } from "../components/page-header";

const labels: Record<string, string> = {
  requests: "Requests",
  d1_rows_read: "D1 rows read",
  d1_rows_written: "D1 rows written",
  d1_queries: "D1 queries",
  kv_reads: "KV reads",
  kv_writes: "KV writes",
  kv_deletes: "KV deletes",
  kv_lists: "KV lists",
  r2_class_a: "R2 class A",
  r2_class_b: "R2 class B",
};

const n = (v: number) => Intl.NumberFormat(undefined, { notation: v >= 1e6 ? "compact" : "standard", maximumFractionDigits: 1 }).format(v);

// Usage against Cloudflare's plans, per pool (a Cloudflare account): would
// these Workers fit on Workers Free, within Paid's included usage, and what
// would Paid cost. A guide only: Homeflare doesn't enforce any of it.
export function UsagePage() {
  const report = useLoad(() => api.usage());
  const r = report.data;
  return (
    <>
      <PageHeader
        title="Usage"
        description="This month's usage of each pool against Cloudflare's plans: min is Workers Free, mid the Paid plan's included usage, max the Paid plan billed beyond it. A guide for moving to Cloudflare; Homeflare never limits Workers by it."
      />
      {report.error && <Banner variant="error">{report.error.message}</Banner>}
      {report.loading && !r && <Loader />}
      {r && (
        <>
          <p className="mb-4 text-sm text-kumo-subtle">
            {r.month}, day {Math.ceil(r.days_elapsed)} of {r.days_in_month}. {r.metered} Plan allowances as of {r.tiers_as_of}: check Cloudflare's pricing before relying on them.
          </p>
          <div className="flex flex-col gap-6">
            {r.groups.map((g) => (
              <Group key={g.pool} report={r} group={g} />
            ))}
          </div>
        </>
      )}
    </>
  );
}

function Group({ report, group }: { report: UsageReport; group: UsageReport["groups"][number] }) {
  const used = Object.keys(labels).filter((m) => group.metrics[m]?.month);
  return (
    <LayerCard>
      <LayerCard.Secondary>
        <div className="flex flex-wrap items-center justify-between gap-2">
          <span className="font-semibold">{group.pool === "homeflare" ? "Workers outside pools" : `Pool ${group.pool}`}</span>
          <span className="text-sm text-kumo-subtle">{(group.apps ?? []).join(", ") || "No Workers"}</span>
        </div>
      </LayerCard.Secondary>
      <LayerCard.Primary>
        <div className="mb-4 grid gap-3 md:grid-cols-3">
          {group.verdicts.map((v) => (
            <VerdictCard key={v.tier} verdict={v} plan={report.tiers.find((t) => t.name === v.tier)?.plan ?? v.tier} />
          ))}
        </div>
        {used.length === 0 ? (
          <p className="text-sm text-kumo-subtle">No usage counted this month.</p>
        ) : (
          <Table>
            <Table.Header>
              <Table.Row>
                <Table.Head>Metric</Table.Head>
                <Table.Head>Today</Table.Head>
                <Table.Head>Busiest day</Table.Head>
                <Table.Head>Month so far</Table.Head>
                <Table.Head>Month projected</Table.Head>
                <Table.Head>Free a day</Table.Head>
                <Table.Head>Paid a month</Table.Head>
                <Table.Head>Top Workers</Table.Head>
              </Table.Row>
            </Table.Header>
            <Table.Body>
              {used.map((m) => {
                const x = group.metrics[m];
                const free = report.tiers[0]?.daily?.[m] ?? report.tiers[0]?.monthly?.[m];
                const paid = report.tiers[1]?.monthly?.[m];
                return (
                  <Table.Row key={m}>
                    <Table.Cell>{labels[m]}</Table.Cell>
                    <Table.Cell className="tabular-nums">{n(x.today)}</Table.Cell>
                    <Table.Cell className="tabular-nums">{n(x.max_day)}</Table.Cell>
                    <Table.Cell className="tabular-nums">{n(x.month)}</Table.Cell>
                    <Table.Cell className="tabular-nums">{n(x.projected)}</Table.Cell>
                    <Table.Cell className="tabular-nums text-kumo-subtle">
                      {free ? `${n(free)}${report.tiers[0]?.daily?.[m] ? "" : " /mo"}` : "—"}
                    </Table.Cell>
                    <Table.Cell className="tabular-nums text-kumo-subtle">{paid ? n(paid) : "—"}</Table.Cell>
                    <Table.Cell className="text-sm text-kumo-subtle">
                      {(x.top ?? []).slice(0, 3).map((t) => `${t.app} ${n(t.value)}`).join(", ")}
                    </Table.Cell>
                  </Table.Row>
                );
              })}
            </Table.Body>
          </Table>
        )}
      </LayerCard.Primary>
    </LayerCard>
  );
}

function VerdictCard({ verdict: v, plan }: { verdict: UsageVerdict; plan: string }) {
  return (
    <div className="rounded-lg border border-kumo-line p-3">
      <div className="flex items-center gap-2">
        {v.fits ? <CheckCircleIcon className="text-kumo-success" /> : <WarningCircleIcon className="text-kumo-danger" />}
        <span className="font-medium">{v.tier}</span>
        <span className="text-sm text-kumo-subtle">{plan}</span>
      </div>
      <div className="mt-1 text-sm">
        {v.fits ? "Fits" : "Doesn't fit"}
        {v.worst && v.percent > 0 && (
          <span className="text-kumo-subtle">
            {" "}
            · {labels[v.worst] ?? v.worst} at {v.percent}%
          </span>
        )}
      </div>
      {v.over && v.over.length > 0 && (
        <div className="mt-1 flex flex-wrap gap-1">
          {v.over.map((o) => (
            <Badge key={o} variant={v.fits ? "outline" : "destructive"}>
              over: {o}
            </Badge>
          ))}
        </div>
      )}
      {v.cost_usd ? <div className="mt-1 text-sm text-kumo-subtle">About ${v.cost_usd.toFixed(2)} for the month</div> : null}
    </div>
  );
}
