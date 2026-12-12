import { useEffect, useState } from "react";
import { Badge, Banner, Button, CodeBlock, Dialog, Empty, Input, LayerCard, Loader, Switch, Table } from "@cloudflare/kumo";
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
      <dl className="grid grid-cols-[max-content_1fr] gap-x-4 gap-y-1 text-sm">
        <dt className="text-kumo-subtle">On your network</dt>
        <dd className="font-mono">{d.lan_url || "Needs HOMEFLARE_DOMAIN"}</dd>
        <dt className="text-kumo-subtle">From the internet</dt>
        <dd className="font-mono">{d.public_url || <span className="font-sans text-kumo-subtle">Off: turn on a public hostname below</span>}</dd>
      </dl>
      <p className="text-sm text-kumo-subtle">Claude Code on a machine that can reach it:</p>
      <CodeBlock lang="bash" code={`claude mcp add --transport http homeflare ${url}`} />
      <p className="text-sm text-kumo-subtle">
        Claude (claude.ai and the apps): Settings → Connectors → Add custom connector, with the public URL. Claude connects from the internet, so it needs
        the public hostname. Either way, a Homeflare sign-in page opens: choose everything or read only.
      </p>
    </Card>
  );
}

function PublicHostname({ d, onChange }: { d: MCPSettings; onChange: () => void }) {
  const [host, setHost] = useState(d.hostname);
  const [busy, setBusy] = useState(false);
  useEffect(() => setHost(d.hostname), [d.hostname]);
  const save = async (enabled: boolean) => {
    setBusy(true);
    try {
      const res = await api.putMCPSettings({ enabled, hostname: host.trim() });
      toasts.add({ title: enabled ? `MCP is public at ${res.hostname}` : "The public MCP hostname is off", variant: "success" });
      onChange();
    } catch (e) {
      notifyError(e, "Couldn't change the MCP hostname");
    } finally {
      setBusy(false);
    }
  };
  const renamed = d.enabled && host.trim() !== d.hostname;
  return (
    <Card title="Public hostname">
      <Switch
        label="Reachable from the internet"
        checked={d.enabled}
        disabled={busy || (!d.tunnel && !d.enabled) || (!d.enabled && !host.trim())}
        onCheckedChange={(on) => save(on)}
      />
      <p className="text-xs text-kumo-subtle">
        A public hostname, through the Cloudflare Tunnel, that passes only the MCP endpoint and its sign-in to Homeflare; anything else there gets a 404.
        Every call still needs a signed-in client or an API token.
      </p>
      <div className="flex flex-wrap items-end gap-2">
        <Input
          className="w-72 font-mono"
          label="Hostname"
          placeholder="homeflare-mcp.example.com"
          value={host}
          onChange={(e) => setHost(e.target.value)}
        />
        {renamed && (
          <Button size="sm" loading={busy} onClick={() => save(true)}>
            Rename
          </Button>
        )}
      </div>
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
                <Table.Cell className="font-medium">{c.name}</Table.Cell>
                <Table.Cell>
                  <Badge variant={c.access === "admin" ? "primary" : "neutral"}>{c.access === "admin" ? "Everything" : "Read only"}</Badge>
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
