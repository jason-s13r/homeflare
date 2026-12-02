import { useState, type FormEvent } from "react";
import { Link, useLocation } from "wouter";
import {
  Badge,
  Banner,
  Breadcrumbs,
  Button,
  Checkbox,
  Dialog,
  Empty,
  Input,
  LayerCard,
  Loader,
  Select,
  Switch,
  Table,
} from "@cloudflare/kumo";
import {
  ArrowClockwiseIcon,
  CloudIcon,
  GlobeHemisphereWestIcon,
  MagnifyingGlassIcon,
  PencilSimpleIcon,
  PlusIcon,
  TrashIcon,
} from "@phosphor-icons/react";
import {
  api,
  type DNSOverview,
  type DNSRecord,
  type DNSRecordInput,
  type DomainEntry,
  type LookupResult,
  type ZoneDetail,
} from "../api";
import { notifyError, toasts, useLoad } from "../lib";
import { PageHeader } from "../components/page-header";

const networkLabel: Record<string, string> = {
  "": "All networks",
  lan: "LAN",
  tailnet: "Tailnet",
};

function ResolverOff() {
  return (
    <Banner variant="default" className="mb-4">
      Homeflare's resolver is off. Set <code>HOMEFLARE_DNS=on</code> in{" "}
      <code>homeflare.env</code> and run <code>install.sh</code> again:
      Homeflare then runs CoreDNS for your LAN and tailnet and answers the
      domains here.
    </Banner>
  );
}

// --- Domains ---

export function DomainsPage() {
  const [refresh, setRefresh] = useState(0);
  const { data, error, loading, reload } = useLoad(
    () => api.zones(refresh > 0),
    [refresh],
  );
  const [adding, setAdding] = useState(false);
  return (
    <>
      <PageHeader
        title="Domains"
        description="The domains Homeflare knows: its own, the ones its resolver answers on your network, and the ones in your Cloudflare account."
        actions={
          <>
            <Button
              icon={ArrowClockwiseIcon}
              onClick={() => setRefresh((n) => n + 1)}
              loading={loading && refresh > 0}
            >
              Refresh
            </Button>
            {data?.resolver && (
              <Button
                variant="primary"
                icon={PlusIcon}
                onClick={() => setAdding(true)}
              >
                Add a domain
              </Button>
            )}
          </>
        }
      />
      {error && <Banner variant="error">{error.message}</Banner>}
      {!data ? (
        !error && <Loader />
      ) : (
        <>
          {!data.resolver && <ResolverOff />}
          {data.cloudflare_error && (
            <Banner variant="alert" className="mb-4">
              Couldn't list your Cloudflare domains: {data.cloudflare_error}. To
              list them, give Homeflare's API token (<code>CF_API_TOKEN</code>)
              the <strong>Zone → Zone → Read</strong> permission for the zones
              you want here.
            </Banner>
          )}
          <LayerCard className="p-0">
            {data.domains.length === 0 ? (
              <Empty
                size="sm"
                icon={
                  <GlobeHemisphereWestIcon
                    size={32}
                    className="text-kumo-inactive"
                  />
                }
                title="No domains yet"
              />
            ) : (
              <Table>
                <Table.Header>
                  <Table.Row>
                    <Table.Head>Domain</Table.Head>
                    <Table.Head>On your network</Table.Head>
                    <Table.Head>Cloudflare</Table.Head>
                    <Table.Head className="text-right">Records</Table.Head>
                  </Table.Row>
                </Table.Header>
                <Table.Body>
                  {data.domains.map((d) => (
                    <DomainRow key={d.name} d={d} />
                  ))}
                </Table.Body>
              </Table>
            )}
          </LayerCard>
          {!data.cloudflare && (
            <p className="mt-3 text-xs text-kumo-subtle">
              With <code>CF_API_TOKEN</code> set (and Zone → Zone → Read), your
              Cloudflare domains are listed here too.
            </p>
          )}
        </>
      )}
      {adding && (
        <ZoneDialog
          onClose={() => setAdding(false)}
          onSaved={() => {
            setAdding(false);
            reload();
          }}
        />
      )}
    </>
  );
}

