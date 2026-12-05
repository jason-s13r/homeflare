import { useState, type FormEvent } from "react";
import {
  Badge,
  Banner,
  Button,
  Dialog,
  Empty,
  Input,
  Radio,
  Select,
  Table,
  Tooltip,
} from "@cloudflare/kumo";
import {
  GlobeHemisphereWestIcon,
  HouseIcon,
  PlusIcon,
  TrashIcon,
  WarningIcon,
} from "@phosphor-icons/react";
import { api, type App, type Domain, type Exposure, type Status } from "../api";
import { notifyError, toasts, useLoad } from "../lib";
import { Section } from "./worker";

const hostname = /^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$/;

export function DomainsTab({
  app,
  onChange,
}: {
  app: App;
  onChange: () => void;
}) {
  const status = useLoad(api.status);
  const edge = status.data?.edge;
  return (
    <>
      <Section
        title="Default domain"
        description={
          app.default_domain
            ? "Every Worker gets one, reachable on your network."
            : "Off: the Worker's Wrangler config sets workers_dev to false (the default once it has routes or custom domains), so this address answers 404. Set workers_dev: true and deploy to turn it on."
        }
      >
        <div className="flex items-center gap-3 px-4 py-3">
          {app.default_domain ? (
            <a
              href={app.url}
              target="_blank"
              rel="noreferrer"
              className="font-mono text-sm text-kumo-link hover:underline"
            >
              {app.url.replace(/^https:\/\//, "")}
            </a>
          ) : (
            <span className="font-mono text-sm text-kumo-subtle line-through">{app.url.replace(/^https:\/\//, "")}</span>
          )}
          {app.default_domain ? <ExposureBadge exposure="internal" /> : <Badge variant="neutral">Off</Badge>}
        </div>
      </Section>
      <Section
        title="Custom domains"
        description="Internal domains are served on your network. Public domains go through the Cloudflare Tunnel. Routes in the Worker's Wrangler config are added on deploy."
        actions={
          edge?.domains && (
            <AddDomain app={app} status={status.data!} onDone={onChange} />
          )
        }
      >
        {status.error && (
          <Banner variant="error">{status.error.message}</Banner>
        )}
        {edge && !edge.domains && (
          <Banner variant="default">
            Custom domains are off. Set HOMEFLARE_EDGE_DIR on the platform to
            turn them on.
          </Banner>
        )}
        {app.domains.length === 0 ? (
          <Empty
            size="sm"
            icon={
              <GlobeHemisphereWestIcon
                size={32}
                className="text-kumo-inactive"
              />
            }
            title="No custom domains"
          />
        ) : (
          <Table>
            <Table.Header>
              <Table.Row>
                <Table.Head>Domain</Table.Head>
                <Table.Head>Exposure</Table.Head>
                <Table.Head>Status</Table.Head>
                <Table.Head>Source</Table.Head>
                <Table.Head />
              </Table.Row>
            </Table.Header>
            <Table.Body>
              {app.domains.map((d) => (
                <Table.Row key={d.id}>
                  <Table.Cell>
                    <a
                      href={`https://${d.name}`}
                      target="_blank"
                      rel="noreferrer"
                      className="font-mono text-sm text-kumo-link hover:underline"
                    >
                      {d.name}
                    </a>
                    {d.warning && (
                      <div className="mt-1 flex max-w-md gap-1 text-xs text-kumo-warning">
                        <WarningIcon className="mt-0.5 shrink-0" />
                        <span>{d.warning}</span>
                      </div>
                    )}
                    {d.note && (
                      <div className="mt-1 max-w-md text-xs text-kumo-subtle">
                        {d.note}
                      </div>
                    )}
                  </Table.Cell>
                  <Table.Cell>
                    <ExposureBadge exposure={d.exposure} />
                  </Table.Cell>
                  <Table.Cell>
                    <DomainStatus domain={d} />
                  </Table.Cell>
                  <Table.Cell className="text-sm text-kumo-subtle">
                    {d.source === "route" ? "Wrangler config" : "Dashboard"}
                  </Table.Cell>
                  <Table.Cell>
                    <div className="flex items-center justify-end gap-1">
                      {edge && (
                        <SwitchExposure
                          domain={d}
                          tunnel={edge.tunnel}
                          onDone={onChange}
                        />
                      )}
                      <RemoveDomain domain={d} onDone={onChange} />
                    </div>
                  </Table.Cell>
                </Table.Row>
              ))}
            </Table.Body>
          </Table>
        )}
      </Section>
    </>
  );
}

function ExposureBadge({ exposure }: { exposure: Exposure }) {
  return exposure === "public" ? (
    <Badge variant="primary">
      <GlobeHemisphereWestIcon className="mr-1 inline" />
      Public
    </Badge>
  ) : (
    <Badge variant="neutral">
      <HouseIcon className="mr-1 inline" />
      Internal
    </Badge>
  );
}

function DomainStatus({ domain }: { domain: Domain }) {
  if (domain.status === "error") {
    return (
      <Tooltip content={domain.error}>
        <span className="inline-flex items-center gap-1 text-sm text-kumo-danger">
          <WarningIcon /> Error
        </span>
      </Tooltip>
    );
  }
  return (
    <Badge variant="outline">
      {domain.status === "active" ? "Active" : domain.status || "Pending"}
    </Badge>
  );
}

function messagesNote(messages: { code: number; message: string }[]) {
  return messages.map((m) => m.message).join(" ");
}

function AddDomain({
  app,
  status,
  onDone,
}: {
  app: App;
  status: Status;
  onDone: () => void;
}) {
  const [open, setOpen] = useState(false);
  const [name, setName] = useState("");
  const [zone, setZone] = useState("");
  const [sub, setSub] = useState(app.name);
  const [exposure, setExposure] = useState<Exposure>("internal");
  const [busy, setBusy] = useState(false);
  // Domains Homeflare knows (its own, the resolver's, Cloudflare's), to pick
  // from like Cloudflare's "Connect domain".
  const zones = useLoad(
    () => (open ? api.zones() : Promise.resolve(undefined)),
    [open],
  );
  const choices = (zones.data?.domains ?? []).filter(
    (d) => d.builtin || d.cloudflare || d.resolver,
  );
  // Start on the first domain other than Homeflare's own (whose
  // <app>.<domain> name the Worker already has).
  const chosen = zone || (choices.find((d) => !d.builtin)?.name ?? "other");
  const picking = chosen !== "other";
  const host = (
    picking ? (sub.trim() ? `${sub.trim()}.${chosen}` : chosen) : name.trim()
  )
    .toLowerCase()
    .replace(/\.$/, "");
  const invalid = host !== "" && !hostname.test(host);

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setBusy(true);
    try {
      const res = await api.putDomain(host, app.name, exposure);
      const note = messagesNote(res.messages);
      toasts.add({
        title: "Domain added",
        description: `${host} now serves ${app.name}.${note ? " " + note : ""}`,
        variant:
          res.result.status === "error" || res.result.warning
            ? "warning"
            : "success",
      });
      setOpen(false);
      setName("");
      setZone("");
      setSub(app.name);
      setExposure("internal");
      onDone();
    } catch (err) {
      notifyError(err, "Couldn't add the domain");
    } finally {
      setBusy(false);
    }
  };

  return (
    <Dialog.Root open={open} onOpenChange={setOpen}>
      <Dialog.Trigger
        render={(p) => (
          <Button {...p} variant="primary" size="sm" icon={PlusIcon}>
            Add domain
          </Button>
        )}
      />
      <Dialog size="lg" className="p-6">
        <Dialog.Title className="text-lg font-semibold">
          Add a custom domain
        </Dialog.Title>
        <form onSubmit={submit} className="mt-4 flex flex-col gap-4">
          {choices.length > 0 && (
            <Select
              label="Domain"
              className="w-full"
              items={{
                ...Object.fromEntries(
                  choices.map((d) => [
                    d.name,
                    d.name +
                      (d.builtin
                        ? " (Homeflare's)"
                        : d.cloudflare
                          ? ""
                          : " (this network only)"),
                  ]),
                ),
                other: "Another hostname…",
              }}
              value={chosen}
              onValueChange={(v) => setZone(String(v))}
            />
          )}
          {picking && (
            <Input
              label="Subdomain"
              value={sub}
              onChange={(e) => setSub(e.target.value)}
              description={`${host}. Leave empty for ${chosen} itself.`}
            />
          )}
          {!picking && (
            <Input
              label={choices.length > 0 ? "Hostname" : "Domain"}
              value={name}
              onChange={(e) => setName(e.target.value)}
              placeholder={`${app.name}.example.com`}
              variant={invalid ? "error" : "default"}
              error={
                invalid ? "Enter a hostname, like app.example.com." : undefined
              }
              description={
                status.edge.dns
                  ? "Homeflare creates the DNS record in Cloudflare."
                  : "DNS isn't managed here: point the hostname at Homeflare yourself."
              }
              required
            />
          )}
          <Radio.Group
            legend="Exposure"
            value={exposure}
            onValueChange={(v) => setExposure(v as Exposure)}
            appearance="card"
          >
            <Radio.Item
              value="internal"
              label="Internal"
              description="Served on your network only, with a certificate from Let's Encrypt."
            />
            <Radio.Item
              value="public"
              label="Public"
              disabled={!status.edge.tunnel}
              description={
                status.edge.tunnel
                  ? "Served on the internet through the Cloudflare Tunnel. Keep it one level below your zone (app.example.com, not app.lab.example.com): Cloudflare's free certificate doesn't cover deeper names."
                  : "Needs a Cloudflare Tunnel (TUNNEL_TOKEN and CF_API_TOKEN)."
              }
            />
          </Radio.Group>
          <div className="flex justify-end gap-2">
            <Dialog.Close render={(p) => <Button {...p}>Cancel</Button>} />
            <Button
              type="submit"
              variant="primary"
              loading={busy}
              disabled={!host || invalid}
            >
              Add domain
            </Button>
          </div>
        </form>
      </Dialog>
    </Dialog.Root>
  );
}

function SwitchExposure({
  domain,
  tunnel,
  onDone,
}: {
  domain: Domain;
  tunnel: boolean;
  onDone: () => void;
}) {
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const target: Exposure = domain.exposure === "public" ? "internal" : "public";
  if (target === "public" && !tunnel) return null;

  const apply = async () => {
    setBusy(true);
    try {
      const res = await api.putDomain(domain.name, domain.app, target);
      const note = messagesNote(res.messages);
      toasts.add({
        title: target === "public" ? "Domain is public" : "Domain is internal",
        description: `${domain.name} updated.${note ? " " + note : ""}`,
        variant:
          res.result.status === "error" || res.result.warning
            ? "warning"
            : "success",
      });
      setOpen(false);
      onDone();
    } catch (e) {
      notifyError(e, "Couldn't change the domain");
    } finally {
      setBusy(false);
    }
  };

  return (
    <Dialog.Root open={open} onOpenChange={setOpen}>
      <Dialog.Trigger
        render={(p) => (
          <Button {...p} size="sm" variant="ghost">
            {target === "public" ? "Make public" : "Make internal"}
          </Button>
        )}
      />
      <Dialog size="sm" className="p-6">
        <Dialog.Title className="text-lg font-semibold">
          Make {domain.name} {target}?
        </Dialog.Title>
        <Dialog.Description className="mt-2 text-kumo-subtle">
          {target === "public"
            ? "Anyone on the internet can reach it through the Cloudflare Tunnel. Its DNS record becomes a proxied CNAME to the tunnel."
            : "It's removed from the tunnel and its DNS record points at your network."}
        </Dialog.Description>
        <div className="mt-6 flex justify-end gap-2">
          <Dialog.Close render={(p) => <Button {...p}>Cancel</Button>} />
          <Button variant="primary" loading={busy} onClick={apply}>
            {target === "public" ? "Make public" : "Make internal"}
          </Button>
        </div>
      </Dialog>
    </Dialog.Root>
  );
}

function RemoveDomain({
  domain,
  onDone,
}: {
  domain: Domain;
  onDone: () => void;
}) {
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const remove = async () => {
    setBusy(true);
    try {
      await api.deleteDomain(domain.name);
      toasts.add({
        title: "Domain removed",
        description: `${domain.name} no longer serves ${domain.app}.`,
        variant: "success",
      });
      setOpen(false);
      onDone();
    } catch (e) {
      notifyError(e, "Couldn't remove the domain");
    } finally {
      setBusy(false);
    }
  };
  return (
    <Dialog.Root open={open} onOpenChange={setOpen}>
      <Dialog.Trigger
        render={(p) => (
          <Button
            {...p}
            size="sm"
            variant="ghost"
            shape="square"
            icon={TrashIcon}
            aria-label={`Remove ${domain.name}`}
          />
        )}
      />
      <Dialog size="sm" className="p-6">
        <Dialog.Title className="text-lg font-semibold">
          Remove {domain.name}?
        </Dialog.Title>
        <Dialog.Description className="mt-2 text-kumo-subtle">
          Homeflare stops serving it and deletes the DNS record it created.
          {domain.source === "route" &&
            " It comes back on the next deploy while it's in the Wrangler config's routes."}
        </Dialog.Description>
        <div className="mt-6 flex justify-end gap-2">
          <Dialog.Close render={(p) => <Button {...p}>Cancel</Button>} />
          <Button variant="destructive" loading={busy} onClick={remove}>
            Remove
          </Button>
        </div>
      </Dialog>
    </Dialog.Root>
  );
}
