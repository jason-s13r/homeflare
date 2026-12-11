import { Input, Select } from "@cloudflare/kumo";
import { api } from "../api";
import { useLoad } from "../lib";

// Where a Worker runs: "" (Homeflare's default for new Workers), "celld",
// "workerd", "pool:<name>" for an existing pool, or a new pool by name,
// which the platform creates.

export const NEW_POOL = "pool:+new";
export const poolNameError = (n: string) =>
  !n ? undefined : !/^[a-z][a-z0-9-]{0,39}$/.test(n) ? "1-40 lowercase letters, digits and hyphens, starting with a letter" : n === "homeflare" ? "That's Homeflare's own account" : undefined;

/** The runtime to send: a new pool's name becomes pool:<name>. */
export function pickedRuntime(choice: string, newPool: string): string {
  return choice === NEW_POOL ? `pool:${newPool.trim()}` : choice;
}

export function RuntimePicker({
  value,
  onChange,
  newPool,
  onNewPool,
  exclude,
  withDefault,
  label = "Runs on",
}: {
  value: string;
  onChange: (v: string) => void;
  newPool: string;
  onNewPool: (v: string) => void;
  /** A choice to leave out (where the Worker runs now). */
  exclude?: string;
  /** Offer "" for Homeflare's default for new Workers. */
  withDefault?: boolean;
  label?: string;
}) {
  const pools = useLoad(api.pools);
  const items: Record<string, string> = {};
  if (withDefault) items[""] = "Default (workerd pool default, unless set otherwise)";
  for (const p of pools.data ?? []) if (!p.worker) items[`pool:${p.name}`] = `workerd pool ${p.name}`;
  items[NEW_POOL] = "New workerd pool…";
  items.celld = "celld pool of its own";
  items.workerd = "workerd process of its own";
  if (exclude) delete items[exclude];
  const exists = (n: string) => pools.data?.some((p) => p.name === n);
  // exists covers pools of one too: their names are taken.
  const nameError = poolNameError(newPool) ?? (exists(newPool) ? "That pool exists: pick it above" : undefined);
  return (
    <div className="flex flex-wrap items-end gap-2">
      <Select label={label} className="w-60" items={items} value={value} onValueChange={(v) => onChange(String(v))} />
      {value === NEW_POOL && (
        <Input
          label="Pool name"
          className="w-56 font-mono"
          placeholder="shop"
          value={newPool}
          onChange={(e) => onNewPool(e.target.value.toLowerCase())}
          error={nameError}
        />
      )}
    </div>
  );
}

/** Whether the choice is complete (a new pool needs a good, unused name). */
export function runtimeReady(choice: string, newPool: string): boolean {
  return choice !== NEW_POOL || (!!newPool && !poolNameError(newPool));
}