function DomainRow({ d }: { d: DomainEntry }) {
  return (
    <Table.Row>
      <Table.Cell>
        <Link
          href={`/domains/${d.name}`}
          className="font-mono text-sm text-kumo-link hover:underline"
        >
          {d.name}
        </Link>
        {d.comment && (
          <div className="text-xs text-kumo-subtle">{d.comment}</div>
        )}
      </Table.Cell>
      <Table.Cell>
        <div className="flex flex-wrap gap-1.5">
          {d.builtin && <Badge variant="primary">Homeflare's domain</Badge>}
          {d.resolver && !d.builtin && (
            <Badge variant="secondary">
              {d.local ? "Answered here only" : "Answered here"}
            </Badge>
          )}
          {!d.resolver && (
            <span className="text-sm text-kumo-subtle">Public DNS</span>
          )}
        </div>
      </Table.Cell>
      <Table.Cell>
        {d.cloudflare ? (
          <span className="inline-flex items-center gap-1.5 text-sm">
            <CloudIcon className="text-kumo-subtle" />
            {d.status === "active" ? "Active" : d.status}
          </span>
        ) : (
          <span className="text-sm text-kumo-subtle">—</span>
        )}
      </Table.Cell>
      <Table.Cell className="text-right tabular-nums">
        {d.resolver ? d.records + d.generated : "—"}
      </Table.Cell>
    </Table.Row>
  );
}

function ZoneDialog({
  zone,
  onClose,
  onSaved,
  onDelete,
}: {
  zone?: ZoneDetail["zone"];
  onClose: () => void;
  onSaved: (name: string) => void;
  onDelete?: () => void;
}) {
  const [name, setName] = useState(zone?.name ?? "");
  const [local, setLocal] = useState(zone?.local ?? false);
  const [comment, setComment] = useState(zone?.comment ?? "");
  const [busy, setBusy] = useState(false);
  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setBusy(true);
    try {
      const n = name.trim().toLowerCase().replace(/\.$/, "");
      if (zone) await api.updateDNSZone(zone.name, local, comment);
      else await api.addDNSZone(n, local, comment);
      toasts.add({
        title: zone ? "Domain saved" : `${n} added`,
        variant: "success",
      });
      onSaved(n);
    } catch (err) {
      notifyError(err, "Couldn't save the domain");
    } finally {
      setBusy(false);
    }
  };
  return (
    <Dialog.Root open onOpenChange={(o) => !o && onClose()}>
      <Dialog size="base" className="p-6">
        <Dialog.Title className="text-lg font-semibold">
          {zone ? `${zone.name} settings` : "Add a domain"}
        </Dialog.Title>
        <Dialog.Description className="mt-1 text-sm text-kumo-subtle">
          Homeflare's resolver answers this domain's records on your LAN and
          tailnet.
        </Dialog.Description>
        <form className="mt-4 space-y-4" onSubmit={submit}>
          {!zone && (
            <Input
              className="w-full font-mono"
              label="Domain"
              placeholder="home.arpa"
              value={name}
              onChange={(e) => setName(e.target.value)}
              autoFocus
              required
            />
          )}
          <Checkbox
            label="Only on this network"
            checked={local}
            onCheckedChange={(v) => setLocal(Boolean(v))}
          />
          <p className="-mt-2 ml-6 text-xs text-kumo-subtle">
            {local
              ? "Names without a record here don't exist. Right for a domain of your own like home.arpa."
              : "Names without a record here are looked up publicly. Right for a real domain where you override a few names at home."}
          </p>
          <Input
            className="w-full"
            label="Note (optional)"
            value={comment}
            onChange={(e) => setComment(e.target.value)}
          />
          <div className="flex items-center gap-2">
            {onDelete && (
              <Button
                type="button"
                variant="destructive"
                icon={TrashIcon}
                onClick={onDelete}
              >
                Remove domain
              </Button>
            )}
            <span className="flex-1" />
            <Button type="button" onClick={onClose}>
              Cancel
            </Button>
            <Button type="submit" variant="primary" loading={busy}>
              {zone ? "Save" : "Add domain"}
            </Button>
          </div>
        </form>
      </Dialog>
    </Dialog.Root>
  );
}

// --- A domain's DNS records ---

