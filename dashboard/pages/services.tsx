import { useEffect, useState } from "react";
import { useSearch } from "wouter";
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
} from "@cloudflare/kumo";
import {
  GlobeIcon,
  HouseIcon,
  PencilSimpleIcon,
  PlugsConnectedIcon,
  PlusIcon,
  TrashIcon,
  WarningIcon,
} from "@phosphor-icons/react";
import { api, type Exposure, type ServiceHost } from "../api";
import { notifyError, toasts, useLoad } from "../lib";
import { PageHeader } from "../components/page-header";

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
                    <a
                      href={`https://${s.name}`}
                      target="_blank"
                      rel="noreferrer"
                      className="font-mono text-sm text-kumo-link hover:underline"
                    >
                      {s.name}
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
        container name.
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
  tunnel,
  onClose,
  onSaved,
}: {
  service?: ServiceHost;
  preset?: { name: string; upstream: string; description: string };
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
