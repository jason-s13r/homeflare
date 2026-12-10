import { GroupDiagram, ProcessDiagram } from "../components/process-diagram";
import { groupPath, groupProcesses, isUp, type GroupKind, type ProcessGroup } from "../components/process-groups";
import { ProcessOutput } from "./process-output";
import { Fragment, useEffect, useMemo, useState } from "react";
import { Link, useLocation, useSearch } from "wouter";
import {
  Badge,
  Banner,
  Breadcrumbs,
  Empty,
  Input,
  LayerCard,
  Loader,
  Select,
  Table,
  Tabs,
} from "@cloudflare/kumo";
import {
  ArrowSquareOutIcon,
  CpuIcon,
  CubeIcon,
  NetworkIcon,
  GearSixIcon,
  PackageIcon,
} from "@phosphor-icons/react";
import { api, type Process, type ProcessKind, type ProcessList } from "../api";
import { useLoad, workerPath } from "../lib";
import { PageHeader } from "../components/page-header";
import {
  formatBytes,
  formatCPU,
  OutputPanel,
  ResourcesPanel,
} from "../components/process-views";

const filters = {
  all: "Everything",
  container: "Containers",
  unit: "systemd user services",
  homeflare: "Homeflare's own",
};
const sorts = {
  name: "Sort by name",
  cpu: "Sort by CPU",
  mem: "Sort by memory",
};

function useProcesses() {
  const data = useLoad(api.processes);
  useEffect(() => {
    const t = setInterval(() => data.reload(), 10_000);
    return () => clearInterval(t);
  }, [data.reload]);
  return data;
}

export function ProcessesPage() {
  const { data, error } = useProcesses();
  const [filter, setFilter] = useState("all");
  const [sort, setSort] = useState("name");
  const [query, setQuery] = useState("");
  const q = query.trim().toLowerCase();

  const list = useMemo(() => {
    const all = (data?.processes ?? []).filter(
      (p) =>
        (filter === "all" ||
          (filter === "homeflare" ? p.homeflare : p.kind === filter)) &&
        (!q ||
          [p.name, p.image, p.description, p.pod, ...p.services]
            .join(" ")
            .toLowerCase()
            .includes(q)),
    );
    const running = (p: Process) =>
      p.state === "running" || p.state === "active" ? 0 : 1;
    return all.sort(
      (a, b) =>
        running(a) - running(b) ||
        (sort === "cpu"
          ? (b.sample?.cpu ?? -1) - (a.sample?.cpu ?? -1)
          : sort === "mem"
            ? (b.sample?.mem ?? -1) - (a.sample?.mem ?? -1)
            : a.name.localeCompare(b.name)),
    );
  }, [data, filter, sort, q]);
  // Pods (and containers sharing a network) together, like a Worker's parts.
  const grouped = useMemo(() => groupProcesses(list), [list]);

  return (
    <>
      <PageHeader
        title="Processes"
        description="The containers and systemd user services on this machine: what they use, and what they write."
      />
      {error && <Banner variant="error">{error.message}</Banner>}
      {!data ? (
        !error && <Loader />
      ) : (
        <>
          <MachineCard data={data} />
          {Object.entries(data.errors).map(([kind, msg]) => (
            <Banner key={kind} variant="alert" className="mt-4">
              {kind === "container" ? "Containers: " : "systemd services: "}
              {msg}
            </Banner>
          ))}
          <div className="mt-6 flex flex-wrap items-center gap-2">
            <div className="min-w-full flex-1 sm:min-w-64">
              <Input
                className="w-full"
                aria-label="Search processes"
                placeholder="Search by name, image, pod or service"
                value={query}
                onChange={(e) => setQuery(e.target.value)}
              />
            </div>
            <Select
              aria-label="Show"
              className="w-52"
              items={filters}
              value={filter}
              onValueChange={(v) => setFilter(String(v))}
            />
            <Select
              aria-label="Sort"
              className="w-44"
              items={sorts}
              value={sort}
              onValueChange={(v) => setSort(String(v))}
            />
          </div>
          <LayerCard className="mt-3 p-0">
            {list.length === 0 ? (
              <Empty
                size="sm"
                icon={<PackageIcon size={32} className="text-kumo-inactive" />}
                title="Nothing to show"
                description={
                  q || filter !== "all"
                    ? "Nothing matches."
                    : "No containers or user services found."
                }
              />
            ) : (
              <Table>
                <Table.Header>
                  <Table.Row>
                    <Table.Head>Name</Table.Head>
                    <Table.Head>Used by</Table.Head>
                    <Table.Head className="text-right">CPU</Table.Head>
                    <Table.Head className="text-right">Memory</Table.Head>
                    <Table.Head className="hidden text-right lg:table-cell">
                      Network in / out
                    </Table.Head>
                  </Table.Row>
                </Table.Header>
                <Table.Body>
                  {grouped.groups.map((g) => (
                    <Fragment key={`${g.kind}:${g.name}`}>
                      <GroupRow g={g} />
                      {g.members.map((p) => (
                        <ProcessRow key={p.key} p={p} nested />
                      ))}
                    </Fragment>
                  ))}
                  {grouped.alone.map((p) => (
                    <ProcessRow key={p.key} p={p} />
                  ))}
                </Table.Body>
              </Table>
            )}
          </LayerCard>
          {!data.sampling && (
            <p className="mt-3 text-xs text-kumo-subtle">
              Resource sampling is off on this platform.
            </p>
          )}
        </>
      )}
    </>
  );
}

