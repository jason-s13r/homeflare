import { useState } from "react";
import {
  Banner,
  Button,
  Dialog,
  Empty,
  Input,
  LayerCard,
  Loader,
  Select,
  Table,
} from "@cloudflare/kumo";
import { GitBranchIcon, PlusIcon, TrashIcon } from "@phosphor-icons/react";
import { api, type GitAccount, type GitProvider } from "../api";
import { ago, fullDate, notifyError, toasts, useLoad } from "../lib";
import { PageHeader } from "../components/page-header";

export const providerName: Record<GitProvider, string> = {
  github: "GitHub",
  forgejo: "Forgejo / Gitea",
  gitlab: "GitLab",
};

// Where to make a token, and what it needs.
const tokenHelp: Record<
  GitProvider,
  (base: string) => { url: string; text: string }
> = {
  github: () => ({
    url: "https://github.com/settings/personal-access-tokens/new",
    text: "A fine-grained token: pick the repositories (or all), with Contents: Read-only. Add Webhooks: Read and write if Homeflare should create push webhooks.",
  }),
  forgejo: (base) => ({
    url: `${base || "https://<your server>"}/user/settings/applications`,
    text: "An access token with read:repository and read:user (write:repository too if Homeflare should create push webhooks).",
  }),
  gitlab: (base) => ({
    url: `${base || "https://gitlab.com"}/-/user_settings/personal_access_tokens`,
    text: "A personal access token with read_api and read_repository (api instead of read_api if Homeflare should create push webhooks).",
  }),
};

