import { useEffect, useState } from "react";
import { Badge, Banner, Button, ClipboardText, Dialog, Empty, Input, LayerCard, Loader, Select, Switch, Table } from "@cloudflare/kumo";
import { SignOutIcon } from "@phosphor-icons/react";
import { api, type MCPClient, type MCPSettings } from "../api";
import { ago, fullDate, notifyError, toasts, useLoad } from "../lib";
import { PageHeader } from "../components/page-header";

function Card(props: { title: string; children: React.ReactNode; flush?: boolean }) {
  return (
    <LayerCard className="p-0">
      <LayerCard.Secondary className="font-medium">{props.title}</LayerCard.Secondary>
      <LayerCard.Primary className={props.flush ? "p-0" : "space-y-3"}>{props.children}</LayerCard.Primary>
    </LayerCard>
  );
}

export function MCPPage() {
  const { data, error, reload } = useLoad(api.mcpSettings);
  return (
    <>
      <PageHeader
        title="MCP server"
        description="Lets MCP clients such as Claude read and run Homeflare through its API: Workers, logs, metrics, builds, storage and the rest. Clients sign in with your Homeflare password (OAuth) and get an API token of their own."
      />
      {error && <Banner variant="error">{error.message}</Banner>}
      {!data ? (
        !error && <Loader />
      ) : (
        <div className="space-y-4">
          <Connect d={data} />
          <PublicHostname d={data} onChange={reload} />
          <Clients d={data} onChange={reload} />
        </div>
      )}
    </>
  );
}

function Connect({ d }: { d: MCPSettings }) {
  const url = d.public_url || d.lan_url;
  return (
    <Card title="Connect">
      <Copyable label="On your network" text={d.lan_url} empty="Needs HOMEFLARE_DOMAIN" />
      <Copyable label="From the internet" text={d.public_url} empty="Off: turn on a public hostname below" />
      {url && <Copyable label="Claude Code, on a machine that can reach it" text={`claude mcp add --transport http homeflare ${url}`} />}
      <p className="text-sm text-kumo-subtle">
        Claude (claude.ai and the apps): Settings → Connectors → Add custom connector, with the public URL. Claude connects from the internet, so it needs
        the public hostname. Either way, a Homeflare sign-in page opens: choose everything or read only.
      </p>
    </Card>
  );
}

/** A labelled value with a copy button, wrapping rather than cut off on a phone. */
function Copyable({ label, text, empty }: { label: string; text?: string; empty?: string }) {
  return (
    <div className="space-y-1">
      <div className="text-sm text-kumo-subtle">{label}</div>
      {text ? (
        <ClipboardText text={text} className="w-full max-w-full [&_span]:break-all [&_span]:whitespace-normal" />
      ) : (
        <div className="text-sm text-kumo-subtle">{empty}</div>
      )}
    </div>
  );
}

const OTHER = "__other__";

/** The zone hostname h is in, of zones; "" when none. */
function zoneOf(h: string, zones: string[]) {
  return zones.filter((z) => h === z || h.endsWith("." + z)).sort((a, b) => b.length - a.length)[0] ?? "";
}

