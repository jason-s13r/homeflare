import { ProcessDiagram } from "../components/process-diagram";
import { useEffect, useState } from "react";
import { Link, Redirect, useLocation, useSearch } from "wouter";
import {
  Badge,
  Banner,
  Button,
  Checkbox,
  Dialog,
  Empty,
  Input,
  LayerCard,
  Loader,
  Select,
  Table,
  Breadcrumbs,
  Tabs,
} from "@cloudflare/kumo";
import {
  ArrowSquareOutIcon,
  GlobeIcon,
  HouseIcon,
  PencilSimpleIcon,
  PlugsConnectedIcon,
  PlusIcon,
  TrashIcon,
  WarningIcon,
} from "@phosphor-icons/react";
import { api, type Candidates, type Exposure, type ServiceHost } from "../api";
import { notifyError, servicePath, serviceTabs, toasts, useLoad, type ServiceTab } from "../lib";
import { PageHeader } from "../components/page-header";
import { LogsTab } from "./worker-logs";
import { MetricsTab } from "./worker-metrics";
import { IssuesTab } from "./worker-issues";
import { OutputPanel } from "../components/process-views";

// Services: hostnames for things that aren't Workers.
export function ServicesPage() {
  const data = useLoad(api.services);
  const preset = new URLSearchParams(useSearch()).get("preset");
  const [editing, setEditing] = useState<ServiceHost | "new" | "s3">();
  useEffect(() => {
    if (preset === "s3") setEditing("s3");
  }, [preset]);

  return (
    <>
      <PageHeader
        title="Services"
        description="Give other apps a Homeflare hostname: something on this machine (Bazzite's :8024), a NAS or a printer on the LAN. They get Caddy's TLS and a DNS record like Worker domains, on your network or public through the tunnel."
        actions={
          <Button
            variant="primary"
            icon={PlusIcon}
            onClick={() => setEditing("new")}
          >
            Add service
          </Button>
        }
      />
      {data.error && <Banner variant="error">{data.error.message}</Banner>}
      {!data.data && !data.error && <Loader />}
      {data.data && data.data.services.length === 0 && (
        <LayerCard>
          <LayerCard.Primary>
            <Empty
              icon={
                <PlugsConnectedIcon size={40} className="text-kumo-inactive" />
              }
              title="No services yet"
              description="For example jellyfin.your-domain → host.containers.internal:8096."
              contents={
                <Button size="sm" onClick={() => setEditing("s3")}>
                  Add the S3 endpoint
                </Button>
              }
            />
          </LayerCard.Primary>
        </LayerCard>
      )}
      {data.data && data.data.services.length > 0 && (
        <LayerCard className="p-0">
          <Table>
            <Table.Header>
              <Table.Row>
                <Table.Head>Hostname</Table.Head>
                <Table.Head>Goes to</Table.Head>
                <Table.Head className="hidden md:table-cell">
                  Exposure
                </Table.Head>
                <Table.Head />
              </Table.Row>
            </Table.Header>
            <Table.Body>
              {data.data.services.map((s) => (
                <Table.Row key={s.name}>
                  <Table.Cell>
                    <Link
                      href={`/services/${s.name}`}
                      className="font-mono text-sm text-kumo-link hover:underline"
                    >
                      {s.name}
                    </Link>
                    <a
                      href={`https://${s.name}`}
                      target="_blank"
                      rel="noreferrer"
                      aria-label={`Open ${s.name}`}
                      className="ml-1.5 inline-block align-middle text-kumo-subtle hover:text-kumo-link"
                    >
                      <ArrowSquareOutIcon />
                    </a>
                    {s.description && (
                      <div className="text-xs text-kumo-subtle">
                        {s.description}
                      </div>
                    )}
                    {(s.error || s.warning || s.note) && (
                      <div
                        className={`mt-1 flex items-start gap-1 text-xs ${s.error ? "text-kumo-danger" : "text-kumo-warning"}`}
                      >
                        <WarningIcon className="mt-0.5 shrink-0" />{" "}
                        {s.error || s.warning || s.note}
                      </div>
                    )}
                  </Table.Cell>
                  <Table.Cell className="font-mono text-sm">
                    {s.upstream_tls ? "https://" : ""}
                    {s.upstream}
                  </Table.Cell>
                  <Table.Cell className="hidden md:table-cell">
                    {s.exposure === "public" ? (
                      <Badge variant="orange">
                        <span className="inline-flex items-center gap-1">
                          <GlobeIcon /> Public
                        </span>
                      </Badge>
                    ) : (
                      <Badge variant="secondary">
                        <span className="inline-flex items-center gap-1">
                          <HouseIcon /> Internal
                        </span>
                      </Badge>
                    )}
                  </Table.Cell>
                  <Table.Cell>
                    <div className="flex justify-end gap-0.5">
                      <Button
                        variant="ghost"
                        shape="square"
                        aria-label={`Edit ${s.name}`}
                        icon={PencilSimpleIcon}
                        onClick={() => setEditing(s)}
                      />
                      <Button
                        variant="ghost"
                        shape="square"
                        aria-label={`Remove ${s.name}`}
                        icon={TrashIcon}
                        onClick={async () => {
                          if (
                            !confirm(
                              `Remove ${s.name}? Its DNS record goes too.`,
                            )
                          )
                            return;
                          try {
                            await api.deleteService(s.name);
                            data.reload();
                          } catch (e) {
                            notifyError(e);
                          }
                        }}
                      />
                    </div>
                  </Table.Cell>
                </Table.Row>
              ))}
            </Table.Body>
          </Table>
        </LayerCard>
      )}
      <p className="mt-3 text-sm text-kumo-subtle">
        Something on this machine is at{" "}
        <code>host.containers.internal:PORT</code> (Caddy runs in a container).
        Containers on the <code>homeflare</code> network can be reached by
        container name, or a pod by its name, without publishing a port.
      </p>
      {editing && data.data && (
        <ServiceDialog
          service={typeof editing === "object" ? editing : undefined}
          preset={
            editing === "s3"
              ? {
                  name: `s3.${data.data.domain}`,
                  upstream: "localhost:9000",
                  description: "RustFS S3 endpoint",
                }
              : undefined
          }
          domain={data.data.domain}
          tunnel={data.data.tunnel}
          onClose={() => setEditing(undefined)}
          onSaved={() => {
            setEditing(undefined);
            data.reload();
          }}
        />
      )}
    </>
  );
}