export function DomainPage({ zone }: { zone: string }) {
  const [, navigate] = useLocation();
  const detail = useLoad(() => api.dnsZone(zone), [zone]);
  const list = useLoad(() => api.zones(), []);
  const entry = list.data?.domains.find((d) => d.name === zone);
  const [editing, setEditing] = useState<DNSRecord | "new">();
  const [settings, setSettings] = useState(false);
  const z = detail.data;
  const notAnswered =
    detail.error && entry && !entry.resolver && list.data?.resolver;

  return (
    <>
      <PageHeader
        above={
          <Breadcrumbs>
            <Breadcrumbs.Link href="/domains">Domains</Breadcrumbs.Link>
            <Breadcrumbs.Separator />
            <Breadcrumbs.Current>{zone}</Breadcrumbs.Current>
          </Breadcrumbs>
        }
        title={<span className="font-mono">{zone}</span>}
        description={
          z?.zone.builtin
            ? "Homeflare's own domain: everything under it goes to this machine, unless a record here says otherwise."
            : z
              ? z.zone.local
                ? "Answered on your network only. Names without a record don't exist."
                : "Answered on your network. Names without a record here are looked up publicly."
              : entry?.cloudflare
                ? "In your Cloudflare account."
                : ""
        }
        actions={
          z && (
            <>
              {!z.zone.builtin && (
                <Button
                  icon={PencilSimpleIcon}
                  onClick={() => setSettings(true)}
                >
                  Settings
                </Button>
              )}
              <Button
                variant="primary"
                icon={PlusIcon}
                onClick={() => setEditing("new")}
              >
                Add record
              </Button>
            </>
          )
        }
      />
      {list.data && !list.data.resolver && <ResolverOff />}
      {notAnswered && (
        <LayerCard className="p-4">
          <p className="text-sm">
            Devices on your network look this domain up in public DNS
            (Cloudflare). Add it to Homeflare's resolver to give some of its
            names different answers at home, like a service's LAN address.
          </p>
          <Button
            className="mt-3"
            variant="primary"
            onClick={async () => {
              try {
                await api.addDNSZone(zone, false);
                detail.reload();
                list.reload();
              } catch (err) {
                notifyError(err, "Couldn't add the domain");
              }
            }}
          >
            Answer {zone} on my network too
          </Button>
        </LayerCard>
      )}
      {detail.error && !notAnswered && list.data?.resolver && (
        <Banner variant="error">{detail.error.message}</Banner>
      )}
      {z && (
        <>
          <LayerCard className="p-0">
            <LayerCard.Secondary className="flex items-center justify-between">
              <div className="font-medium">DNS records</div>
              <span className="text-xs text-kumo-subtle">
                @ is this machine:{" "}
                {Object.entries(z.addresses)
                  .map(([n, ip]) => `${ip} on the ${n === "lan" ? "LAN" : n}`)
                  .join(", ")}
              </span>
            </LayerCard.Secondary>
            <LayerCard.Primary className="p-0">
              {z.records.length + z.generated.length === 0 ? (
                <Empty
                  size="sm"
                  icon={
                    <GlobeHemisphereWestIcon
                      size={32}
                      className="text-kumo-inactive"
                    />
                  }
                  title="No records yet"
                  description="Add a record to answer a name in this domain on your network."
                />
              ) : (
                <Table>
                  <Table.Header>
                    <Table.Row>
                      <Table.Head className="w-20">Type</Table.Head>
                      <Table.Head>Name</Table.Head>
                      <Table.Head>Content</Table.Head>
                      <Table.Head>Networks</Table.Head>
                      <Table.Head>From</Table.Head>
                      <Table.Head className="w-20" />
                    </Table.Row>
                  </Table.Header>
                  <Table.Body>
                    {z.records.map((r) => (
                      <Table.Row key={r.id}>
                        <Table.Cell>
                          <Badge variant="outline">{r.type}</Badge>
                        </Table.Cell>
                        <Table.Cell className="font-mono text-sm">
                          {r.name}
                          {r.comment && (
                            <div className="font-sans text-xs text-kumo-subtle">
                              {r.comment}
                            </div>
                          )}
                        </Table.Cell>
                        <Table.Cell className="break-all font-mono text-sm">
                          {r.value === "@" ? "This machine" : r.value}
                        </Table.Cell>
                        <Table.Cell className="whitespace-nowrap text-sm">
                          {networkLabel[r.network ?? ""]}
                        </Table.Cell>
                        <Table.Cell className="text-sm text-kumo-subtle">
                          You
                        </Table.Cell>
                        <Table.Cell>
                          <div className="flex justify-end gap-1">
                            <Button
                              size="sm"
                              variant="ghost"
                              shape="square"
                              icon={PencilSimpleIcon}
                              aria-label={`Edit ${r.name}`}
                              onClick={() => setEditing(r)}
                            />
                            <Button
                              size="sm"
                              variant="ghost"
                              shape="square"
                              icon={TrashIcon}
                              aria-label={`Delete ${r.name}`}
                              onClick={async () => {
                                try {
                                  await api.deleteDNSRecord(zone, r.id);
                                  detail.reload();
                                } catch (err) {
                                  notifyError(
                                    err,
                                    "Couldn't delete the record",
                                  );
                                }
                              }}
                            />
                          </div>
                        </Table.Cell>
                      </Table.Row>
                    ))}
                    {z.generated.map((r) => (
                      <Table.Row key={"g" + r.name}>
                        <Table.Cell>
                          <Badge variant="outline">{r.type}</Badge>
                        </Table.Cell>
                        <Table.Cell className="font-mono text-sm">
                          {r.name}
                        </Table.Cell>
                        <Table.Cell className="whitespace-nowrap text-sm">
                          This machine
                        </Table.Cell>
                        <Table.Cell className="whitespace-nowrap text-sm">
                          All networks
                        </Table.Cell>
                        <Table.Cell className="text-sm">
                          {r.link ? (
                            <Link
                              href={r.link}
                              className="text-kumo-link hover:underline"
                            >
                              {r.source}
                            </Link>
                          ) : (
                            <span className="text-kumo-subtle">{r.source}</span>
                          )}
                        </Table.Cell>
                        <Table.Cell>
                          <span className="block text-right text-xs text-kumo-subtle">
                            Homeflare
                          </span>
                        </Table.Cell>
                      </Table.Row>
                    ))}
                  </Table.Body>
                </Table>
              )}
            </LayerCard.Primary>
          </LayerCard>
          {z.records.length > 0 && z.generated.length > 0 && (
            <p className="mt-3 text-xs text-kumo-subtle">
              Your records are checked first, then Homeflare's.
            </p>
          )}
        </>
      )}
      {editing && z && (
        <RecordDialog
          zone={zone}
          record={editing === "new" ? undefined : editing}
          onClose={() => setEditing(undefined)}
          onSaved={() => {
            setEditing(undefined);
            detail.reload();
          }}
        />
      )}
      {settings && z && (
        <ZoneSettings
          zone={z.zone}
          onClose={() => setSettings(false)}
          onSaved={() => {
            setSettings(false);
            detail.reload();
          }}
          onDeleted={() => navigate("/domains")}
        />
      )}
    </>
  );
}

