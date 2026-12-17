import { useEffect } from "react";
import { Link, Redirect, useLocation } from "wouter";
import { Badge, Banner, Breadcrumbs, Empty, LayerCard, Loader, Table, Tabs } from "@cloudflare/kumo";
import { CubeIcon } from "@phosphor-icons/react";
import { GroupIcon, groupKind } from "../components/group-icon";
import { api, type ProcessKind } from "../api";
import { podPath as podLink, podTabs, servicePath, useLoad, type PodTab } from "../lib";
import { PageHeader } from "../components/page-header";
import { GroupActions } from "../components/process-actions";
import { GroupDiagram } from "../components/process-diagram";
import { groupProcesses, homeflareGroup, homeflarePod, isUp, type ProcessGroup } from "../components/process-groups";
import { shownNetworks } from "../components/process-groups";
import { formatBytes, formatCPU } from "../components/process-views";
import { GroupRow, ProcessRow } from "./processes";
import { ProcessOutput } from "./process-output";
import { LogsTab } from "./worker-logs";
import { MetricsTab } from "./worker-metrics";
import { IssuesTab } from "./worker-issues";

function useGroups() {
  const data = useLoad(api.processes);
  const { reload } = data;
  // Keep states and resource use current.
  useEffect(() => {
    const t = setInterval(() => reload(), 15_000);
    return () => clearInterval(t);
  }, [reload]);
  const ps = data.data?.processes;
  return {
    ...data,
    // Homeflare as a whole (its pod and everything around it) is under
    // Homeflare system, in the account menu; here it's just its pod.
    groups: ps
      ? [
          ...groupProcesses(ps, data.data?.quadlets).groups.filter((g) => g.name !== "homeflare" && !g.members.some((m) => m.worker)),
          ...[homeflarePod(ps)].filter((g): g is ProcessGroup => !!g),
        ].sort((a, b) => a.name.localeCompare(b.name))
      : undefined,
    system: ps ? homeflareGroup(ps, data.data?.quadlets) : undefined,
  };
}

// Pods, and containers grouped by a shared network: each one the parts of
// something, the way a Worker is.
export function PodsPage() {
  const { groups, error } = useGroups();
  return (
    <>
      <PageHeader
        title="Pods"
        description="Podman pods, with the podless containers on their network, and containers that share a network of their own. Each is one thing made of several containers, like a Worker."
      />
      {error && <Banner variant="error">{error.message}</Banner>}
      {!groups && !error && <Loader />}
      {groups && groups.length === 0 && (
        <LayerCard>
          <LayerCard.Primary>
            <Empty icon={<CubeIcon size={40} className="text-kumo-inactive" />} title="No pods" description="Containers in a pod, or sharing a network, show up here together." />
          </LayerCard.Primary>
        </LayerCard>
      )}
      {groups && groups.length > 0 && (
        <LayerCard className="p-0">
          <Table>
            <Table.Header>
              <Table.Row>
                <Table.Head>Name</Table.Head>
                <Table.Head className="hidden sm:table-cell">Network</Table.Head>
                <Table.Head className="text-right">CPU</Table.Head>
                <Table.Head className="text-right">Memory</Table.Head>
                <Table.Head className="hidden lg:table-cell" />
              </Table.Row>
            </Table.Header>
            <Table.Body>
              {groups.map((g) => (
                <GroupRow key={`${g.kind}:${g.name}`} g={g} />
              ))}
            </Table.Body>
          </Table>
        </LayerCard>
      )}
    </>
  );
}

const tabLabels: Record<PodTab, string> = { overview: "Overview", metrics: "Metrics", logs: "Logs", issues: "Issues", output: "Output" };

