import { useState } from "react";
import { Link } from "wouter";
import { Badge, Banner, Button, Dialog, Empty, Input, LayerCard, Loader, Select, Table } from "@cloudflare/kumo";
import {
  ArrowClockwiseIcon,
  ArrowCounterClockwiseIcon,
  PlayIcon,
  PlusIcon,
  ShippingContainerIcon,
  StopIcon,
  TrashIcon,
} from "@phosphor-icons/react";
import { api, type ContainerSpec, type ManagedContainer } from "../api";
import { ago, fullDate, notifyError, toasts, useLoad } from "../lib";
import { PageHeader } from "../components/page-header";
import { WorkerLink } from "./d1";

const ownerLabel: Record<ManagedContainer["owner"], string> = {
  manager: "Made here",
  homeflare: "Homeflare",
  worker: "Worker",
  unit: "systemd unit",
  other: "Other",
};

function stateBadge(c: ManagedContainer) {
  const variant = c.state === "running" ? "primary" : c.state === "exited" || c.state === "stopped" ? "neutral" : "outline";
  return <Badge variant={variant}>{c.state}</Badge>;
}

function ports(c: ManagedContainer) {
  const published = c.ports.filter((p) => p.host_port);
  if (published.length === 0) return <span className="text-kumo-subtle">—</span>;
  return (
    <span className="font-mono text-xs">
      {published.map((p) => `${p.host_ip ? `${p.host_ip}:` : ""}${p.host_port}→${p.container_port}`).join(", ")}
    </span>
  );
}