function stateBadge(p: Process) {
  const up = p.state === "running" || p.state === "active";
  return up ? null : <Badge variant="secondary">{p.state}</Badge>;
}

function GroupRow({ g }: { g: ProcessGroup }) {
  const up = g.members.filter(isUp).length;
  const sum = (f: (s: NonNullable<Process["sample"]>) => number) =>
    g.members.reduce((n, p) => n + (p.sample && f(p.sample) > 0 ? f(p.sample) : 0), 0);
  return (
    <Table.Row className="bg-kumo-tint/40">
      <Table.Cell>
        <div className="flex items-center gap-2">
          {g.kind === "pod" ? <CubeIcon className="shrink-0" aria-label="Pod" /> : <NetworkIcon className="shrink-0" aria-label="Network" />}
          <Link href={groupPath(g)} className="font-medium text-kumo-link hover:underline">
            {g.kind} {g.name}
          </Link>
          <Badge variant={up === g.members.length ? "green" : up ? "orange" : "red"}>
            {up}/{g.members.length} up
          </Badge>
        </div>
      </Table.Cell>
      <Table.Cell className="text-xs text-kumo-subtle">{g.networks.join(", ")}</Table.Cell>
      <Table.Cell className="text-right tabular-nums">{formatCPU(sum((s) => s.cpu))}</Table.Cell>
      <Table.Cell className="text-right tabular-nums">{formatBytes(sum((s) => s.mem))}</Table.Cell>
      <Table.Cell className="hidden lg:table-cell" />
    </Table.Row>
  );
}

function ProcessRow({ p, nested }: { p: Process; nested?: boolean }) {
  const s = p.sample;
  return (
    <Table.Row>
      <Table.Cell className={nested ? "pl-8" : undefined}>
        <div className="flex items-center gap-2">
          {p.kind === "container" ? (
            <PackageIcon
              className="shrink-0 text-kumo-subtle"
              aria-label="Container"
            />
          ) : (
            <GearSixIcon
              className="shrink-0 text-kumo-subtle"
              aria-label="systemd service"
            />
          )}
          <Link
            href={`/processes/${p.kind}/${encodeURIComponent(p.name)}`}
            className="font-mono text-sm text-kumo-link hover:underline"
          >
            {p.name}
          </Link>
          {stateBadge(p)}
          {p.pod && !nested && <Badge variant="outline">pod {p.pod}</Badge>}
        </div>
        <div className="ml-6 truncate text-xs text-kumo-subtle">
          {p.kind === "container" ? p.image : p.description}
        </div>
      </Table.Cell>
      <Table.Cell>
        <UsedBy p={p} />
      </Table.Cell>
      <Table.Cell className="text-right tabular-nums">
        {s ? formatCPU(s.cpu) : "—"}
      </Table.Cell>
      <Table.Cell className="text-right tabular-nums">
        {s ? formatBytes(s.mem) : "—"}
      </Table.Cell>
      <Table.Cell className="hidden text-right tabular-nums lg:table-cell">
        {s && s.net_rx >= 0
          ? `${formatBytes(s.net_rx, true)} / ${formatBytes(s.net_tx, true)}`
          : "—"}
      </Table.Cell>
    </Table.Row>
  );
}

