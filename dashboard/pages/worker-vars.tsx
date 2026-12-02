import { useState, type FormEvent } from "react";
import { Badge, Button, Dialog, Empty, Input, InputArea, Radio, Table } from "@cloudflare/kumo";
import { BracketsCurlyIcon, PencilSimpleIcon, PlusIcon, TrashIcon } from "@phosphor-icons/react";
import { api, type App, type Var } from "../api";
import { notifyError, toasts } from "../lib";
import { Section } from "./worker";

const varName = /^[A-Za-z_][A-Za-z0-9_]*$/;

function redeployNote(messages: { code: number; message: string }[]) {
  return messages.some((m) => m.code === 10102) ? " Redeployed with the change." : " It applies on the next deploy.";
}

export function VarsSection({ app, onChange }: { app: App; onChange: () => void }) {
  return (
    <Section
      title="Variables"
      description="Plain text or JSON, available to the Worker as env bindings. They apply to every deployment, so changing one redeploys the current build. Wrangler deploys keep them when the config sets keep_vars."
      actions={<EditVar app={app} onDone={onChange} />}
    >
      {app.vars.length === 0 ? (
        <Empty size="sm" icon={<BracketsCurlyIcon size={32} className="text-kumo-inactive" />} title="No variables" />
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
            {app.vars.map((v) => (
              <Table.Row key={v.name}>
                <Table.Cell>
                  <code className="font-mono text-sm">{v.name}</code>
                </Table.Cell>
                <Table.Cell>
                  <span className="flex items-center gap-2">
                    {v.type === "json" && <Badge variant="outline">JSON</Badge>}
                    <code className="max-w-md truncate font-mono text-sm text-kumo-subtle">{v.value}</code>
                  </span>
                </Table.Cell>
                <Table.Cell>
                  <div className="flex items-center justify-end gap-1">
                    <EditVar app={app} existing={v} onDone={onChange} />
                    <DeleteVar app={app} name={v.name} onDone={onChange} />
                  </div>
                </Table.Cell>
              </Table.Row>
            ))}
          </Table.Body>
        </Table>
      )}
    </Section>
  );
}

function EditVar({ app, existing, onDone }: { app: App; existing?: Var; onDone: () => void }) {
  const [open, setOpen] = useState(false);
  const [name, setName] = useState(existing?.name ?? "");
  const [type, setType] = useState<Var["type"]>(existing?.type ?? "plain_text");
  const [value, setValue] = useState(existing?.value ?? "");
  const [busy, setBusy] = useState(false);
  const badName = name !== "" && !varName.test(name);
  const clash = !existing && app.secrets.includes(name);
  let jsonError: string | undefined;
  if (type === "json" && value.trim() !== "") {
    try {
      JSON.parse(value);
    } catch (e) {
      jsonError = (e as Error).message;
    }
  }

  const reset = () => {
    setName(existing?.name ?? "");
    setType(existing?.type ?? "plain_text");
    setValue(existing?.value ?? "");
  };

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setBusy(true);
    try {
      const res = await api.putVar(app.name, name, type, type === "json" ? JSON.parse(value) : value);
      toasts.add({
        title: existing ? "Variable updated" : "Variable added",
        description: `${name} saved.${redeployNote(res.messages)}`,
        variant: "success",
      });
      setOpen(false);
      if (!existing) reset();
      onDone();
    } catch (err) {
      notifyError(err, "Couldn't save the variable");
    } finally {
      setBusy(false);
    }
  };

  return (
    <Dialog.Root
      open={open}
      onOpenChange={(o) => {
        setOpen(o);
        if (o) reset();
      }}
    >
      <Dialog.Trigger
        render={(p) =>
          existing ? (
            <Button {...p} size="sm" variant="ghost" shape="square" icon={PencilSimpleIcon} aria-label={`Edit ${existing.name}`} />
          ) : (
            <Button {...p} variant="primary" size="sm" icon={PlusIcon}>
              Add variable
            </Button>
          )
        }
      />
      <Dialog size="lg" className="p-6">
        <Dialog.Title className="text-lg font-semibold">{existing ? `Edit ${existing.name}` : "Add a variable"}</Dialog.Title>
        <form onSubmit={submit} className="mt-4 flex flex-col gap-4">
          {!existing && (
            <Input
              label="Name"
              value={name}
              onChange={(e) => setName(e.target.value)}
              placeholder="TIP_URL"
              variant={badName || clash ? "error" : "default"}
              error={badName ? "Letters, digits and underscores; can't start with a digit." : clash ? "A secret has this name." : undefined}
              required
            />
          )}
          <Radio.Group legend="Type" value={type} onValueChange={(v) => setType(v as Var["type"])} orientation="horizontal">
            <Radio.Item value="plain_text" label="Text" />
            <Radio.Item value="json" label="JSON" />
          </Radio.Group>
          {type === "json" ? (
            <InputArea
              label="Value"
              value={value}
              onChange={(e) => setValue(e.target.value)}
              placeholder='{"max": 4}'
              rows={5}
              className="font-mono"
              variant={jsonError ? "error" : "default"}
              error={jsonError}
              required
            />
          ) : (
            <Input label="Value" value={value} onChange={(e) => setValue(e.target.value)} />
          )}
          <div className="flex justify-end gap-2">
            <Dialog.Close render={(p) => <Button {...p}>Cancel</Button>} />
            <Button type="submit" variant="primary" loading={busy} disabled={!name || badName || clash || !!jsonError}>
              Save
            </Button>
          </div>
        </form>
      </Dialog>
    </Dialog.Root>
  );
}

function DeleteVar({ app, name, onDone }: { app: App; name: string; onDone: () => void }) {
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const remove = async () => {
    setBusy(true);
    try {
      const res = await api.deleteVar(app.name, name);
      toasts.add({ title: "Variable deleted", description: `${name} removed.${redeployNote(res.messages)}`, variant: "success" });
      setOpen(false);
      onDone();
    } catch (e) {
      notifyError(e, "Couldn't delete the variable");
    } finally {
      setBusy(false);
    }
  };
  return (
    <Dialog.Root open={open} onOpenChange={setOpen}>
      <Dialog.Trigger
        render={(p) => <Button {...p} size="sm" variant="ghost" shape="square" icon={TrashIcon} aria-label={`Delete ${name}`} />}
      />
      <Dialog size="sm" className="p-6">
        <Dialog.Title className="text-lg font-semibold">Delete {name}?</Dialog.Title>
        <Dialog.Description className="mt-2 text-kumo-subtle">
          {app.current ? "The Worker is redeployed without it." : "It won't be set on the first deploy."}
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