export function ContainersPage() {
  const { data, error, loading, reload } = useLoad(api.containers);
  const [creating, setCreating] = useState(false);
  const [busy, setBusy] = useState<string>();
  const [removing, setRemoving] = useState<ManagedContainer>();

  const act = async (c: ManagedContainer, action: "start" | "stop" | "restart") => {
    setBusy(c.name + action);
    try {
      await api.containerAction(c.name, action);
      toasts.add({ title: `${c.name}: ${action === "stop" ? "stopped" : action === "start" ? "started" : "restarted"}`, variant: "success" });
      await reload();
    } catch (e) {
      notifyError(e, `Couldn't ${action} ${c.name}`);
    } finally {
      setBusy(undefined);
    }
  };

  const managed = data?.filter((c) => c.owner === "manager") ?? [];
  const others = data?.filter((c) => c.owner !== "manager") ?? [];

  return (
    <>
      <PageHeader
        title="Containers"
        description="Podman containers on this machine. Containers made here run with a restart policy (no systemd unit) and start again at boot; the rest are listed for reference."
        actions={
          <div className="flex gap-2">
            <Button icon={ArrowClockwiseIcon} shape="square" aria-label="Refresh" loading={loading && !!data} onClick={() => reload()} />
            <Button icon={PlusIcon} variant="primary" onClick={() => setCreating(true)}>
              New container
            </Button>
          </div>
        }
      />
      {error && <Banner variant="error">{error.message}</Banner>}
      {loading && !data && <Loader />}
      {data && (
        <div className="flex flex-col gap-4">
          <LayerCard className="p-0">
            <LayerCard.Secondary className="font-medium">Made here</LayerCard.Secondary>
            <LayerCard.Primary className="p-0">
              {managed.length === 0 ? (
                <Empty
                  icon={<ShippingContainerIcon size={40} className="text-kumo-inactive" />}
                  title="No containers yet"
                  description="Run an image from a registry. It joins the homeflare network, so a Service or a Worker can reach it by name."
                />
              ) : (
                <Table>
                  <Table.Header>
                    <Table.Row>
                      <Table.Head>Name</Table.Head>
                      <Table.Head>State</Table.Head>
                      <Table.Head className="hidden md:table-cell">Image</Table.Head>
                      <Table.Head className="hidden md:table-cell">Ports</Table.Head>
                      <Table.Head className="text-right">Actions</Table.Head>
                    </Table.Row>
                  </Table.Header>
                  <Table.Body>
                    {managed.map((c) => (
                      <Table.Row key={c.id}>
                        <Table.Cell>
                          <Link href={`/processes/container/${encodeURIComponent(c.name)}`} className="font-medium text-kumo-link hover:underline">
                            {c.name}
                          </Link>
                          <div className="text-xs text-kumo-subtle" title={fullDate(c.created)}>
                            {c.status || `created ${ago(c.created)}`}
                          </div>
                        </Table.Cell>
                        <Table.Cell>{stateBadge(c)}</Table.Cell>
                        <Table.Cell className="hidden max-w-xs truncate font-mono text-xs md:table-cell">{c.image}</Table.Cell>
                        <Table.Cell className="hidden md:table-cell">{ports(c)}</Table.Cell>
                        <Table.Cell>
                          <div className="flex justify-end gap-1">
                            {c.state === "running" ? (
                              <>
                                <Button size="sm" icon={ArrowCounterClockwiseIcon} loading={busy === c.name + "restart"} onClick={() => act(c, "restart")}>
                                  Restart
                                </Button>
                                <Button size="sm" icon={StopIcon} loading={busy === c.name + "stop"} onClick={() => act(c, "stop")}>
                                  Stop
                                </Button>
                              </>
                            ) : (
                              <Button size="sm" icon={PlayIcon} loading={busy === c.name + "start"} onClick={() => act(c, "start")}>
                                Start
                              </Button>
                            )}
                            <Button size="sm" variant="destructive" shape="square" icon={TrashIcon} aria-label={`Remove ${c.name}`} onClick={() => setRemoving(c)} />
                          </div>
                        </Table.Cell>
                      </Table.Row>
                    ))}
                  </Table.Body>
                </Table>
              )}
            </LayerCard.Primary>
          </LayerCard>

          {others.length > 0 && (
            <LayerCard className="p-0">
              <LayerCard.Secondary className="font-medium">Everything else</LayerCard.Secondary>
              <LayerCard.Primary className="p-0">
                <Table>
                  <Table.Header>
                    <Table.Row>
                      <Table.Head>Name</Table.Head>
                      <Table.Head>State</Table.Head>
                      <Table.Head>Run by</Table.Head>
                      <Table.Head className="hidden md:table-cell">Image</Table.Head>
                      <Table.Head className="hidden md:table-cell">Ports</Table.Head>
                    </Table.Row>
                  </Table.Header>
                  <Table.Body>
                    {others.map((c) => (
                      <Table.Row key={c.id}>
                        <Table.Cell>
                          <Link href={`/processes/container/${encodeURIComponent(c.name)}`} className="text-kumo-link hover:underline">
                            {c.name}
                          </Link>
                        </Table.Cell>
                        <Table.Cell>{stateBadge(c)}</Table.Cell>
                        <Table.Cell className="text-sm">
                          {c.owner === "worker" && c.worker ? (
                            <span>
                              <WorkerLink name={c.worker} />
                              {c.class && <span className="text-kumo-subtle"> · {c.class}</span>}
                            </span>
                          ) : c.owner === "unit" ? (
                            <span className="font-mono text-xs">{c.unit}</span>
                          ) : (
                            ownerLabel[c.owner]
                          )}
                        </Table.Cell>
                        <Table.Cell className="hidden max-w-xs truncate font-mono text-xs md:table-cell">{c.image}</Table.Cell>
                        <Table.Cell className="hidden md:table-cell">{ports(c)}</Table.Cell>
                      </Table.Row>
                    ))}
                  </Table.Body>
                </Table>
              </LayerCard.Primary>
            </LayerCard>
          )}
        </div>
      )}
      {creating && (
        <NewContainerDialog
          onClose={() => setCreating(false)}
          onCreated={() => {
            setCreating(false);
            reload();
          }}
        />
      )}
      {removing && (
        <Dialog.Root open onOpenChange={(o) => !o && setRemoving(undefined)}>
          <Dialog size="base" className="p-6">
            <Dialog.Title className="text-lg font-semibold">Remove {removing.name}?</Dialog.Title>
            <p className="mt-2 text-sm text-kumo-subtle">
              The container is stopped and deleted. Its named volumes stay, so a new container can use them again.
            </p>
            <div className="mt-6 flex justify-end gap-2">
              <Dialog.Close render={(p) => <Button {...p}>Cancel</Button>} />
              <Button
                variant="destructive"
                loading={busy === removing.name + "remove"}
                onClick={async () => {
                  setBusy(removing.name + "remove");
                  try {
                    await api.deleteContainer(removing.name);
                    toasts.add({ title: `${removing.name} removed`, variant: "success" });
                    setRemoving(undefined);
                    reload();
                  } catch (e) {
                    notifyError(e, `Couldn't remove ${removing.name}`);
                  } finally {
                    setBusy(undefined);
                  }
                }}
              >
                Remove
              </Button>
            </div>
          </Dialog>
        </Dialog.Root>
      )}
    </>
  );
}

// One "a:b" or "a=b" per line, blank lines skipped.
function pairs(text: string, sep: RegExp): [string, string][] {
  return text
    .split("\n")
    .map((l) => l.trim())
    .filter(Boolean)
    .map((l) => {
      const m = l.match(sep);
      return m ? [l.slice(0, m.index).trim(), l.slice(m.index! + m[0].length).trim()] : [l, ""];
    });
}

