import { Fragment, useMemo, useState } from "react";
import { Badge, Banner, Button, DropdownMenu, Empty, Input, LayerCard, Loader, Select } from "@cloudflare/kumo";
import {
  ArrowClockwiseIcon,
  BugIcon,
  CaretDownIcon,
  CaretRightIcon,
  CheckCircleIcon,
  DotsThreeIcon,
  EyeSlashIcon,
  ListMagnifyingGlassIcon,
  ShieldWarningIcon,
  WarningCircleIcon,
  type Icon,
} from "@phosphor-icons/react";
import { Link } from "wouter";
import { api, type App, type Issue, type IssueKind, type IssueStatus, type Issues } from "../api";
import { notifyError, servicePath, useLoad, workerPath } from "../lib";
import { Section } from "./worker";

const kinds: Record<IssueKind, { icon: Icon; label: string; color: string }> = {
  exception: { icon: BugIcon, label: "Exception", color: "text-kumo-danger" },
  status: { icon: WarningCircleIcon, label: "Error response", color: "text-kumo-danger" },
  scan: { icon: ShieldWarningIcon, label: "Vulnerability scan", color: "text-kumo-warning" },
};

const statusItems = { active: "Active", resolved: "Resolved", ignored: "Ignored", all: "All statuses" };
const kindItems = { all: "All types", exception: "Exceptions", status: "Error responses", scan: "Scans" };
const rangeItems = { "24h": "Last 24 hours", "7d": "Last 7 days", "30d": "Last 30 days" };

function since(ms: number) {
  const s = (ms - Date.now()) / 1000;
  const rtf = new Intl.RelativeTimeFormat(undefined, { numeric: "auto" });
  for (const [u, n] of [["day", 86400], ["hour", 3600], ["minute", 60]] as const)
    if (Math.abs(s) >= n) return rtf.format(Math.round(s / n), u);
  return "just now";
}

// Issues: the app's exceptions, error responses and scanner probes, grouped
// from its stored logs, each one active, resolved or ignored.
// Several sources (a pod's Workers and services) are merged into one list.
export function IssuesTab({ app, sources }: { app?: App; sources?: string[] }) {
  const [range, setRange] = useState("7d");
  const srcs = sources ?? (app ? [app.name] : []);
  const key = srcs.join(",");
  const { data, loading, error, reload, setData } = useLoad(
    () =>
      Promise.all(srcs.map((s) => api.issues(s, range).then((d) => ({ ...d, issues: d.issues.map((i) => ({ ...i, source: s })) })))).then(
        (all): Issues => ({
          since: Math.min(...all.map((d) => d.since)),
          until: Math.max(...all.map((d) => d.until)),
          bucket_ms: all[0]?.bucket_ms ?? 0,
          issues: all.flatMap((d) => d.issues).sort((a, b) => b.last_seen - a.last_seen),
        }),
      ),
    [key, range],
  );
  const many = srcs.length > 1;
  const [status, setStatus] = useState("active");
  const [kind, setKind] = useState("all");
  const [query, setQuery] = useState("");
  const [open, setOpen] = useState<string>();

  const issues = data?.issues ?? [];
  const shown = useMemo(() => {
    const q = query.trim().toLowerCase();
    return issues.filter(
      (i) =>
        (status === "all" || i.status === status) &&
        (kind === "all" || i.kind === kind) &&
        (!q || `${i.title} ${i.frame ?? ""} ${i.sample}`.toLowerCase().includes(q)),
    );
  }, [issues, status, kind, query]);

  const active = issues.filter((i) => i.status === "active");
  const latest = Math.max(0, ...issues.map((i) => i.last_seen));

  const set = async (i: Issue, s: IssueStatus) => {
    try {
      await api.setIssue(i.source!, i.id, s);
      setData((d) =>
        d && {
          ...d,
          issues: d.issues.map((x) => (x.id === i.id && x.source === i.source ? { ...x, status: s, regressed: false, status_at: Date.now() } : x)),
        },
      );
    } catch (e) {
      notifyError(e, "Couldn't update the issue");
    }
  };

  return (
    <>
      <div className="mb-4 grid grid-cols-2 gap-3 lg:grid-cols-4">
        <Stat label="Latest occurrence" value={latest ? since(latest) : "—"} />
        <Stat label="Active issues" value={active.length} tone={active.length ? "danger" : undefined} />
        <Stat label="Active occurrences" value={active.reduce((n, i) => n + i.count, 0).toLocaleString()} />
        <Stat label="Resolved issues" value={issues.filter((i) => i.status === "resolved").length} />
      </div>
      <Section
        title="Issues"
        description="Exceptions, 5xx responses and scanner probes, grouped from this Worker's stored logs. Ids in messages are folded together."
        actions={
          <Button size="sm" icon={ArrowClockwiseIcon} loading={loading} onClick={reload}>
            Refresh
          </Button>
        }
      >
        <div className="flex flex-wrap items-center gap-2 border-b border-kumo-line px-4 py-3">
          <div className="min-w-full flex-1 sm:min-w-56">
            <Input className="w-full" aria-label="Search issues" placeholder="Search issues" value={query} onChange={(e) => setQuery(e.target.value)} />
          </div>
          <Select aria-label="Status" className="w-36" items={statusItems} value={status} onValueChange={(v) => setStatus(String(v))} />
          <Select aria-label="Type" className="w-40" items={kindItems} value={kind} onValueChange={(v) => setKind(String(v))} />
          <Select aria-label="Range" className="w-40" items={rangeItems} value={range} onValueChange={(v) => setRange(String(v))} />
        </div>
        {error && <Banner variant="error">{error.message}</Banner>}
        {!data && loading ? (
          <div className="flex justify-center p-8">
            <Loader />
          </div>
        ) : shown.length === 0 ? (
          <Empty
            size="sm"
            icon={<CheckCircleIcon size={32} className="text-kumo-inactive" />}
            title={issues.length ? "No matching issues" : "No issues"}
            description={issues.length ? "Try another status or type." : "Nothing has gone wrong in this range."}
          />
        ) : (
          <table className="w-full text-sm">
            <thead className="text-left text-xs text-kumo-subtle">
              <tr className="border-b border-kumo-line">
                <th className="w-8 py-2 pl-4" />
                <th className="w-full py-2 pr-4 font-medium">Issue</th>
                <th className="hidden py-2 pr-4 font-medium md:table-cell">Trend</th>
                <th className="py-2 pr-4 text-right font-medium">Events</th>
                <th className="hidden whitespace-nowrap py-2 pr-4 font-medium sm:table-cell">Last seen</th>
                <th className="w-10 py-2 pr-2" />
              </tr>
            </thead>
            <tbody>
              {shown.map((i) => (
                <Fragment key={i.id}>
                  <Row many={many} issue={i} open={open === `${i.source}:${i.id}`} onToggle={() => setOpen(open === `${i.source}:${i.id}` ? undefined : `${i.source}:${i.id}`)} onSet={(s) => set(i, s)} />
                  {open === `${i.source}:${i.id}` && data && <Detail issue={i} data={data} />}
                </Fragment>
              ))}
            </tbody>
          </table>
        )}
      </Section>
    </>
  );
}

