import { useState } from "react";
import { Badge, Banner, Button, Dialog, Empty, LayerCard, Loader, Table } from "@cloudflare/kumo";
import { SignOutIcon } from "@phosphor-icons/react";
import { api, type MCPClient, type MCPSettings } from "../api";
import { ago, fullDate, notifyError, useLoad } from "../lib";
import { PageHeader } from "../components/page-header";
import { Copyable, PublicHostname } from "../components/public-hostname";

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
          <MCPHostname d={data} onChange={reload} />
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

function MCPHostname({ d, onChange }: { d: MCPSettings; onChange: () => void }) {
  return (
    <Card title="Public hostname">
      <PublicHostname d={d} what="MCP" sub="homeflare-mcp" save={api.putMCPSettings} onChange={onChange}>
        A public hostname, through the Cloudflare Tunnel, that passes only the MCP endpoint and its sign-in to Homeflare; anything else there gets a 404.
        Every call still needs a signed-in client or an API token.
      </PublicHostname>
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
