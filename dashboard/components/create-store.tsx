import { useState, type FormEvent } from "react";
import { Button, Dialog, Input, Select } from "@cloudflare/kumo";
import { PlusIcon } from "@phosphor-icons/react";
import { api } from "../api";
import { notifyError, toasts, useLoad } from "../lib";
import { useAccountId } from "../pages/d1";

const kinds = {
  d1: { label: "D1 database", field: "Name", placeholder: "my-data" },
  kv: { label: "KV namespace", field: "Title", placeholder: "SESSIONS" },
  r2: { label: "R2 bucket", field: "Name", placeholder: "my-files" },
} as const;

// Creates a D1 database, KV namespace or R2 bucket: in a workerd pool,
// where any of its Workers can bind it, or in no pool, where the first celld
// Worker to bind it keeps it.
export function CreateStore({ kind, onDone }: { kind: keyof typeof kinds; onDone: () => void }) {
  const k = kinds[kind];
  const all = useAccountId();
  const pools = useLoad(api.pools);
  const [open, setOpen] = useState(false);
  const [name, setName] = useState("");
  const [pool, setPool] = useState<string>();
  const [busy, setBusy] = useState(false);
  const workerd = (pools.data ?? []).filter((p) => !p.worker);
  const items: Record<string, string> = Object.fromEntries(workerd.map((p) => [p.id, `workerd pool ${p.name}`]));
  if (all) items[all] = "No pool (for a celld Worker to bind)";
  const target = pool ?? workerd.find((p) => p.name === "default")?.id ?? workerd[0]?.id ?? all;
  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (!target) return;
    setBusy(true);
    try {
      await api.createStore(target, kind, name.trim());
      toasts.add({ title: `${k.label} ${name.trim()} created`, variant: "success" });
      setOpen(false);
      setName("");
      onDone();
    } catch (err) {
      notifyError(err, `Couldn't create the ${k.label}`);
    } finally {
      setBusy(false);
    }
  };
  return (
    <Dialog.Root open={open} onOpenChange={setOpen}>
      <Dialog.Trigger
        render={(p) => (
          <Button {...p} variant="primary" icon={PlusIcon}>
            Create
          </Button>
        )}
      />
      <Dialog size="base" className="p-6">
        <Dialog.Title className="mb-4 text-lg font-semibold">Create a {k.label}</Dialog.Title>
        <form onSubmit={submit} className="flex flex-col gap-4">
          <Input label={k.field} className="w-full font-mono" placeholder={k.placeholder} value={name} onChange={(e) => setName(e.target.value)} autoFocus />
          {target && <Select label="Pool" className="w-full" items={items} value={target} onValueChange={(v) => setPool(String(v))} />}
          <p className="text-sm text-kumo-subtle">
            {target === all ? "The first celld Worker to bind it keeps it." : "Any Worker of the pool can bind it."}
          </p>
          <div className="flex justify-end gap-2">
            <Button type="button" onClick={() => setOpen(false)}>
              Cancel
            </Button>
            <Button type="submit" variant="primary" loading={busy} disabled={!name.trim() || !target}>
              Create
            </Button>
          </div>
        </form>
      </Dialog>
    </Dialog.Root>
  );
}