function ZoneSettings(props: {
  zone: ZoneDetail["zone"];
  onClose: () => void;
  onSaved: () => void;
  onDeleted: () => void;
}) {
  const [confirm, setConfirm] = useState(false);
  if (confirm)
    return (
      <Dialog.Root open onOpenChange={(o) => !o && props.onClose()}>
        <Dialog size="sm" className="p-6">
          <Dialog.Title className="text-lg font-semibold">
            Stop answering {props.zone.name}?
          </Dialog.Title>
          <Dialog.Description className="mt-2 text-sm text-kumo-subtle">
            Its {props.zone.records} record{props.zone.records === 1 ? "" : "s"}{" "}
            go too. Devices then look its names up publicly.
          </Dialog.Description>
          <div className="mt-6 flex justify-end gap-2">
            <Button onClick={props.onClose}>Cancel</Button>
            <Button
              variant="destructive"
              onClick={async () => {
                try {
                  await api.deleteDNSZone(props.zone.name);
                  toasts.add({
                    title: `${props.zone.name} removed`,
                    variant: "success",
                  });
                  props.onDeleted();
                } catch (err) {
                  notifyError(err, "Couldn't remove the domain");
                }
              }}
            >
              Remove domain
            </Button>
          </div>
        </Dialog>
      </Dialog.Root>
    );
  return (
    <ZoneDialog
      zone={props.zone}
      onClose={props.onClose}
      onSaved={props.onSaved}
      onDelete={() => setConfirm(true)}
    />
  );
}

