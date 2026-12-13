import type { ReactNode } from "react";
import { LayerCard, Loader } from "@cloudflare/kumo";
import { Link } from "wouter";
import { api, type UsageReport } from "../api";
import { useLoad } from "../lib";

// Usage against Cloudflare's Workers Free limits, for one Worker or one
// pool: a guide to whether it would fit, not a limit Homeflare enforces.

export const usageLabels: Record<string, string> = {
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

const fmt = (v: number) => Intl.NumberFormat(undefined, { notation: v >= 1e6 ? "compact" : "standard", maximumFractionDigits: 1 }).format(v);

/** A row of its own, for what the usage report doesn't meter. */
export type ExtraRow = { label: string; value: number; limit: number; per: "day" | "month" };

type Row = { key: string; label: string; value: number; limit: number; per: "day" | "month"; avg?: boolean; top?: { app: string; value: number }[] };

type Group = UsageReport["groups"][number];

// total adds groups' metrics together: Homeflare as a whole.
function total(gs: Group[]): Group {
  const metrics: Group["metrics"] = {};
  for (const g of gs)
    for (const [k, m] of Object.entries(g.metrics)) {
      const t = (metrics[k] ??= { today: 0, month: 0, projected: 0, max_day: 0, top: [] });
      t.today += m.today;
      t.month += m.month;
      t.projected += m.projected;
      t.max_day += m.max_day;
      t.top = [...(t.top ?? []), ...(m.top ?? [])].sort((a, b) => b.value - a.value);
    }
  return { pool: "", apps: gs.flatMap((g) => g.apps), metrics, verdicts: [] };
}

// rows works out each metric's figure: a pool's (or a Worker alone in its
// pool, or all of Homeflare) today and this month; a Worker sharing a
// pool, its share of the month, as a daily average for daily limits.
function rows(r: UsageReport, metrics: string[], app?: string, pool?: string, all?: boolean): Row[] {
  const free = r.tiers.find((t) => t.name === "min") ?? r.tiers[0];
  const group = all ? total(r.groups) : r.groups.find((g) => (pool ? g.pool === pool : app && g.apps.includes(app)));
  if (!free || !group) return [];
  const alone = all || !app || group.apps.length === 1;
  const out: Row[] = [];
  for (const k of metrics.length ? metrics : Object.keys(usageLabels)) {
    const m = group.metrics[k];
    const daily = free.daily?.[k];
    const monthly = free.monthly?.[k];
    if (!m || (daily === undefined && monthly === undefined)) continue;
    const month = alone ? m.month : (m.top?.find((s) => s.app === app)?.value ?? 0);
    const top = !app && group.apps.length > 1 ? m.top?.filter((s) => s.value > 0).map((s) => ({ app: s.app, value: (s.value / Math.max(1, m.month)) * 100 })) : undefined;
    if (daily !== undefined) {
      out.push(alone ? { key: k, label: usageLabels[k] ?? k, value: m.today, limit: daily, per: "day", top } : { key: k, label: usageLabels[k] ?? k, value: month / Math.max(1, r.days_elapsed), limit: daily, per: "day", avg: true });
    } else if (monthly !== undefined) {
      out.push({ key: k, label: usageLabels[k] ?? k, value: month, limit: monthly, per: "month", top });
    }
  }
  return out;
}

function Bar({ pct }: { pct: number }) {
  const tone = pct >= 100 ? "bg-kumo-danger" : pct >= 70 ? "bg-kumo-warning" : "bg-kumo-success";
  return (
    <div className="h-1.5 w-full overflow-hidden rounded-full bg-kumo-tint" role="presentation">
      <div className={`h-full rounded-full ${tone}`} style={{ width: `${Math.min(100, Math.max(pct > 0 ? 2 : 0, pct))}%` }} />
    </div>
  );
}

/**
 * Free-tier usage for a Worker (app) or a pool. metrics are the usage
 * report's keys to show; extra adds rows it doesn't meter.
 */
export function TierUsage({ app, pool, all, metrics = [], extra = [], title = "Workers Free usage", link = true, footer = true }: { app?: string; pool?: string; all?: boolean; metrics?: string[]; extra?: ExtraRow[]; title?: ReactNode; link?: boolean; footer?: boolean }) {
  const report = useLoad(() => api.usage());
  if (report.error) return null;
  let list: Row[] = report.data ? [...rows(report.data, metrics, app, pool, all), ...extra.map((e) => ({ key: e.label, ...e }))] : [];
  // A long list shows what's used (requests always).
  if (list.length > 4) list = list.filter((r) => r.value > 0 || r.key === "requests");
  // Each pool's usage is on its page.
  const poolOf = pool ?? (app ? report.data?.groups.find((g) => g.apps.includes(app))?.pool : undefined);
  const shared = report.data && app && !pool && (report.data.groups.find((g) => g.apps.includes(app))?.apps.length ?? 0) > 1;
  return (
    <LayerCard>
      <LayerCard.Secondary className="flex items-center justify-between gap-2">
        <span>{title}</span>
        {link && poolOf && (
          <Link href={`/pools/${encodeURIComponent(poolOf)}`} className="text-sm font-normal text-kumo-link hover:underline">
            Pool
          </Link>
        )}
      </LayerCard.Secondary>
      <LayerCard.Primary>
        {!report.data ? (
          <Loader />
        ) : list.length === 0 ? (
          <p className="text-sm text-kumo-subtle">Nothing metered yet.</p>
        ) : (
          <div className="flex flex-col gap-3">
            {list.map((r) => {
              const pct = r.limit ? (r.value / r.limit) * 100 : 0;
              return (
                <div key={r.key} className="flex flex-col gap-1">
                  <div className="flex items-baseline justify-between gap-2 text-sm">
                    <span>{r.label}</span>
                    <span className="tabular-nums text-kumo-subtle">
                      <span className="text-kumo-default">{fmt(Math.round(r.value))}</span> / {fmt(r.limit)} a {r.per}
                      {r.avg && " (avg)"}
                    </span>
                  </div>
                  <Bar pct={pct} />
                  {r.top && r.top.length > 0 && (
                    <div className="truncate text-xs text-kumo-subtle">
                      {r.top.slice(0, 3).map((t, i) => (
                        <span key={t.app}>
                          {i > 0 && ", "}
                          <Link href={`/workers/${encodeURIComponent(t.app)}`} className="hover:underline">{t.app}</Link> {t.value < 1 ? "<1" : Math.round(t.value)}%
                        </span>
                      ))}
                      {r.top.length > 3 && ` +${r.top.length - 3}`}
                    </div>
                  )}
                </div>
              );
            })}
            {footer && (
              <p className="text-xs text-kumo-subtle">
                {all && "Every pool added together; Cloudflare's limits are per account (pool). "}
              {!app ? "Daily figures are today's (UTC); Workers' shares are of the month. " : shared ? "This Worker's share of its pool: daily figures are this month's average. " : "Daily figures are today's (UTC). "}
              A guide to Cloudflare's limits; Homeflare doesn't enforce them.
            </p>
            )}
          </div>
        )}
      </LayerCard.Primary>
    </LayerCard>
  );
}