function ServiceDialog({
  service,
  preset,
  domain,
  tunnel,
  onClose,
  onSaved,
}: {
  service?: ServiceHost;
  preset?: { name: string; upstream: string; description: string };
  domain: string;
  tunnel: boolean;
  onClose: () => void;
  onSaved: () => void;
}) {
  const [name, setName] = useState(service?.name ?? preset?.name ?? "");
  const [upstream, setUpstream] = useState(
    service
      ? (service.upstream_tls ? "https://" : "") + service.upstream
      : (preset?.upstream ?? ""),
  );
  const [insecure, setInsecure] = useState(service?.tls_insecure ?? false);
  const [process, setProcess] = useState(service?.process ?? "");
  const [exposure, setExposure] = useState<Exposure>(
    service?.exposure ?? "internal",
  );
  const [description, setDescription] = useState(
    service?.description ?? preset?.description ?? "",
  );
  const [busy, setBusy] = useState(false);
  const https = upstream.trim().toLowerCase().startsWith("https://");

  return (
    <Dialog.Root open onOpenChange={(o) => !o && onClose()}>
      <Dialog size="base" className="p-6">
        <Dialog.Title className="text-lg font-semibold">
          {service ? `Edit ${service.name}` : "Add a service"}
        </Dialog.Title>
        <form
          className="mt-4 space-y-4"
          onSubmit={async (e) => {
            e.preventDefault();
            setBusy(true);
            try {
              const s = await api.putService(name.trim(), {
                upstream,
                tls_insecure: insecure,
                exposure,
                description,
                process,
              });
              toasts.add({
                title: `${s.name} → ${s.upstream}`,
                variant: "success",
              });
              onSaved();
            } catch (err) {
              notifyError(err, "Couldn't save the service");
            } finally {
              setBusy(false);
            }
          }}
        >
          {!service && !preset && (
            <Candidates
              picked={upstream}
              onPick={(c) => {
                setUpstream(c.upstream);
                setProcess(c.process);
                if (!name.trim() && domain) setName(`${c.name}.${domain}`);
                if (!description.trim()) setDescription(c.description);
              }}
            />
          )}
          <Input
            className="w-full font-mono"
            label="Hostname"
            placeholder="jellyfin.homeflare.example.com"
            value={name}
            disabled={!!service}
            onChange={(e) => setName(e.target.value.toLowerCase())}
            autoFocus={!service}
          />
          <Input
            className="w-full font-mono"
            label="Address"
            description="host:port, or https://host:port if it serves https itself."
            placeholder="host.containers.internal:8024"
            value={upstream}
            onChange={(e) => setUpstream(e.target.value)}
          />
          {process && (
            <p className="-mt-2 text-xs text-kumo-subtle">
              Output and resource use from{" "}
              <span className="font-mono">{process.replace(":", " ")}</span>.{" "}
              <button
                type="button"
                className="text-kumo-link hover:underline"
                onClick={() => setProcess("")}
              >
                Work it out from the address instead
              </button>
            </p>
          )}
          {https && (
            <Checkbox
              label="Don't check its certificate (self-signed)"
              checked={insecure}
              onCheckedChange={(v) => setInsecure(Boolean(v))}
            />
          )}
          <Select
            label="Exposure"
            className="w-72"
            items={{
              internal: "Internal: your network only",
              public: "Public: through the Cloudflare Tunnel",
            }}
            value={exposure}
            onValueChange={(v) => setExposure(v as Exposure)}
            disabled={!tunnel && exposure === "internal"}
          />
          {!tunnel && (
            <p className="text-xs text-kumo-subtle">
              Public services need a Cloudflare Tunnel (TUNNEL_TOKEN).
            </p>
          )}
          {exposure === "public" && (
            <Banner variant="alert">
              Anyone on the internet can reach it. Make sure the app has its own
              login.
            </Banner>
          )}
          <Input
            className="w-full"
            label="Description"
            placeholder="Optional"
            value={description}
            onChange={(e) => setDescription(e.target.value)}
          />
          <div className="flex justify-end gap-2 pt-2">
            <Button type="button" onClick={onClose}>
              Cancel
            </Button>
            <Button
              type="submit"
              variant="primary"
              disabled={!name.trim() || !upstream.trim()}
              loading={busy}
            >
              Save
            </Button>
          </div>
        </form>
      </Dialog>
    </Dialog.Root>
  );
}