function RecordDialog({
  zone,
  record,
  onClose,
  onSaved,
}: {
  zone: string;
  record?: DNSRecord;
  onClose: () => void;
  onSaved: () => void;
}) {
  const relative = (n: string) =>
    n === zone
      ? "@"
      : n.endsWith("." + zone)
        ? n.slice(0, -zone.length - 1)
        : n;
  const [type, setType] = useState<DNSRecordInput["type"]>(record?.type ?? "A");
  const [name, setName] = useState(record ? relative(record.name) : "");
  const [machine, setMachine] = useState(record ? record.value === "@" : false);
  const [value, setValue] = useState(
    record && record.value !== "@" ? record.value : "",
  );
  const [network, setNetwork] = useState<string>(record?.network ?? "");
  const [ttl, setTTL] = useState(String(record?.ttl ?? 60));
  const [comment, setComment] = useState(record?.comment ?? "");
  const [busy, setBusy] = useState(false);

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setBusy(true);
    try {
      await api.putDNSRecord(zone, record?.id, {
        type,
        name: name.trim() || "@",
        value: type === "A" && machine ? "@" : value.trim(),
        network: network as DNSRecordInput["network"],
        ttl: Number(ttl) || 60,
        comment,
      });
      toasts.add({
        title: record ? "Record saved" : "Record added",
        variant: "success",
      });
      onSaved();
    } catch (err) {
      notifyError(err, "Couldn't save the record");
    } finally {
      setBusy(false);
    }
  };

  return (
    <Dialog.Root open onOpenChange={(o) => !o && onClose()}>
      <Dialog size="lg" className="p-6">
        <Dialog.Title className="text-lg font-semibold">
          {record ? "Edit record" : "Add a record"}
        </Dialog.Title>
        <form className="mt-4 space-y-4" onSubmit={submit}>
          <div className="grid gap-3 sm:grid-cols-[8rem_1fr]">
            <Select
              label="Type"
              items={{ A: "A", AAAA: "AAAA", TXT: "TXT" }}
              value={type}
              onValueChange={(v) => setType(v as DNSRecordInput["type"])}
            />
            <div>
              <Input
                className="w-full font-mono"
                label="Name"
                placeholder="nas, *.lab, or @"
                value={name}
                onChange={(e) => setName(e.target.value)}
                autoFocus={!record}
              />
              <p className="mt-1 text-xs text-kumo-subtle">
                {name.trim() === "" || name.trim() === "@"
                  ? zone
                  : name.trim() === zone || name.trim().endsWith("." + zone)
                    ? name.trim()
                    : `${name.trim()}.${zone}`}
                {name.trim().startsWith("*.")
                  ? " (and everything under it)"
                  : ""}
              </p>
            </div>
          </div>
          {type === "A" && (
            <Checkbox
              label="This machine (its LAN address on the LAN, its Tailscale address on the tailnet)"
              checked={machine}
              onCheckedChange={(v) => setMachine(Boolean(v))}
            />
          )}
          {!(type === "A" && machine) && (
            <Input
              className="w-full font-mono"
              label={
                type === "TXT"
                  ? "Content"
                  : "IPv" + (type === "A" ? "4" : "6") + " address"
              }
              placeholder={
                type === "A"
                  ? "192.168.50.20"
                  : type === "AAAA"
                    ? "fd00::20"
                    : "v=spf1 -all"
              }
              value={value}
              onChange={(e) => setValue(e.target.value)}
              required
            />
          )}
          <div className="grid gap-3 sm:grid-cols-2">
            <Select
              label="Answer on"
              items={networkLabel}
              value={network}
              onValueChange={(v) => setNetwork(String(v))}
            />
            <Input
              label="TTL (seconds)"
              type="number"
              min={1}
              max={86400}
              value={ttl}
              onChange={(e) => setTTL(e.target.value)}
            />
          </div>
          <Input
            className="w-full"
            label="Note (optional)"
            value={comment}
            onChange={(e) => setComment(e.target.value)}
          />
          <div className="flex justify-end gap-2">
            <Button type="button" onClick={onClose}>
              Cancel
            </Button>
            <Button type="submit" variant="primary" loading={busy}>
              {record ? "Save" : "Add record"}
            </Button>
          </div>
        </form>
      </Dialog>
    </Dialog.Root>
  );
}