function Stat(props: { label: string; value: string | number; tone?: "danger" }) {
  return (
    <LayerCard className="p-4">
      <div className="text-sm text-kumo-subtle">{props.label}</div>
      <div className={`mt-1 text-xl font-semibold tabular-nums ${props.tone ? "text-kumo-danger" : "text-kumo-default"}`}>{props.value}</div>
    </LayerCard>
  );
}

function Row(props: { many: boolean; issue: Issue; open: boolean; onToggle: () => void; onSet: (s: IssueStatus) => void }) {
  const i = props.issue;
  const k = kinds[i.kind];
  const Caret = props.open ? CaretDownIcon : CaretRightIcon;
  return (
    <tr className="cursor-pointer border-b border-kumo-line align-top hover:bg-kumo-tint/50" onClick={props.onToggle}>
      <td className="py-2.5 pl-4">
        <k.icon size={18} className={k.color} aria-label={k.label} />
      </td>
      <td className="max-w-0 py-2.5 pr-4">
        <div className="flex items-start gap-1">
          <Caret size={14} className="mt-0.5 shrink-0 text-kumo-subtle" />
          <div className="min-w-0">
            <div className="break-words font-medium text-kumo-default">{i.title}</div>
            {props.many && i.source && <div className="text-xs text-kumo-subtle">{sourceLabel(i.source)}</div>}
            <div className="mt-0.5 flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-kumo-subtle">
              {i.frame && <span className="font-mono">at {i.frame}</span>}
              {i.paths[0] && <span className="truncate font-mono">{i.paths[0].path}</span>}
              {i.status !== "active" && <Badge variant="secondary">{i.status}</Badge>}
              {i.regressed && <Badge variant="destructive">regressed</Badge>}
            </div>
          </div>
        </div>
      </td>
      <td className="hidden py-2.5 pr-4 md:table-cell">
        <Bars data={i.trend} className={i.kind === "scan" ? "fill-kumo-warning" : "fill-kumo-danger"} />
      </td>
      <td className="py-2.5 pr-4 text-right tabular-nums">{i.count.toLocaleString()}</td>
      <td className="hidden whitespace-nowrap py-2.5 pr-4 text-kumo-subtle sm:table-cell" title={new Date(i.last_seen).toLocaleString()}>
        {since(i.last_seen)}
      </td>
      <td className="py-1.5 pr-2" onClick={(e) => e.stopPropagation()}>
        <DropdownMenu>
          <DropdownMenu.Trigger render={(p) => <Button {...p} size="sm" variant="ghost" shape="square" icon={DotsThreeIcon} aria-label="Issue actions" />} />
          <DropdownMenu.Content align="end">
            {i.status !== "resolved" && (
              <DropdownMenu.Item icon={CheckCircleIcon} onClick={() => props.onSet("resolved")}>
                Resolve
              </DropdownMenu.Item>
            )}
            {i.status !== "ignored" && (
              <DropdownMenu.Item icon={EyeSlashIcon} onClick={() => props.onSet("ignored")}>
                Ignore
              </DropdownMenu.Item>
            )}
            {i.status !== "active" && (
              <DropdownMenu.Item icon={ArrowClockwiseIcon} onClick={() => props.onSet("active")}>
                Reopen
              </DropdownMenu.Item>
            )}
          </DropdownMenu.Content>
        </DropdownMenu>
      </td>
    </tr>
  );
}

