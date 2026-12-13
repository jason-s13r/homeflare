import { useEffect, useState, type FormEvent } from "react";
import { Badge, Banner, Button, ClipboardText, Dialog, Empty, Input, LayerCard, Loader, Table } from "@cloudflare/kumo";
import { KeyIcon, PlusIcon } from "@phosphor-icons/react";
import { api, type Token } from "../api";
import { ago, fullDate, notifyError, toasts, useLoad } from "../lib";
import { everywhere, GroupPicker, ScopePicker, scopeEmpty, scopeResources, type TokenScope } from "../components/token-scope";
import { Copyable, PublicHostname } from "../components/public-hostname";
import { PageHeader } from "../components/page-header";
import { WranglerSetup } from "../components/account-ids";

export function TokensPage({ domain }: { domain: string }) {
  const { data, error, loading, reload } = useLoad(api.tokens);
  const expired = (data ?? []).filter((t) => t.status === "expired");
  return (
    <>
      <PageHeader
        title="API Tokens"
        description="Bearer tokens for Wrangler, CI and scripts. Set CLOUDFLARE_API_TOKEN to one, CLOUDFLARE_API_BASE_URL to this Homeflare's API, and CLOUDFLARE_ACCOUNT_ID to an account ID from Pools."
        actions={
          <>
            {expired.length > 0 && <RemoveExpired tokens={expired} onDone={reload} />}
            <CreateToken domain={domain} onDone={reload} />
          </>
        }
      />
      <PublicAPI />
      {error && <Banner variant="error">{error.message}</Banner>}
      {loading && !data && <Loader />}
      {data && data.length === 0 && (
        <LayerCard>
          <LayerCard.Primary>
            <Empty icon={<KeyIcon size={40} className="text-kumo-inactive" />} title="No API tokens" />
          </LayerCard.Primary>
        </LayerCard>
      )}
      {data && data.length > 0 && (
        <LayerCard className="p-0">
          <Table>
            <Table.Header>
              <Table.Row>
                <Table.Head>Name</Table.Head>
                <Table.Head>Permissions</Table.Head>
                <Table.Head>Last used</Table.Head>
                <Table.Head>Expires</Table.Head>
                <Table.Head>Status</Table.Head>
                <Table.Head />
              </Table.Row>
            </Table.Header>
            <Table.Body>
              {data.map((t) => (
                <TokenRow key={t.id} token={t} onChange={reload} />
              ))}
            </Table.Body>
          </Table>
        </LayerCard>
      )}
    </>
  );
}

/** The API's addresses, and its public hostname through the tunnel. */
function PublicAPI() {
  const { data: d, reload } = useLoad(api.publicAPISettings);
  if (!d) return null;
  return (
    <LayerCard className="mb-4 p-0">
      <LayerCard.Secondary className="font-medium">API address</LayerCard.Secondary>
      <LayerCard.Primary className="space-y-3">
        <Copyable label="On your network (CLOUDFLARE_API_BASE_URL)" text={d.lan_url} />
        <Copyable label="From the internet" text={d.public_url} empty="Off: turn on a public hostname below" />
        <PublicHostname d={d} what="The API" sub="homeflare-api" save={api.putPublicAPISettings} onChange={reload}>
          A public hostname, through the Cloudflare Tunnel, that passes only the API to Homeflare, for CI and scripts outside your network: every call
          needs an API token, and password sign-in isn't available there.
        </PublicHostname>
      </LayerCard.Primary>
    </LayerCard>
  );
}

function TokenRow({ token, onChange }: { token: Token; onChange: () => void }) {
  const groups = token.policies.flatMap((p) => p.permission_groups.map((g) => g.name ?? g.id));
  return (
    <Table.Row>
      <Table.Cell className="font-medium">{token.name}</Table.Cell>
      <Table.Cell>
        <span className="flex flex-wrap gap-1">
          {groups.map((g) => (
            <Badge key={g} variant="outline">
              {g}
            </Badge>
          ))}
        </span>
        {token.homeflare_scope && <div className="mt-1 text-xs text-kumo-subtle">Only {token.homeflare_scope.join(", ")}</div>}
      </Table.Cell>
      <Table.Cell>
        <span title={fullDate(token.last_used_on)}>{token.last_used_on ? ago(token.last_used_on) : "Never"}</span>
      </Table.Cell>
      <Table.Cell>
        <span title={fullDate(token.expires_on)}>{token.expires_on ? new Date(token.expires_on).toLocaleDateString() : "Never"}</span>
      </Table.Cell>
      <Table.Cell>
        <Badge variant={token.status === "active" ? "green" : token.status === "expired" ? "orange" : "neutral"}>{token.status}</Badge>
      </Table.Cell>
      <Table.Cell className="text-right">
        <RevokeToken token={token} onDone={onChange} />
      </Table.Cell>
    </Table.Row>
  );
}

// Expired tokens can't be used again; this clears them out in one go.
function RemoveExpired({ tokens, onDone }: { tokens: Token[]; onDone: () => void }) {
  const [busy, setBusy] = useState(false);
  const remove = async () => {
    setBusy(true);
    const results = await Promise.allSettled(tokens.map((t) => api.deleteToken(t.id)));
    const failed = results.filter((r) => r.status === "rejected").length;
    if (failed) notifyError(new Error(`${failed} of ${tokens.length} couldn't be removed`), "Couldn't remove every expired token");
    else toasts.add({ title: `Removed ${tokens.length} expired token${tokens.length === 1 ? "" : "s"}`, variant: "success" });
    setBusy(false);
    onDone();
  };
  return (
    <Button loading={busy} onClick={remove}>
      Remove {tokens.length} expired
    </Button>
  );
}

