import { useState } from "react";
import { Badge, Button, Dialog, Empty, LayerCard, Table } from "@cloudflare/kumo";
import { ArrowCounterClockwiseIcon, CaretDownIcon, CaretRightIcon, GitCommitIcon, WarningIcon } from "@phosphor-icons/react";
import { api, type App, type Deployment } from "../api";
import { ago, fullDate, notifyError, short, toasts, useLoad } from "../lib";
import { formatMs, seriesColors, Sparkline } from "../components/charts";
import { Section } from "./worker";

const sourceLabel: Record<string, string> = {
  upload: "Upload",
  secrets: "Secret change",
  rollback: "Rollback",
  wrangler: "Wrangler",
  editor: "Editor",
  dashboard: "Dashboard",
  git: "Git",
  containers: "Container images",
  runtime: "Runtime move",
  queues: "Queue change",
  schedules: "Schedule change",
};

// Versions Homeflare makes itself after a deployment, with its build (a
// container image, queue or schedule changed, the Worker moved runtime):
// shown inside the deployment they follow.
const followUps = new Set(["containers", "runtime", "queues", "schedules"]);

type Group = { lead: Deployment; more: Deployment[] }; // more: newest first

// groups the deployments, oldest first, into deployments and the versions
// that followed each; newest group first.
function grouped(deps: Deployment[]): Group[] {
  const out: Group[] = [];
  for (const d of deps) {
    const g = out[out.length - 1];
    if (g && followUps.has(d.source ?? "") && d.build === g.lead.build) g.more.unshift(d);
    else out.push({ lead: d, more: [] });
  }
  return out.reverse();
}

export function DeploymentsTab({ app, onChange }: { app: App; onChange: () => void }) {
  const list = [...app.deployments].reverse();
  return (
    <>
    {list[0] && <ActiveDeployment app={app} dep={list[0]} />}
    <Section title="Deployments" description="Every deployment keeps its build, so you can roll back to any of them.">
      {list.length === 0 ? (
        <Empty size="sm" title="Not deployed yet" description="Secrets are saved and apply on the first deploy." />
      ) : (
        <Table>
          <Table.Header>
            <Table.Row>
              <Table.Head>Version</Table.Head>
              <Table.Head>Source</Table.Head>
              <Table.Head>Build</Table.Head>
              <Table.Head>Deployed</Table.Head>
              <Table.Head />
            </Table.Row>
          </Table.Header>
          <Table.Body>
            {grouped(app.deployments).map((g, i) => (
              <GroupRows key={g.lead.id} app={app} group={g} current={i === 0} onChange={onChange} />
            ))}
          </Table.Body>
        </Table>
      )}
    </Section>
    </>
  );
}

// The active deployment at a glance, as on Cloudflare: its version, and how
// it's doing over the last 24 hours.
function ActiveDeployment({ app, dep }: { app: App; dep: Deployment }) {
  const { data: m } = useLoad(() => api.metrics(app.name, "24h"), [app.name]);
  const t = m?.totals;
  const runs = t ? t.requests + t.scheduled : 0;
  const hour = m?.buckets.slice(-2) ?? [];
  const perSec = hour.reduce((n, b) => n + b.requests, 0) / 3600;
  const fields: [string, React.ReactNode][] = [
    ["Version", <code className="font-mono">{short(dep.id)}</code>],
    ["Deployed", <span title={fullDate(dep.created_on)}>{ago(dep.created_on)}</span>],
    ["Requests/sec", t ? `${perSec < 10 ? perSec.toFixed(2) : Math.round(perSec)} req/s` : "—"],
    ["Error rate", t ? `${runs ? ((t.errors / runs) * 100).toFixed(1) : "0"}%` : "—"],
    ["Median duration", t ? formatMs(t.p50_ms) : "—"],
  ];
  return (
    <LayerCard className="mb-4">
      <LayerCard.Secondary className="text-sm font-medium">Active deployment</LayerCard.Secondary>
      <LayerCard.Primary className="flex flex-row flex-wrap items-end gap-x-8 gap-y-3 p-4">
        {fields.map(([k, v]) => (
          <div key={k} className="min-w-24">
            <div className="text-xs text-kumo-subtle">{k}</div>
            <div className="mt-1 text-sm tabular-nums text-kumo-default">{v}</div>
          </div>
        ))}
        {m && (
          <div className="min-w-48 flex-1">
            <div className="text-xs text-kumo-subtle">Requests, last 24 hours</div>
            <Sparkline
              data={m.buckets.map((b) => [b.t, b.requests])}
              color={seriesColors.p50}
              height={36}
              label="Requests over the last 24 hours"
            />
          </div>
        )}
      </LayerCard.Primary>
    </LayerCard>
  );
}