// sourceLabel names a Worker or a service ("@<hostname>").
const sourceLabel = (s: string) => (s.startsWith("@") ? s.slice(1) : `Worker ${s}`);

function Detail({ issue: i, data }: { issue: Issue; data: Issues }) {
  return (
    <tr className="border-b border-kumo-line bg-kumo-tint/30">
      <td />
      <td colSpan={5} className="py-3 pr-4">
        <div className="mb-3">
          <Bars data={i.trend} height={56} className={i.kind === "scan" ? "fill-kumo-warning" : "fill-kumo-danger"} wide />
          <div className="mt-1 flex justify-between text-xs text-kumo-subtle">
            <span>{new Date(data.since).toLocaleString(undefined, { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" })}</span>
            <span>now</span>
          </div>
        </div>
        <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1.5 text-sm">
          <dt className="text-kumo-subtle">Latest</dt>
          <dd className="break-all font-mono text-xs leading-5">{i.sample}</dd>
          <dt className="text-kumo-subtle">First seen</dt>
          <dd>{new Date(i.first_seen).toLocaleString()}</dd>
          <dt className="text-kumo-subtle">Last seen</dt>
          <dd>{new Date(i.last_seen).toLocaleString()}</dd>
          {i.types.length > 0 && (
            <>
              <dt className="text-kumo-subtle">In</dt>
              <dd>{i.types.join(", ")}</dd>
            </>
          )}
          {i.paths.length > 0 && (
            <>
              <dt className="text-kumo-subtle">Paths</dt>
              <dd className="min-w-0">
                {i.paths.map((p) => (
                  <div key={p.path} className="flex gap-2 font-mono text-xs leading-5">
                    <span className="w-10 shrink-0 text-right tabular-nums text-kumo-subtle">{p.count}</span>
                    <span className="truncate">{p.path}</span>
                  </div>
                ))}
              </dd>
            </>
          )}
        </dl>
        <div className="mt-3">
          <Link
            href={
              i.source?.startsWith("@")
                ? `${servicePath(i.source.slice(1), "logs")}?issue=${i.id}`
                : workerPath(i.source ?? "", "logs", `issue=${i.id}`)
            }
            className="inline-flex items-center gap-1 text-sm text-kumo-link hover:underline"
          >
            <ListMagnifyingGlassIcon /> View its events in Logs
          </Link>
        </div>
      </td>
    </tr>
  );
}

// Bars: a small bar chart of counts, without axes.
function Bars({ data, height = 24, className, wide }: { data: number[]; height?: number; className: string; wide?: boolean }) {
  const max = Math.max(1, ...data);
  const w = 3;
  const gap = 1;
  return (
    <svg
      viewBox={`0 0 ${data.length * (w + gap)} ${height}`}
      preserveAspectRatio="none"
      className={wide ? "block w-full" : "block w-24"}
      style={{ height }}
      aria-hidden
    >
      {data.map((v, i) =>
        v ? (
          <rect key={i} x={i * (w + gap)} y={height - Math.max(1.5, (v / max) * height)} width={w} height={Math.max(1.5, (v / max) * height)} rx={0.5} className={className} />
        ) : (
          <rect key={i} x={i * (w + gap)} y={height - 1} width={w} height={1} className="fill-kumo-line" />
        ),
      )}
    </svg>
  );
}