function NewContainerDialog({ onClose, onCreated }: { onClose: () => void; onCreated: () => void }) {
  const [name, setName] = useState("");
  const [image, setImage] = useState("");
  const [command, setCommand] = useState("");
  const [env, setEnv] = useState("");
  const [portText, setPortText] = useState("");
  const [volumes, setVolumes] = useState("");
  const [restart, setRestart] = useState<NonNullable<ContainerSpec["restart"]>>("always");
  const [busy, setBusy] = useState(false);

  const build = (): ContainerSpec => {
    const spec: ContainerSpec = { name: name.trim(), image: image.trim(), restart };
    if (command.trim()) spec.command = command.trim().split(/\s+/);
    const e = pairs(env, /=/);
    if (e.length) spec.env = Object.fromEntries(e);
    // "8080:80", "127.0.0.1:8080:80" or "80" (exposed on the homeflare network only).
    const ports = portText
      .split(/[\s,]+/)
      .filter(Boolean)
      .map((p) => {
        const parts = p.split(":");
        const container = Number(parts.pop());
        const host = parts.length ? Number(parts.pop()) : undefined;
        const ip = parts.length ? parts.join(":") : undefined;
        return { container_port: container, host_port: host, host_ip: ip };
      });
    if (ports.length) spec.ports = ports;
    const v = pairs(volumes, /:(?=\/)/);
    if (v.length) spec.volumes = v.map(([source, dest]) => ({ source, dest }));
    return spec;
  };

  return (
    <Dialog.Root open onOpenChange={(o) => !o && onClose()}>
      <Dialog size="lg" className="p-6">
        <Dialog.Title className="text-lg font-semibold">New container</Dialog.Title>
        <form
          className="mt-4 space-y-4"
          onSubmit={async (e) => {
            e.preventDefault();
            setBusy(true);
            try {
              const spec = build();
              await api.createContainer(spec);
              toasts.add({ title: `${spec.name} is running`, variant: "success" });
              onCreated();
            } catch (err) {
              notifyError(err, "Couldn't create the container");
            } finally {
              setBusy(false);
            }
          }}
        >
          <div className="grid gap-4 md:grid-cols-2">
            <Input className="w-full font-mono" label="Name" placeholder="uptime-kuma" value={name} onChange={(e) => setName(e.target.value)} autoFocus />
            <Input
              className="w-full font-mono"
              label="Image"
              placeholder="docker.io/louislam/uptime-kuma:2"
              value={image}
              onChange={(e) => setImage(e.target.value)}
            />
          </div>
          <Input
            className="w-full font-mono"
            label="Ports"
            description="host:container, like 3001:3001 or 127.0.0.1:8080:80. Without any, it's reachable on the homeflare network by name (add it as a Service)."
            placeholder="3001:3001"
            value={portText}
            onChange={(e) => setPortText(e.target.value)}
          />
          <label className="block text-sm">
            <span className="font-medium">Environment</span>
            <textarea
              className="mt-1 h-20 w-full rounded-md border border-kumo-line bg-kumo-base p-2 font-mono text-xs"
              placeholder={"TZ=Pacific/Auckland\nLOG_LEVEL=info"}
              value={env}
              onChange={(e) => setEnv(e.target.value)}
            />
          </label>
          <label className="block text-sm">
            <span className="font-medium">Volumes</span>
            <span className="block text-xs text-kumo-subtle">source:/path/in/container, one per line. A name makes a Podman volume; a path mounts that folder.</span>
            <textarea
              className="mt-1 h-16 w-full rounded-md border border-kumo-line bg-kumo-base p-2 font-mono text-xs"
              placeholder={"uptime-data:/app/data"}
              value={volumes}
              onChange={(e) => setVolumes(e.target.value)}
            />
          </label>
          <div className="grid gap-4 md:grid-cols-2">
            <Input className="w-full font-mono" label="Command" placeholder="Optional: the image's own by default" value={command} onChange={(e) => setCommand(e.target.value)} />
            <Select
              label="Restart"
              className="w-full"
              items={{
                always: "Always (and at boot)",
                "unless-stopped": "Unless stopped here",
                "on-failure": "When it fails",
                no: "Never",
              }}
              value={restart}
              onValueChange={(v) => setRestart(v as NonNullable<ContainerSpec["restart"]>)}
            />
          </div>
          <p className="text-xs text-kumo-subtle">The image is pulled if it isn't here yet, which can take a while.</p>
          <div className="flex justify-end gap-2 pt-2">
            <Button type="button" onClick={onClose}>
              Cancel
            </Button>
            <Button type="submit" variant="primary" disabled={!name.trim() || !image.trim()} loading={busy}>
              Create and start
            </Button>
          </div>
        </form>
      </Dialog>
    </Dialog.Root>
  );
}