// GroupRows is a deployment, and (opened) the versions that followed it.
// The group is active when its newest version is.
function GroupRows({ app, group, current, onChange }: { app: App; group: Group; current: boolean; onChange: () => void }) {
  const [open, setOpen] = useState(false);
  const n = group.more.length;
  const toggle = n > 0 && (
    <button
      type="button"
      className="flex items-center gap-1 text-xs text-kumo-subtle hover:text-kumo-default"
      onClick={() => setOpen(!open)}
      aria-expanded={open}
      title={open ? "Hide the versions that followed" : "Show the versions that followed"}
    >
      {open ? <CaretDownIcon /> : <CaretRightIcon />}+{n}
    </button>
  );
  return (
    <>
      <Row app={app} dep={group.lead} current={current} onChange={onChange} extra={toggle} />
      {open &&
        group.more.map((d, i) => (
          <Row key={d.id} app={app} dep={d} current={false} live={current && i === 0} onChange={onChange} nested />
        ))}
    </>
  );
}

function Row({
  app,
  dep,
  current,
  live,
  nested,
  extra,
  onChange,
}: {
  app: App;
  dep: Deployment;
  current: boolean;
  live?: boolean;
  nested?: boolean;
  extra?: React.ReactNode;
  onChange: () => void;
}) {
  return (
    <Table.Row className={nested ? "bg-kumo-tint/30" : undefined}>
      <Table.Cell>
        <span className={`flex items-center gap-2 ${nested ? "pl-5" : ""}`}>
          <code className={`font-mono ${nested ? "text-xs text-kumo-subtle" : "text-sm"}`}>{short(dep.id)}</code>
          {live && <Badge variant="outline">Running</Badge>}
          {extra}
          {current && <Badge variant="green">Active</Badge>}
          {!!dep.warnings?.length && (
            <span title={dep.warnings.join("\n")} className="text-kumo-warning">
              <WarningIcon size={16} />
            </span>
          )}
        </span>
      </Table.Cell>
      <Table.Cell className="max-w-0 md:max-w-sm">
        {dep.git ? <GitSource git={dep.git} /> : sourceLabel[dep.source ?? ""] ?? dep.source}
        {dep.env && (
          <Badge variant="outline" className="ml-2">
            {dep.env}
          </Badge>
        )}
      </Table.Cell>
      <Table.Cell>
        <code className="font-mono text-sm text-kumo-subtle">{short(dep.build)}</code>
      </Table.Cell>
      <Table.Cell>
        <span title={fullDate(dep.created_on)}>{ago(dep.created_on)}</span>
      </Table.Cell>
      <Table.Cell className="text-right">{!current && !nested && <RollbackButton app={app} dep={dep} onDone={onChange} />}</Table.Cell>
    </Table.Row>
  );
}

export function GitSource({ git }: { git: NonNullable<Deployment["git"]> }) {
  return (
    <span className="flex min-w-0 items-center gap-1.5" title={`${git.branch} @ ${git.commit}\n${git.message ?? ""}`}>
      <GitCommitIcon className="shrink-0 text-kumo-subtle" />
      <code className="shrink-0 font-mono text-sm">{git.commit.slice(0, 7)}</code>
      <span className="truncate">{git.message}</span>
    </span>
  );
}

function RollbackButton({ app, dep, onDone }: { app: App; dep: Deployment; onDone: () => void }) {
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const rollback = async () => {
    setBusy(true);
    try {
      const res = await api.rollback(app.name, dep.id);
      toasts.add({ title: "Rolled back", description: `${app.name} now runs build ${short(dep.build)}.`, variant: "success" });
      for (const m of res.messages.filter((m) => m.code === 10100)) {
        toasts.add({ title: "Runtime didn't start", description: m.message, variant: "warning" });
      }
      setOpen(false);
      onDone();
    } catch (e) {
      notifyError(e, "Rollback failed");
    } finally {
      setBusy(false);
    }
  };
  return (
    <Dialog.Root open={open} onOpenChange={setOpen}>
      <Dialog.Trigger
        render={(p) => (
          <Button {...p} size="sm" variant="ghost" icon={ArrowCounterClockwiseIcon}>
            Roll back
          </Button>
        )}
      />
      <Dialog className="p-6">
        <Dialog.Title className="text-lg font-semibold">Roll back {app.name}?</Dialog.Title>
        <Dialog.Description className="mt-2 text-kumo-subtle">
          Deploys build {short(dep.build)} again as a new version, with the current secrets.
        </Dialog.Description>
        <div className="mt-6 flex justify-end gap-2">
          <Dialog.Close render={(p) => <Button {...p}>Cancel</Button>} />
          <Button variant="primary" loading={busy} onClick={rollback}>
            Roll back
          </Button>
        </div>
      </Dialog>
    </Dialog.Root>
  );
}