function RevokeToken({ token, onDone }: { token: Token; onDone: () => void }) {
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const revoke = async () => {
    setBusy(true);
    try {
      await api.deleteToken(token.id);
      toasts.add({ title: "Token revoked", description: token.name, variant: "success" });
      setOpen(false);
      onDone();
    } catch (e) {
      notifyError(e, "Couldn't revoke the token");
    } finally {
      setBusy(false);
    }
  };
  return (
    <Dialog.Root open={open} onOpenChange={setOpen}>
      <Dialog.Trigger
        render={(p) => (
          <Button {...p} size="sm" variant="secondary-destructive">
            Revoke
          </Button>
        )}
      />
      <Dialog size="sm" className="p-6">
        <Dialog.Title className="text-lg font-semibold">Revoke “{token.name}”?</Dialog.Title>
        <Dialog.Description className="mt-2 text-kumo-subtle">Anything using it stops working immediately.</Dialog.Description>
        <div className="mt-6 flex justify-end gap-2">
          <Dialog.Close render={(p) => <Button {...p}>Cancel</Button>} />
          <Button variant="destructive" loading={busy} onClick={revoke}>
            Revoke
          </Button>
        </div>
      </Dialog>
    </Dialog.Root>
  );
}

function CreateToken({ domain, onDone }: { domain: string; onDone: () => void }) {
  const groups = useLoad(api.permissionGroups);
  const [open, setOpen] = useState(false);
  const [name, setName] = useState("");
  const [selected, setSelected] = useState<string[]>([]);
  const [scope, setScope] = useState<TokenScope>(everywhere);
  const [expires, setExpires] = useState("");
  const [busy, setBusy] = useState(false);
  const [created, setCreated] = useState<Token>();

  const reset = () => {
    setName("");
    setSelected([]);
    setScope(everywhere);
    setExpires("");
    setCreated(undefined);
  };

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setBusy(true);
    try {
      const expiresOn = expires ? new Date(`${expires}T23:59:59`).toISOString() : undefined;
      setCreated(await api.createToken(name, selected, expiresOn, scopeResources(scope)));
      onDone();
    } catch (err) {
      notifyError(err, "Couldn't create the token");
    } finally {
      setBusy(false);
    }
  };

  return (
    <Dialog.Root
      open={open}
      onOpenChange={(o) => {
        setOpen(o);
        if (!o) reset();
      }}
    >
      <Dialog.Trigger
        render={(p) => (
          <Button {...p} variant="primary" icon={PlusIcon}>
            Create token
          </Button>
        )}
      />
      <Dialog size="lg" className="p-6">
        <Dialog.Title className="text-lg font-semibold">{created ? "Token created" : "Create API token"}</Dialog.Title>
        {created ? (
          <div className="mt-4 flex flex-col gap-4">
            <Banner variant="alert">Copy it now: it won't be shown again.</Banner>
            <ClipboardText text={created.value ?? ""} size="base" />
            <div>
              <div className="mb-1 text-sm font-medium">Use it with Wrangler</div>
              <WranglerSetup domain={domain} token={created.value} />
            </div>
            <S3Credentials domain={domain} id={created.id} value={created.value ?? ""} />
            <div className="flex justify-end">
              <Dialog.Close render={(p) => <Button {...p} variant="primary">Done</Button>} />
            </div>
          </div>
        ) : (
          <form onSubmit={submit} className="mt-4 flex flex-col gap-4">
            <Input label="Token name" value={name} onChange={(e) => setName(e.target.value)} placeholder="CI deploys" required />
            {groups.data ? <GroupPicker groups={groups.data} value={selected} onChange={setSelected} /> : <Loader />}
            <ScopePicker value={scope} onChange={setScope} />
            <Input
              label="Expires (optional)"
              type="date"
              value={expires}
              onChange={(e) => setExpires(e.target.value)}
              description="Leave empty for a token that doesn't expire."
            />
            <p className="text-sm text-kumo-subtle">A token can't have more permissions than you do.</p>
            <div className="flex justify-end gap-2">
              <Dialog.Close render={(p) => <Button {...p}>Cancel</Button>} />
              <Button type="submit" variant="primary" loading={busy} disabled={!name || selected.length === 0 || scopeEmpty(scope)}>
                Create token
              </Button>
            </div>
          </form>
        )}
      </Dialog>
    </Dialog.Root>
  );
}

// S3Credentials: the token as R2's S3 API takes it, as Cloudflare shows it:
// the access key ID is the token's ID, the secret its value's SHA-256.
function S3Credentials({ domain, id, value }: { domain: string; id: string; value: string }) {
  const [secret, setSecret] = useState("");
  useEffect(() => {
    crypto.subtle.digest("SHA-256", new TextEncoder().encode(value)).then((d) =>
      setSecret(Array.from(new Uint8Array(d), (b) => b.toString(16).padStart(2, "0")).join("")),
    );
  }, [value]);
  return (
    <div className="space-y-2">
      <div className="text-sm font-medium">Use it with S3 clients (R2)</div>
      <p className="text-xs text-kumo-subtle">
        Endpoint <code>{`https://<pool or account id>.r2.${domain}`}</code>, region <code>auto</code>, path-style. The token's R2 permissions apply.
      </p>
      <div className="text-xs text-kumo-subtle">Access key ID</div>
      <ClipboardText text={id} />
      <div className="text-xs text-kumo-subtle">Secret access key</div>
      <ClipboardText text={secret} />
    </div>
  );
}