function UsedBy({ p }: { p: Process }) {
  const parts: React.ReactNode[] = [];
  if (p.worker)
    parts.push(
      <Link
        key="w"
        href={workerPath(p.worker, "runtime")}
        className="text-kumo-link hover:underline"
      >
        Worker {p.worker}
      </Link>,
    );
  for (const h of p.services)
    parts.push(
      <Link
        key={h}
        href={`/services/${h}`}
        className="font-mono text-kumo-link hover:underline"
      >
        {h}
      </Link>,
    );
  if (parts.length === 0 && p.homeflare && !p.worker)
    parts.push(
      <span key="h" className="text-kumo-subtle">
        Homeflare
      </span>,
    );
  if (parts.length === 0) return <span className="text-kumo-subtle">—</span>;
  return (
    <div className="flex flex-wrap gap-x-3 gap-y-0.5 text-sm">{parts}</div>
  );
}

function Meter({ value, label }: { value: number; label: string }) {
  const pct = Math.max(0, Math.min(100, value));
  return (
    <div>
      <div className="mb-1 flex justify-between text-sm">
        <span className="text-kumo-subtle">{label}</span>
        <span className="tabular-nums">{Math.round(pct)}%</span>
      </div>
      <div
        className="h-2 overflow-hidden rounded-full bg-kumo-tint"
        role="meter"
        aria-label={label}
        aria-valuenow={Math.round(pct)}
        aria-valuemin={0}
        aria-valuemax={100}
      >
        <div
          className={`h-full rounded-full ${pct > 90 ? "bg-kumo-danger" : pct > 75 ? "bg-kumo-warning" : "bg-kumo-brand"}`}
          style={{ width: `${pct}%` }}
        />
      </div>
    </div>
  );
}

function MachineCard({ data }: { data: ProcessList }) {
  const { info, sample } = data.host;
  const cpus = info?.cpus ?? 1;
  const running = data.processes.filter(
    (p) => p.state === "running" || p.state === "active",
  ).length;
  return (
    <LayerCard className="p-0">
      <LayerCard.Secondary className="flex items-center justify-between gap-4">
        <div className="flex items-center gap-2 font-medium">
          <CpuIcon />
          {info?.hostname ?? "This machine"}
        </div>
        <Link
          href="/processes/host/host"
          className="inline-flex items-center gap-1 text-sm text-kumo-link hover:underline"
        >
          History <ArrowSquareOutIcon />
        </Link>
      </LayerCard.Secondary>
      <LayerCard.Primary className="grid gap-6 p-4 md:grid-cols-[1fr_1fr_1.2fr]">
        <Meter
          label={`CPU, ${cpus} cores`}
          value={sample ? sample.cpu / cpus : 0}
        />
        <Meter
          label={
            sample && sample.mem_limit > 0
              ? `Memory, ${formatBytes(sample.mem)} of ${formatBytes(sample.mem_limit)}`
              : "Memory"
          }
          value={
            sample && sample.mem_limit > 0
              ? (sample.mem / sample.mem_limit) * 100
              : 0
          }
        />
        <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-0.5 text-sm">
          <dt className="text-kumo-subtle">System</dt>
          <dd className="truncate">{info?.distribution || "—"}</dd>
          <dt className="text-kumo-subtle">Kernel</dt>
          <dd className="truncate font-mono text-xs leading-5">
            {info?.kernel || "—"}
          </dd>
          <dt className="text-kumo-subtle">Podman</dt>
          <dd>{info?.podman_version || "—"}</dd>
          <dt className="text-kumo-subtle">Running</dt>
          <dd>
            {running} of {data.processes.length}
          </dd>
        </dl>
      </LayerCard.Primary>
    </LayerCard>
  );
}

// A process's page, or a pod's or network's (its containers together).
export function ProcessPage(props: { kind: ProcessKind; name: string }) {
  const { data } = useLoad(api.processes);
  const k = props.kind as string;
  if (k === "pod" || k === "network") return <GroupPage kind={k} name={props.name} data={data} />;
  return <ProcessDetail {...props} />;
}

