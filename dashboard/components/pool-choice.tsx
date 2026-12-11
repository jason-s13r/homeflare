import { useEffect, useState } from "react";
import { Input, Radio, Select } from "@cloudflare/kumo";
import { api } from "../api";
import { useLoad } from "../lib";
import { poolNameError } from "./runtime-picker";

// For a new Worker: an existing workerd pool, or a new pool, which asks for
// its runtime. A new workerd pool takes a name; a new celld pool is the
// Worker's own, named after it. Reports the runtime to send, or undefined
// while the choice is incomplete.
export function PoolChoice({ worker, onChange }: { worker: string; onChange: (runtime: string | undefined) => void }) {
  const pools = useLoad(api.pools);
  const workerd = (pools.data ?? []).filter((p) => !p.worker);
  const [mode, setMode] = useState<"existing" | "new">();
  const [pool, setPool] = useState<string>();
  const [runtime, setRuntime] = useState<"workerd" | "celld">("workerd");
  const [name, setName] = useState("");
  const taken = (n: string) => pools.data?.some((p) => p.name === n);
  const nameError = poolNameError(name) ?? (taken(name) ? "That pool exists: pick it under Existing pool" : undefined);
  const celldError = worker && taken(worker) ? `A pool named ${worker} exists: rename the Worker or use a workerd pool` : undefined;

  const m = mode ?? (pools.data && workerd.length === 0 ? "new" : "existing");
  const picked = pool ?? (workerd.find((p) => p.name === "default") ?? workerd[0])?.name;
  const result =
    m === "existing"
      ? picked && `pool:${picked}`
      : runtime === "celld"
        ? !celldError ? "celld" : undefined
        : name && !nameError ? `pool:${name}` : undefined;
  useEffect(() => onChange(result || undefined), [result]);

  return (
    <div className="flex flex-col gap-3">
      <Radio.Group legend="Pool" value={m} onValueChange={(v) => setMode(v as "existing" | "new")} orientation="horizontal">
        <Radio.Item value="existing" label="Existing pool" disabled={workerd.length === 0} />
        <Radio.Item value="new" label="New pool" />
      </Radio.Group>
      {m === "existing" && workerd.length > 0 && (
        <Select
          label="workerd pool"
          className="w-60"
          items={Object.fromEntries(workerd.map((p) => [p.name, `${p.name} (${p.apps.length} Worker${p.apps.length === 1 ? "" : "s"})`]))}
          value={picked}
          onValueChange={(v) => setPool(String(v))}
        />
      )}
      {m === "new" && (
        <>
          <Radio.Group legend="Runtime" value={runtime} onValueChange={(v) => setRuntime(v as "workerd" | "celld")} appearance="card">
            <Radio.Item value="workerd" label="workerd" description="A cluster for many Workers, sharing the pool's D1, KV and R2. Name it; add more Workers later." />
            <Radio.Item value="celld" label="celld" description={`This Worker alone, in a celld fleet of its own. The pool is named after it${worker ? ` (${worker})` : ""}.`} />
          </Radio.Group>
          {runtime === "workerd" && (
            <Input label="Pool name" className="w-60 font-mono" placeholder="shop" value={name} onChange={(e) => setName(e.target.value.toLowerCase())} error={nameError} />
          )}
          {runtime === "celld" && celldError && <p className="text-sm text-kumo-danger">{celldError}</p>}
        </>
      )}
    </div>
  );
}