// Candidates: containers and user services on this machine, to pick an
// address from instead of typing it.
function Candidates({
  picked,
  onPick,
}: {
  picked: string;
  onPick: (c: {
    upstream: string;
    name: string;
    description: string;
    process: string;
  }) => void;
}) {
  const data = useLoad(api.serviceCandidates);
  const [open, setOpen] = useState(true);
  const d: Candidates | undefined = data.data;
  const slug = (s: string) =>
    s
      .toLowerCase()
      .replace(/\.service$/, "")
      .replace(/[^a-z0-9-]+/g, "-")
      .replace(/^-+|-+$/g, "");
  return (
    <div className="rounded-lg border border-kumo-line">
      <button
        type="button"
        className="flex w-full items-center justify-between px-3 py-2 text-sm font-medium"
        onClick={() => setOpen(!open)}
      >
        <span>Pick from this machine</span>
        <span className="text-xs text-kumo-subtle">
          {open ? "Hide" : "Show"}
        </span>
      </button>
      {open && (
        <div className="max-h-72 overflow-y-auto border-t border-kumo-line">
          {!d && !data.error && (
            <div className="p-3">
              <Loader />
            </div>
          )}
          {data.error && (
            <p className="p-3 text-sm text-kumo-danger">{data.error.message}</p>
          )}
          {d?.podman_error && (
            <p className="p-3 text-xs text-kumo-subtle">{d.podman_error}</p>
          )}
          {d && d.containers.length > 0 && (
            <ul className="divide-y divide-kumo-line">
              {d.containers.map((c) => (
                <li key={c.id} className="px-3 py-2">
                  <div className="flex items-center gap-2 text-sm">
                    <span className="shrink-0 whitespace-nowrap font-medium">
                      {c.name}
                    </span>
                    {c.state !== "running" && (
                      <Badge variant="secondary">{c.state}</Badge>
                    )}
                    {c.pod && <Badge variant="outline">pod {c.pod}</Badge>}
                    <span className="truncate font-mono text-xs text-kumo-subtle">
                      {c.unit ?? c.image}
                    </span>
                  </div>
                  <div className="mt-1 flex flex-wrap gap-1.5">
                    {c.addresses.length === 0 &&
                      (c.networks.includes("host") ? (
                        <button
                          type="button"
                          onClick={() =>
                            onPick({
                              upstream: "host.containers.internal:",
                              name: slug(c.name),
                              description: c.unit
                                ? `${c.unit} (${c.image})`
                                : c.image,
                              process: `container:${c.name}`,
                            })
                          }
                          className="rounded border border-kumo-line px-2 py-0.5 text-xs hover:bg-kumo-tint"
                        >
                          Shares the host's network:{" "}
                          <span className="font-mono">
                            host.containers.internal:
                          </span>{" "}
                          and its port
                        </button>
                      ) : (
                        <span className="text-xs text-kumo-subtle">
                          Nothing Caddy can reach: publish a port (
                          <code>PublishPort=</code> in its{" "}
                          {c.pod ? ".pod" : ".container"} file) or add{" "}
                          <code>Network=homeflare</code>
                          {c.pod ? " to the pod" : ""}.
                        </span>
                      ))}
                    {c.addresses.map((a) => (
                      <button
                        key={a.upstream}
                        type="button"
                        title={
                          a.used_by
                            ? `${a.note}. Already used by ${a.used_by}.`
                            : a.note
                        }
                        disabled={!!a.used_by}
                        onClick={() =>
                          onPick({
                            upstream: a.upstream,
                            name: slug(c.name),
                            description: c.unit
                              ? `${c.unit} (${c.image})`
                              : c.image,
                            process: `container:${c.name}`,
                          })
                        }
                        className={`rounded border px-2 py-0.5 font-mono text-xs ${a.upstream === picked ? "border-kumo-brand bg-kumo-tint" : "border-kumo-line hover:bg-kumo-tint"} disabled:cursor-not-allowed disabled:opacity-50`}
                      >
                        {a.upstream}
                        {a.used_by && (
                          <span className="ml-1 font-sans text-kumo-subtle">
                            (in use)
                          </span>
                        )}
                      </button>
                    ))}
                  </div>
                </li>
              ))}
            </ul>
          )}
          {d && d.user_services.length > 0 && (
            <>
              <div className="border-t border-kumo-line px-3 pt-2 text-xs font-medium text-kumo-subtle">
                Your systemd user services (type their port below)
              </div>
              <ul className="divide-y divide-kumo-line">
                {d.user_services.map((u) => (
                  <li key={u.unit}>
                    <button
                      type="button"
                      className="flex w-full items-center justify-between gap-2 px-3 py-2 text-left text-sm hover:bg-kumo-tint"
                      onClick={() =>
                        onPick({
                          upstream: "host.containers.internal:",
                          name: slug(u.unit),
                          description: u.description || u.unit,
                          process: `unit:${u.unit}`,
                        })
                      }
                    >
                      <span className="min-w-0">
                        <span className="block truncate font-mono">
                          {u.unit}
                        </span>
                        <span className="block truncate text-xs text-kumo-subtle">
                          {u.description}
                        </span>
                      </span>
                      <Badge
                        variant={
                          u.active_state === "active" ? "green" : "secondary"
                        }
                      >
                        {u.sub_state}
                      </Badge>
                    </button>
                  </li>
                ))}
              </ul>
            </>
          )}
          {d &&
            !d.podman_error &&
            d.containers.length === 0 &&
            d.user_services.length === 0 && (
              <p className="p-3 text-sm text-kumo-subtle">
                No containers or user services found besides Homeflare's own.
              </p>
            )}
        </div>
      )}
    </div>
  );
}