export function PodPage({ name, tab: path, system }: { name: string; tab?: string; system?: boolean }) {
  const { groups: found, system: sys, error, reload } = useGroups();
  const groups = system ? (sys ? [sys] : undefined) : found;
  const podPath = (n: string, t: PodTab = "overview") => (system ? `/system${t === "overview" ? "" : `/${t}`}` : podLink(n, t));
  const [, navigate] = useLocation();
  const tab = (path ?? "overview") as PodTab;
  if ((path as string) === "resources") return <Redirect replace to={podPath(name, "metrics")} />;
  if (!podTabs.includes(tab)) return <Redirect replace to={podPath(name)} />;
  // A pod by that name, else a network group.
  const g: ProcessGroup | undefined = groups?.find((x) => x.kind === "app" && x.name === name) ?? groups?.find((x) => x.name === name);
  const up = g ? g.members.filter(isUp).length : 0;
  const services = g ? [...new Set(g.members.flatMap((m) => m.services))] : [];
  // Requests to it: services routed to its containers, and the Workers its
  // runtimes serve.
  const sources = g ? [...services.map((s) => `@${s}`), ...new Set(g.members.flatMap((m) => (m.worker ? [m.worker] : [])))] : [];
  const resources = g && {
    kind: "container" as ProcessKind,
    name,
    members: g.members.map((p) => ({ kind: p.kind, name: p.name })),
    note: `All ${g.members.length} containers added together`,
  };
  const sum = (f: (s: NonNullable<ProcessGroup["members"][number]["sample"]>) => number) =>
    g ? g.members.reduce((n, p) => n + (p.sample && f(p.sample) > 0 ? f(p.sample) : 0), 0) : 0;
  return (
    <>
      <PageHeader
        above={
          <Breadcrumbs>
            {!system && (
              <>
                <Breadcrumbs.Link href="/pods">Pods</Breadcrumbs.Link>
                <Breadcrumbs.Separator />
              </>
            )}
            {tab === "overview" ? (
              <Breadcrumbs.Current>{system ? "Homeflare" : name}</Breadcrumbs.Current>
            ) : (
              <>
                <Breadcrumbs.Link href={podPath(name)}>{system ? "Homeflare" : name}</Breadcrumbs.Link>
                <Breadcrumbs.Separator />
                <Breadcrumbs.Current>{tabLabels[tab]}</Breadcrumbs.Current>
              </>
            )}
          </Breadcrumbs>
        }
        title={
          <span className="inline-flex items-center gap-3">
            <span className={system ? "" : "font-mono"}>{system ? "Homeflare" : name}</span>
            {g && g.members.length === 0 && <Badge variant="outline">not loaded</Badge>}
            {g && g.members.length > 0 && (
              <Badge variant={up === g.members.length ? "green" : up ? "orange" : "red"}>
                {up} of {g.members.length} up
              </Badge>
            )}
          </span>
        }
        actions={g && !system ? <GroupActions members={g.members} quadlets={g.quadlets} onDone={reload} /> : undefined}
        description={
          g ? (
            <span className="inline-flex flex-wrap items-center gap-x-2">
              <span className="inline-flex items-center gap-1">
                <GroupIcon g={g} />
                {groupKind(g)}
              </span>
              {shownNetworks(g.networks).length > 0 && <span>· network {shownNetworks(g.networks).join(", ")}</span>}
              {g.attached.size > 0 && <span>· {g.attached.size} outside it</span>}
              <span>
                · {formatCPU(sum((s) => s.cpu))} CPU · {formatBytes(sum((s) => s.mem))}
              </span>
              {services.map((s) => (
                <Link key={s} href={servicePath(s)} className="text-kumo-link hover:underline">
                  · {s}
                </Link>
              ))}
            </span>
          ) : groups ? (
            `There's no pod or network group called ${name} right now.`
          ) : (
            ""
          )
        }
      />
      {error && <Banner variant="error">{error.message}</Banner>}
      {!groups && !error && <Loader />}
      {g && (
        <>
          <div className="-mx-4 overflow-x-auto px-4 md:mx-0 md:px-0">
            <Tabs
              variant="underline"
              value={tab}
              onValueChange={(v) => navigate(podPath(name, v as PodTab))}
              tabs={podTabs.map((t) => ({ value: t, label: tabLabels[t] }))}
            />
          </div>
          <div className="mt-4">
            {tab === "overview" && (
              <>
                <GroupDiagram group={g} />
                <LayerCard className="mt-4 p-0">
                  <Table>
                    <Table.Header>
                      <Table.Row>
                        <Table.Head>Name</Table.Head>
                        <Table.Head className="hidden sm:table-cell">Used by</Table.Head>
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
            {tab === "metrics" && <MetricsTab sources={sources} requests={sources.length > 0} resources={resources} />}
            {tab === "logs" &&
              (sources.length === 0 ? (
                <LayerCard>
                  <LayerCard.Primary>
                    <Empty
                      size="sm"
                      title="No requests to show"
                      description="Nothing routes to it through Homeflare: no service points at its containers and no Worker runs in it. What its containers write is on the Output tab."
                    />
                  </LayerCard.Primary>
                </LayerCard>
              ) : (
                <LogsTab apps={sources} only={sources} />
              ))}
            {tab === "issues" &&
              (sources.length === 0 ? (
                <LayerCard>
                  <LayerCard.Primary>
                    <Empty size="sm" title="No issues to show" description="Issues come from requests: no service points at its containers and no Worker runs in it." />
                  </LayerCard.Primary>
                </LayerCard>
              ) : (
                <IssuesTab sources={sources} />
              ))}
            {tab === "output" && <ProcessOutput only={g.members.map((p) => `${p.kind}:${p.name}`)} />}
          </div>
        </>
      )}
    </>
  );
}