export function GitAccountsPage() {
  const list = useLoad(api.gitAccounts);
  return (
    <>
      <PageHeader
        title="Git accounts"
        description="Connect GitHub, a Forgejo or Gitea server, or GitLab to pick repositories when you connect a Worker to git. Builds clone with the account's token."
        actions={<AddAccount onAdded={list.reload} />}
      />
      {list.error && <Banner variant="error">{list.error.message}</Banner>}
      {!list.data && !list.error && <Loader />}
      {list.data && list.data.length === 0 && (
        <LayerCard>
          <LayerCard.Primary>
            <Empty
              icon={<GitBranchIcon size={40} className="text-kumo-inactive" />}
              title="No git accounts"
              description="Public repositories work without one: paste their URL when you connect a Worker."
            />
          </LayerCard.Primary>
        </LayerCard>
      )}
      {list.data && list.data.length > 0 && (
        <LayerCard className="p-0">
          <Table>
            <Table.Header>
              <Table.Row>
                <Table.Head>Account</Table.Head>
                <Table.Head>Provider</Table.Head>
                <Table.Head className="hidden md:table-cell">Server</Table.Head>
                <Table.Head className="hidden md:table-cell">Added</Table.Head>
                <Table.Head />
              </Table.Row>
            </Table.Header>
            <Table.Body>
              {list.data.map((a) => (
                <Table.Row key={a.id}>
                  <Table.Cell className="font-medium">{a.login}</Table.Cell>
                  <Table.Cell>{providerName[a.provider]}</Table.Cell>
                  <Table.Cell className="hidden font-mono text-sm md:table-cell">
                    {a.base_url.replace(/^https?:\/\//, "")}
                  </Table.Cell>
                  <Table.Cell className="hidden md:table-cell">
                    <span title={fullDate(a.created_on)}>
                      {ago(a.created_on)}
                    </span>
                  </Table.Cell>
                  <Table.Cell className="text-right">
                    <RemoveAccount account={a} onDone={list.reload} />
                  </Table.Cell>
                </Table.Row>
              ))}
            </Table.Body>
          </Table>
        </LayerCard>
      )}
    </>
  );
}

export function AddAccount({
  onAdded,
  label = "Connect account",
  variant = "primary",
}: {
  onAdded: (a: GitAccount) => void;
  label?: string;
  variant?: "primary" | "secondary";
}) {
  const [open, setOpen] = useState(false);
  const [provider, setProvider] = useState<GitProvider>("github");
  const [base, setBase] = useState("");
  const [token, setToken] = useState("");
  const [busy, setBusy] = useState(false);
  const help = tokenHelp[provider](base.replace(/\/+$/, ""));
  const ready =
    token.trim() && (provider !== "forgejo" || /^https?:\/\/\S+/.test(base));

  const submit = async () => {
    setBusy(true);
    try {
      const a = await api.addGitAccount({
        provider,
        base_url: base.trim() || undefined,
        token: token.trim(),
      });
      toasts.add({
        title: `Connected ${a.login} on ${providerName[a.provider]}`,
        variant: "success",
      });
      setOpen(false);
      setToken("");
      onAdded(a);
    } catch (e) {
      notifyError(e, "Couldn't connect the account");
    } finally {
      setBusy(false);
    }
  };

  return (
    <Dialog.Root open={open} onOpenChange={setOpen}>
      <Dialog.Trigger
        render={(p) => (
          <Button {...p} type="button" variant={variant} icon={PlusIcon}>
            {label}
          </Button>
        )}
      />
      <Dialog size="base" className="p-6">
        <Dialog.Title className="text-lg font-semibold">
          Connect a git account
        </Dialog.Title>
        <form
          className="mt-4 space-y-4"
          onSubmit={(e) => {
            e.preventDefault();
            e.stopPropagation(); // React bubbles through the portal to any form around the trigger
            if (ready) submit();
          }}
        >
          <Select
            label="Provider"
            className="w-56"
            items={providerName}
            value={provider}
            onValueChange={(v) => setProvider(v as GitProvider)}
          />
          {provider !== "github" && (
            <Input
              className="w-full font-mono"
              label="Server"
              description={
                provider === "gitlab"
                  ? "Leave empty for gitlab.com."
                  : "Your Forgejo or Gitea server."
              }
              placeholder={
                provider === "gitlab"
                  ? "https://gitlab.com"
                  : "https://git.example.com"
              }
              value={base}
              onChange={(e) => setBase(e.target.value)}
            />
          )}
          <div>
            <Input
              className="w-full font-mono"
              type="password"
              autoComplete="off"
              label="Access token"
              value={token}
              onChange={(e) => setToken(e.target.value)}
            />
            <p className="mt-1 text-xs text-kumo-subtle">
              {help.text}{" "}
              <a
                className="text-kumo-link hover:underline"
                href={help.url}
                target="_blank"
                rel="noreferrer"
              >
                Create one
              </a>
            </p>
          </div>
          <div className="flex justify-end gap-2 pt-2">
            <Dialog.Close render={(p) => <Button {...p}>Cancel</Button>} />
            <Button
              type="submit"
              variant="primary"
              disabled={!ready}
              loading={busy}
            >
              Connect
            </Button>
          </div>
        </form>
      </Dialog>
    </Dialog.Root>
  );
}

function RemoveAccount({
  account,
  onDone,
}: {
  account: GitAccount;
  onDone: () => void;
}) {
  const [open, setOpen] = useState(false);
  return (
    <Dialog.Root open={open} onOpenChange={setOpen}>
      <Dialog.Trigger
        render={(p) => (
          <Button
            {...p}
            variant="ghost"
            shape="square"
            aria-label={`Remove ${account.login}`}
            icon={TrashIcon}
          />
        )}
      />
      <Dialog size="sm" className="p-6">
        <Dialog.Title className="text-lg font-semibold">
          Remove {account.login}?
        </Dialog.Title>
        <Dialog.Description className="mt-2 text-sm text-kumo-subtle">
          Homeflare forgets the token. Revoke it on{" "}
          {providerName[account.provider]} too if you no longer need it.
        </Dialog.Description>
        <div className="mt-6 flex justify-end gap-2">
          <Dialog.Close render={(p) => <Button {...p}>Cancel</Button>} />
          <Button
            variant="destructive"
            onClick={async () => {
              try {
                await api.removeGitAccount(account.id);
                setOpen(false);
                onDone();
              } catch (e) {
                notifyError(e, "Couldn't remove the account");
              }
            }}
          >
            Remove
          </Button>
        </div>
      </Dialog>
    </Dialog.Root>
  );
}