// ServicePage: one service's metrics and logs, from Caddy's access log.
export function ServicePage({ name, tab: path }: { name: string; tab?: string }) {
  const data = useLoad(api.services);
  const [, navigate] = useLocation();
  // Resources are on Metrics now.
  const tab = (path === "resources" ? "metrics" : (path ?? "overview")) as ServiceTab;
  const setTab = (t: string) => navigate(servicePath(name, t as ServiceTab));
  const [editing, setEditing] = useState(false);
  const proc = useLoad(() => api.serviceProcess(name), [name]);
  // An old ?tab= link, or a tab that doesn't exist: go to its path.
  const query = new URLSearchParams(window.location.search);
  const old = query.get("tab");
  if (old !== null) {
    query.delete("tab");
    return <Redirect replace to={servicePath(name, serviceTabs.includes(old as ServiceTab) ? (old as ServiceTab) : "overview", query.toString())} />;
  }
  if (!serviceTabs.includes(tab)) return <Redirect replace to={servicePath(name)} />;
  const p = proc.data;
  const s = data.data?.services.find((x) => x.name === name);
  if (data.error) return <Banner variant="error">{data.error.message}</Banner>;
  if (!data.data) return <Loader />;
  if (!s)
    return <Banner variant="error">There's no service called {name}.</Banner>;
  return (
    <>
      <PageHeader
        above={
          <Breadcrumbs>
            <Breadcrumbs.Link href="/services">Services</Breadcrumbs.Link>
            <Breadcrumbs.Separator />
            <Breadcrumbs.Current>{s.name}</Breadcrumbs.Current>
          </Breadcrumbs>
        }
        title={<span className="font-mono">{s.name}</span>}
        description={
          <>
            Goes to{" "}
            <code>{(s.upstream_tls ? "https://" : "") + s.upstream}</code>
            {s.description ? ` · ${s.description}` : ""}
            {p && (
              <>
                {" · Runs in "}
                <Link
                  href={`/processes/${p.kind}/${encodeURIComponent(p.name)}`}
                  className="text-kumo-link hover:underline"
                >
                  {p.kind === "container" ? "container" : "unit"}{" "}
                  <span className="font-mono">{p.name}</span>
                </Link>
              </>
            )}
          </>
        }
        actions={
          <div className="flex gap-2">
            <a href={`https://${s.name}`} target="_blank" rel="noreferrer">
              <Button icon={ArrowSquareOutIcon}>Open</Button>
            </a>
            <Button icon={PencilSimpleIcon} onClick={() => setEditing(true)}>
              Edit
            </Button>
          </div>
        }
      />
      <Tabs
        variant="underline"
        value={tab}
        onValueChange={(v) => setTab(String(v))}
        tabs={[
          { value: "overview", label: "Overview" },
          { value: "metrics", label: "Metrics" },
          { value: "logs", label: "Logs" },
          { value: "issues", label: "Issues" },
          ...(p
            ? [
                { value: "output", label: "Output" },
              ]
            : []),
        ]}
      />
      <div className="mt-4">
        {tab === "overview" && (
          <>
            <div className="mb-3 flex flex-wrap items-center gap-2 text-sm">
              <span className="rounded-md bg-kumo-base px-2 py-1 font-mono ring ring-kumo-line">{s.name}</span>
              <span className="text-kumo-subtle">→ Caddy{s.exposure === "public" ? " (through the tunnel)" : ""} →</span>
              <span className="rounded-md bg-kumo-base px-2 py-1 font-mono ring ring-kumo-line">{(s.upstream_tls ? "https://" : "") + s.upstream}</span>
            </div>
            {p ? (
              <ProcessDiagram kind={p.kind} name={p.name} />
            ) : (
              !proc.loading && (
                <Banner variant="default">
                  Homeflare can't tell what runs this service. Edit it and pick its container or systemd service from this machine to see it here.
                </Banner>
              )
            )}
          </>
        )}
        {tab === "metrics" && <MetricsTab service={s.name} resources={p ? { kind: p.kind, name: p.name } : undefined} />}
        {tab === "logs" && <LogsTab service={s.name} />}
        {tab === "issues" && <IssuesTab sources={[`@${s.name}`]} />}
        {tab === "output" && p && <OutputPanel kind={p.kind} name={p.name} />}
        {tab === "output" && !p && !proc.loading && (
          <Banner variant="default">
            Homeflare can't tell what runs this service. Edit it and pick its
            container or systemd service from this machine.
          </Banner>
        )}
      </div>
      {editing && (
        <ServiceDialog
          service={s}
          domain={data.data.domain}
          tunnel={data.data.tunnel}
          onClose={() => setEditing(false)}
          onSaved={() => {
            setEditing(false);
            data.reload();
            proc.reload();
          }}
        />
      )}
    </>
  );
}