// --- The resolver ---

export function DNSPage() {
  const { data, error, reload } = useLoad(api.dns);
  if (error) return <Banner variant="error">{error.message}</Banner>;
  if (!data) return <Loader />;
  return (
    <>
      <PageHeader
        title="DNS"
        description="Homeflare's resolver: CoreDNS answering your domains on the LAN and the tailnet, and forwarding everything else."
        actions={
          data.enabled && (
            <Link
              href="/processes/container/homeflare-dns?tab=output"
              className="text-sm text-kumo-link hover:underline"
            >
              CoreDNS's output
            </Link>
          )
        }
      />
      {!data.enabled ? (
        <ResolverOff />
      ) : (
        <>
          {data.error && (
            <Banner variant="error" className="mb-4">
              The last change didn't reach CoreDNS: {data.error}
            </Banner>
          )}
          <Networks data={data} />
          <Lookup domain={data.domain} />
          <Upstreams data={data} onSaved={reload} />
          {data.outside && data.outside.length > 0 && (
            <LayerCard className="mt-6 p-0">
              <LayerCard.Secondary>
                <div className="font-medium">Other names answered here</div>
                <div className="text-sm text-kumo-subtle">
                  Internal custom domains outside your domains, answered with
                  this machine's address.
                </div>
              </LayerCard.Secondary>
              <LayerCard.Primary className="p-0">
                <ul className="divide-y divide-kumo-line">
                  {data.outside.map((r) => (
                    <li
                      key={r.name}
                      className="flex justify-between gap-3 px-4 py-2 text-sm"
                    >
                      <span className="font-mono">{r.name}</span>
                      {r.link ? (
                        <Link
                          href={r.link}
                          className="text-kumo-link hover:underline"
                        >
                          {r.source}
                        </Link>
                      ) : (
                        <span className="text-kumo-subtle">{r.source}</span>
                      )}
                    </li>
                  ))}
                </ul>
              </LayerCard.Primary>
            </LayerCard>
          )}
        </>
      )}
    </>
  );
}

function Networks({ data }: { data: DNSOverview }) {
  const lan = data.networks?.find((n) => n.name === "lan");
  const ts = data.networks?.find((n) => n.name === "tailnet");
  return (
    <div className="grid gap-4 md:grid-cols-2">
      <LayerCard className="p-0">
        <LayerCard.Secondary className="flex items-center justify-between">
          <div className="font-medium">LAN</div>
          {lan?.on ? (
            <Badge variant="primary">On</Badge>
          ) : (
            <Badge variant="secondary">Off</Badge>
          )}
        </LayerCard.Secondary>
        <LayerCard.Primary className="space-y-2 p-4 text-sm">
          {lan?.on ? (
            <>
              <p>
                Listens on <code>{lan.ip}:53</code> (the firewall forwards it to
                port {lan.port}).
              </p>
              <p className="text-kumo-subtle">
                To use it on every device, set your router's DHCP DNS server to{" "}
                <code>{lan.ip}</code>. Keep the router's own address handed out
                too, so devices still resolve names while this machine is off.
              </p>
            </>
          ) : (
            <p className="text-kumo-subtle">
              Needs this machine's LAN address: set{" "}
              <code>HOMEFLARE_EDGE_IP</code> in <code>homeflare.env</code>.
            </p>
          )}
        </LayerCard.Primary>
      </LayerCard>
      <LayerCard className="p-0">
        <LayerCard.Secondary className="flex items-center justify-between">
          <div className="font-medium">Tailnet</div>
          {ts?.on ? (
            <Badge variant="primary">On</Badge>
          ) : (
            <Badge variant="secondary">Off</Badge>
          )}
        </LayerCard.Secondary>
        <LayerCard.Primary className="space-y-2 p-4 text-sm">
          {ts?.on ? (
            <>
              <p>
                Listens on <code>{ts.ip}:53</code> (the firewall forwards it to
                port {ts.port}).
              </p>
              <p className="text-kumo-subtle">
                In Tailscale's admin console, under DNS, add a custom nameserver{" "}
                <code>{ts.ip}</code> restricted to <code>{data.domain}</code>{" "}
                (and any of your domains you want on the tailnet).
              </p>
            </>
          ) : (
            <p className="text-kumo-subtle">
              Without Tailscale this is off. With it, <code>install.sh</code>{" "}
              fills in <code>HOMEFLARE_TAILSCALE_IP</code> and the tailnet gets
              its own answers.
            </p>
          )}
        </LayerCard.Primary>
      </LayerCard>
    </div>
  );
}

