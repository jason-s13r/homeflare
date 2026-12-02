import { useState, type FormEvent } from "react";
import {
  Badge,
  Banner,
  Button,
  Dialog,
  Empty,
  Input,
  SensitiveInput,
  Table,
} from "@cloudflare/kumo";
import { LockKeyIcon, PlusIcon, TrashIcon } from "@phosphor-icons/react";
import { api, type App } from "../api";
import { notifyError, toasts, useLoad } from "../lib";
import { Section } from "./worker";
import { VarsSection } from "./worker-vars";

const secretName = /^[A-Za-z_][A-Za-z0-9_]*$/;

export function SecretsTab({
  app,
  onChange,
}: {
  app: App;
  onChange: () => void;
}) {
  const account = useLoad(api.account);
  const accountId = account.data?.id;
  return (
    <>
      <VarsSection app={app} onChange={onChange} />
      <Section
        title="Secrets"
        description="Encrypted at rest and available to the Worker as env bindings. Changing one redeploys the current build."
        actions={
          accountId && (
            <AddSecret app={app} accountId={accountId} onDone={onChange} />
          )
        }
      >
        {account.error && (
          <Banner variant="error">{account.error.message}</Banner>
        )}
        {app.secrets.length === 0 ? (
          <Empty
            size="sm"
            icon={<LockKeyIcon size={32} className="text-kumo-inactive" />}
            title="No secrets"
          />
        ) : (
          <Table>
            <Table.Header>
              <Table.Row>
                <Table.Head>Name</Table.Head>
                <Table.Head>Value</Table.Head>
                <Table.Head />
              </Table.Row>
            </Table.Header>
            <Table.Body>
              {app.secrets.map((name) => (
                <Table.Row key={name}>
                  <Table.Cell>
                    <code className="font-mono text-sm">{name}</code>
                  </Table.Cell>
                  <Table.Cell>
                    <Badge variant="neutral">Encrypted</Badge>
                  </Table.Cell>
                  <Table.Cell className="text-right">
                    {accountId && (
                      <DeleteSecret
                        app={app}
                        accountId={accountId}
                        name={name}
                        onDone={onChange}
                      />
                    )}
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

function redeployNote(messages: { code: number; message: string }[]) {
  return messages.some((m) => m.code === 10102)
    ? " Redeployed with the change."
    : " It applies on the next deploy.";
}

function AddSecret({
  app,
  accountId,
  onDone,
}: {
  app: App;
  accountId: string;
  onDone: () => void;
}) {
  const [open, setOpen] = useState(false);
  const [name, setName] = useState("");
  const [value, setValue] = useState("");
  const [busy, setBusy] = useState(false);
  const exists = app.secrets.includes(name);
  const invalid = name !== "" && !secretName.test(name);

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setBusy(true);
    try {
      const res = await api.putSecret(accountId, app.name, name, value);
      toasts.add({
        title: exists ? "Secret updated" : "Secret added",
        description: `${name} saved.${redeployNote(res.messages)}`,
        variant: "success",
      });
      setOpen(false);
      setName("");
      setValue("");
      onDone();
    } catch (err) {
      notifyError(err, "Couldn't save the secret");
    } finally {
      setBusy(false);
    }
  };

  return (
    <Dialog.Root open={open} onOpenChange={setOpen}>
      <Dialog.Trigger
        render={(p) => (
          <Button {...p} variant="primary" size="sm" icon={PlusIcon}>
            Add secret
          </Button>
        )}
      />
      <Dialog size="lg" className="p-6">
        <Dialog.Title className="text-lg font-semibold">
          Add a secret
        </Dialog.Title>
        <form onSubmit={submit} className="mt-4 flex flex-col gap-4">
          <Input
            label="Name"
            value={name}
            onChange={(e) => setName(e.target.value)}
            placeholder="API_KEY"
            variant={invalid ? "error" : "default"}
            error={
              invalid
                ? "Letters, digits and underscores; can't start with a digit."
                : undefined
            }
            description={
              exists
                ? "A secret with this name exists; saving replaces it."
                : undefined
            }
            required
          />
          <SensitiveInput
            label="Value"
            value={value}
            onChange={(e) => setValue(e.target.value)}
            required
          />
          <div className="flex justify-end gap-2">
            <Dialog.Close render={(p) => <Button {...p}>Cancel</Button>} />
            <Button
              type="submit"
              variant="primary"
              loading={busy}
              disabled={!name || invalid}
            >
              Save
            </Button>
          </div>
        </form>
      </Dialog>
    </Dialog.Root>
  );
}

function DeleteSecret({
  app,
  accountId,
  name,
  onDone,
}: {
  app: App;
  accountId: string;
  name: string;
  onDone: () => void;
}) {
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const remove = async () => {
    setBusy(true);
    try {
      const res = await api.deleteSecret(accountId, app.name, name);
      toasts.add({
        title: "Secret deleted",
        description: `${name} removed.${redeployNote(res.messages)}`,
        variant: "success",
      });
      setOpen(false);
      onDone();
    } catch (e) {
      notifyError(e, "Couldn't delete the secret");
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
            aria-label={`Delete ${name}`}
          />
        )}
      />
      <Dialog size="sm" className="p-6">
        <Dialog.Title className="text-lg font-semibold">
          Delete {name}?
        </Dialog.Title>
        <Dialog.Description className="mt-2 text-kumo-subtle">
          {app.current
            ? "The Worker is redeployed without it."
            : "It won't be set on the first deploy."}
        </Dialog.Description>
        <div className="mt-6 flex justify-end gap-2">
          <Dialog.Close render={(p) => <Button {...p}>Cancel</Button>} />
          <Button variant="destructive" loading={busy} onClick={remove}>
            Delete
          </Button>
        </div>
      </Dialog>
    </Dialog.Root>
  );
}