function PublicHostname({ d, onChange }: { d: MCPSettings; onChange: () => void }) {
  const zoneList = useLoad(() => api.zones(), []);
  const zones = (zoneList.data?.domains ?? []).filter((z) => z.cloudflare).map((z) => z.name);
  const [zone, setZone] = useState<string>();
  const [sub, setSub] = useState("");
  const [other, setOther] = useState(d.hostname);
  const [busy, setBusy] = useState(false);
  // Split the saved hostname into a Cloudflare zone and its subdomain.
  useEffect(() => {
    if (!zoneList.data) return;
    const h = d.hostname;
    const z = h ? zoneOf(h, zones) : (zones[0] ?? "");
    setZone(z || OTHER);
    setSub(!h ? "homeflare-mcp" : h === z ? "" : h.slice(0, -(z.length + 1)));
    setOther(h);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [d.hostname, zoneList.data]);
  const picking = zone !== undefined && zone !== OTHER;
  const host = (picking ? (sub.trim() ? `${sub.trim()}.${zone}` : zone) : other.trim()).toLowerCase().replace(/\.$/, "");
  const save = async (enabled: boolean) => {
    setBusy(true);
    try {
      const res = await api.putMCPSettings({ enabled, hostname: host });
      toasts.add({ title: enabled ? `MCP is public at ${res.hostname}` : "The public MCP hostname is off", variant: "success" });
      onChange();
    } catch (e) {
      notifyError(e, "Couldn't change the MCP hostname");
    } finally {
      setBusy(false);
    }
  };
  const renamed = d.enabled && host !== d.hostname;
  return (
    <Card title="Public hostname">
      <Switch
        label="Reachable from the internet"
        checked={d.enabled}
        disabled={busy || (!d.tunnel && !d.enabled) || (!d.enabled && !host)}
        onCheckedChange={(on) => save(on)}
      />
      <p className="text-xs text-kumo-subtle">
        A public hostname, through the Cloudflare Tunnel, that passes only the MCP endpoint and its sign-in to Homeflare; anything else there gets a 404.
        Every call still needs a signed-in client or an API token.
      </p>
      <div className="flex flex-wrap items-end gap-2">
        {picking && (
          <>
            <Input className="w-full font-mono md:w-56" label="Subdomain" placeholder="homeflare-mcp" value={sub} onChange={(e) => setSub(e.target.value)} />
            <span className="hidden pb-2 font-mono md:block">.</span>
          </>
        )}
        {zones.length > 0 && (
          <Select
            label="Domain"
            className="w-full md:w-56"
            items={{ ...Object.fromEntries(zones.map((z) => [z, z])), [OTHER]: "Another hostname…" }}
            value={zone ?? OTHER}
            onValueChange={(v) => setZone(String(v))}
          />
        )}
        {!picking && (
          <Input
            className="w-full font-mono md:w-72"
            label="Hostname"
            placeholder="homeflare-mcp.example.com"
            value={other}
            onChange={(e) => setOther(e.target.value)}
          />
        )}
        {renamed && (
          <Button size="sm" loading={busy} onClick={() => save(true)}>
            Rename
          </Button>
        )}
      </div>
      {picking && host && <p className="text-xs text-kumo-subtle">The hostname will be <span className="font-mono">{host}</span>.</p>}
      {!d.tunnel && <Banner variant="default">This needs a Cloudflare Tunnel: set TUNNEL_TOKEN and CF_API_TOKEN and re-run install.sh.</Banner>}
      {d.enabled && d.error && <Banner variant="error">{d.error}</Banner>}
      {d.enabled && d.warning && <Banner variant="alert">{d.warning}</Banner>}
      {d.enabled && d.note && <Banner variant="default">{d.note}</Banner>}
    </Card>
  );
}

function Clients({ d, onChange }: { d: MCPSettings; onChange: () => void }) {
  return (
    <Card title="Signed-in clients" flush>
      {d.clients.length === 0 ? (
        <Empty size="sm" title="No clients signed in" description="A client appears here once you allow it on the sign-in page." />
      ) : (
        <Table>
          <Table.Header>
            <Table.Row>
              <Table.Head>Client</Table.Head>
              <Table.Head>Access</Table.Head>
              <Table.Head>Signed in</Table.Head>
              <Table.Head>Last used</Table.Head>
              <Table.Head />
            </Table.Row>
          </Table.Header>
          <Table.Body>
            {d.clients.map((c) => (
              <Table.Row key={c.id}>
                <Table.Cell className="font-medium">
                  {c.name}
                  {c.scope && <div className="text-xs font-normal text-kumo-subtle">Only {c.scope.join(", ")}</div>}
                </Table.Cell>
                <Table.Cell>
                  <span title={c.groups.join(", ")}>
                    <Badge variant={c.access === "admin" ? "primary" : "neutral"}>
                      {c.access === "admin" ? "Everything" : c.access === "read" ? "Read only" : c.groups.join(", ")}
                    </Badge>
                  </span>
                </Table.Cell>
                <Table.Cell title={fullDate(c.created_on)}>{ago(c.created_on)}</Table.Cell>
                <Table.Cell title={fullDate(c.last_used_on)}>{c.last_used_on ? ago(c.last_used_on) : "Never"}</Table.Cell>
                <Table.Cell className="text-right">
                  <SignOut client={c} onDone={onChange} />
                </Table.Cell>
              </Table.Row>
            ))}
          </Table.Body>
        </Table>
      )}
    </Card>
  );
}

function SignOut({ client, onDone }: { client: MCPClient; onDone: () => void }) {
  const [open, setOpen] = useState(false);
  return (
    <Dialog.Root open={open} onOpenChange={setOpen}>
      <Dialog.Trigger render={(p) => <Button {...p} size="sm" variant="ghost" icon={SignOutIcon}>Sign out</Button>} />
      <Dialog size="sm" className="p-6">
        <Dialog.Title className="text-lg font-semibold">Sign out {client.name}?</Dialog.Title>
        <Dialog.Description className="mt-2 text-sm text-kumo-subtle">
          Its API token is deleted at once. It has to sign in again to use Homeflare.
        </Dialog.Description>
        <div className="mt-6 flex justify-end gap-2">
          <Dialog.Close render={(p) => <Button {...p}>Cancel</Button>} />
          <Button
            variant="destructive"
            onClick={async () => {
              try {
                await api.signOutMCPClient(client.id);
                setOpen(false);
                onDone();
              } catch (e) {
                notifyError(e, "Couldn't sign the client out");
              }
            }}
          >
            Sign out
          </Button>
        </div>
      </Dialog>
    </Dialog.Root>
  );
}