function Lookup({ domain }: { domain: string }) {
  const [name, setName] = useState(`dash.${domain}`);
  const [type, setType] = useState("A");
  const [busy, setBusy] = useState(false);
  const [res, setRes] = useState<LookupResult>();
  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setBusy(true);
    try {
      setRes(await api.dnsLookup(name.trim(), type));
    } catch (err) {
      notifyError(err, "Lookup failed");
    } finally {
      setBusy(false);
    }
  };
  return (
    <LayerCard className="mt-6 p-0">
      <LayerCard.Secondary>
        <div className="font-medium">Look up a name</div>
        <div className="text-sm text-kumo-subtle">
          Asks each network's server, the way a device there would.
        </div>
      </LayerCard.Secondary>
      <LayerCard.Primary className="p-4">
        <form onSubmit={submit} className="flex flex-wrap items-end gap-2">
          <div className="min-w-64 flex-1">
            <Input
              className="w-full font-mono"
              aria-label="Name"
              value={name}
              onChange={(e) => setName(e.target.value)}
            />
          </div>
          <Select
            aria-label="Type"
            className="w-28"
            items={{ A: "A", AAAA: "AAAA", TXT: "TXT" }}
            value={type}
            onValueChange={(v) => setType(String(v))}
          />
          <Button type="submit" icon={MagnifyingGlassIcon} loading={busy}>
            Look up
          </Button>
        </form>
        {res && (
          <dl className="mt-4 grid grid-cols-[6rem_1fr] gap-x-4 gap-y-2 text-sm">
            {res.results.map((r) => (
              <div key={r.network} className="contents">
                <dt className="text-kumo-subtle">
                  {networkLabel[r.network] ?? r.network}
                </dt>
                <dd>
                  {r.error ? (
                    <span className="text-kumo-danger">{r.error}</span>
                  ) : (
                    <span className="font-mono">{r.answers.join(", ")}</span>
                  )}{" "}
                  <span className="text-xs text-kumo-subtle">
                    · {r.ms.toFixed(1)} ms
                  </span>
                </dd>
              </div>
            ))}
          </dl>
        )}
      </LayerCard.Primary>
    </LayerCard>
  );
}

function Upstreams({
  data,
  onSaved,
}: {
  data: DNSOverview;
  onSaved: () => void;
}) {
  const [text, setText] = useState((data.upstreams ?? []).join(" "));
  const [log, setLog] = useState(data.log_queries ?? false);
  const [busy, setBusy] = useState(false);
  const save = async (logQueries = log) => {
    setBusy(true);
    try {
      await api.putDNSSettings(
        text.split(/[\s,]+/).filter(Boolean),
        logQueries,
      );
      toasts.add({ title: "Resolver settings saved", variant: "success" });
      onSaved();
    } catch (err) {
      notifyError(err, "Couldn't save");
    } finally {
      setBusy(false);
    }
  };
  return (
    <LayerCard className="mt-6 p-0">
      <LayerCard.Secondary>
        <div className="font-medium">Everything else</div>
        <div className="text-sm text-kumo-subtle">
          Other names go to these resolvers, and answers are cached for up to 5
          minutes.
        </div>
      </LayerCard.Secondary>
      <LayerCard.Primary className="space-y-4 p-4">
        <form
          className="flex flex-wrap items-end gap-2"
          onSubmit={(e) => {
            e.preventDefault();
            void save();
          }}
        >
          <div className="min-w-64 flex-1">
            <Input
              className="w-full font-mono"
              label="Upstream resolvers"
              description="IP addresses, optionally with :port; tls://IP for DNS over TLS."
              value={text}
              onChange={(e) => setText(e.target.value)}
            />
          </div>
          <Button type="submit" loading={busy}>
            Save
          </Button>
        </form>
        <Switch
          label="Log every query (in CoreDNS's output)"
          checked={log}
          onCheckedChange={(on) => {
            setLog(on);
            void save(on);
          }}
        />
      </LayerCard.Primary>
    </LayerCard>
  );
}