function ProcessDetail({
  kind,
  name,
}: {
  kind: ProcessKind;
  name: string;
}) {
  const { data } = useLoad(api.processes);
  const host = kind === "host";
  const p = data?.processes.find((x) => x.kind === kind && x.name === name);
  // The tab is in the URL (?tab=), so links to a tab work from anywhere.
  const search = useSearch();
  const [, navigate] = useLocation();
  const tab = new URLSearchParams(search).get("tab") ?? "overview";
  const setTab = (t: string) =>
    navigate(`/processes/${kind}/${encodeURIComponent(name)}${t === "overview" ? "" : `?tab=${t}`}`);
  const title = host ? (data?.host.info?.hostname ?? "This machine") : name;
  return (
    <>
      <PageHeader
        above={
          <Breadcrumbs>
            <Breadcrumbs.Link href="/processes">Processes</Breadcrumbs.Link>
            <Breadcrumbs.Separator />
            <Breadcrumbs.Current>{title}</Breadcrumbs.Current>
          </Breadcrumbs>
        }
        title={<span className={host ? "" : "font-mono"}>{title}</span>}
        description={
          host ? (
            data?.host.info ? (
              `${data.host.info.distribution} · ${data.host.info.cpus} cores · ${formatBytes(data.host.info.mem_total)} memory`
            ) : (
              "The machine Homeflare runs on."
            )
          ) : p ? (
            <span className="inline-flex flex-wrap items-center gap-x-2 gap-y-1">
              <span>
                {kind === "container" ? "Container" : "systemd user service"}
                {p.kind === "container" && p.image ? ` · ${p.image}` : ""}
                {p.description ? ` · ${p.description}` : ""}
                {p.pod ? ` · pod ${p.pod}` : ""}
                {p.unit ? ` · ${p.unit}` : ""}
              </span>
              {stateBadge(p)}
              {(p.worker || p.services.length > 0) && (
                <span className="inline-flex items-center gap-1">
                  · <UsedBy p={p} />
                </span>
              )}
            </span>
          ) : data ? (
            `There's no ${kind === "unit" ? "user service" : "container"} called ${name} right now.`
          ) : (
            ""
          )
        }
      />
      {host ? (
        <ResourcesPanel kind="host" name="host" cpus={data?.host.info?.cpus} />
      ) : (
        <>
          <Tabs
            variant="underline"
            value={tab}
            onValueChange={(v) => setTab(String(v))}
            tabs={[
              { value: "overview", label: "Overview" },
              { value: "resources", label: "Resources" },
              { value: "output", label: "Output" },
            ]}
          />
          <div className="mt-4">
            {tab === "overview" && <ProcessDiagram kind={kind} name={name} />}
            {tab === "resources" && <ResourcesPanel kind={kind} name={name} />}
            {tab === "output" && (
              <OutputPanel kind={kind as "container" | "unit"} name={name} />
            )}
          </div>
        </>
      )}
    </>
  );
}

// A pod, or containers sharing a network: its parts together, like a Worker.
function GroupPage({ kind, name, data }: { kind: GroupKind; name: string; data?: ProcessList }) {
  const search = useSearch();
  const [, navigate] = useLocation();
  const tab = new URLSearchParams(search).get("tab") ?? "overview";
  const g = data && groupProcesses(data.processes).groups.find((x) => x.kind === kind && x.name === name);
  const up = g ? g.members.filter(isUp).length : 0;
  return (
    <>
      <PageHeader
        above={
          <Breadcrumbs>
            <Breadcrumbs.Link href="/processes">Processes</Breadcrumbs.Link>
            <Breadcrumbs.Separator />
            <Breadcrumbs.Current>
              {kind} {name}
            </Breadcrumbs.Current>
          </Breadcrumbs>
        }
        title={
          <span>
            <span className="font-mono">{name}</span> <span className="text-base font-normal text-kumo-subtle">{kind}</span>
          </span>
        }
        description={
          g
            ? `${g.members.length} containers, ${up} up${g.networks.length ? ` · network ${g.networks.join(", ")}` : ""}${g.attached.size ? ` · ${g.attached.size} joined by network` : ""}`
            : data
              ? `There's no ${kind} called ${name} right now.`
              : ""
        }
      />
      {!data && <Loader />}
      {g && (
        <>
          <Tabs
            variant="underline"
            value={tab}
            onValueChange={(v) => navigate(groupPath(g, v === "overview" ? "" : String(v)))}
            tabs={[
              { value: "overview", label: "Overview" },
              { value: "output", label: "Output" },
            ]}
          />
          <div className="mt-4">
            {tab === "overview" && (
              <>
                <GroupDiagram group={g} />
                <LayerCard className="mt-4 p-0">
                  <Table>
                    <Table.Header>
                      <Table.Row>
                        <Table.Head>Name</Table.Head>
                        <Table.Head>Used by</Table.Head>
                        <Table.Head className="text-right">CPU</Table.Head>
                        <Table.Head className="text-right">Memory</Table.Head>
                        <Table.Head className="hidden text-right lg:table-cell">Network in / out</Table.Head>
                      </Table.Row>
                    </Table.Header>
                    <Table.Body>
                      {g.members.map((p) => (
                        <ProcessRow key={p.key} p={p} nested />
                      ))}
                    </Table.Body>
                  </Table>
                </LayerCard>
              </>
            )}
            {tab === "output" && <ProcessOutput only={g.members.map((p) => `${p.kind}:${p.name}`)} />}
          </div>
        </>
      )}
    </>
  );
}
