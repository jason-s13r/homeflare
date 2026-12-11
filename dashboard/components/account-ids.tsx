import { useState } from "react";
import { CodeBlock, Select } from "@cloudflare/kumo";
import { api, type Account } from "../api";
import { useLoad } from "../lib";

// Every account is a pool: a workerd pool of many Workers, or a pool of one
// Worker named after it (its own celld fleet). The id is
// CLOUDFLARE_ACCOUNT_ID, and the runtime follows from the pool.

const runtime = (a: Account) => a.homeflare_runtime ?? "workerd";

export const wranglerEnv = (domain: string, accountId: string, token?: string) =>
  `export CLOUDFLARE_API_BASE_URL=https://api.${domain}/client/v4
export CLOUDFLARE_API_TOKEN=${token || "<an API token>"}
export CLOUDFLARE_ACCOUNT_ID=${accountId}
npx wrangler deploy`;

/** workerd pools first, then pools of one. */
const sorted = (list: Account[]) =>
  [...list].sort((a, b) => Number(!!a.homeflare_worker) - Number(!!b.homeflare_worker) || a.name.localeCompare(b.name));

/** Pick a pool; the Wrangler environment for it, ready to copy. */
export function WranglerSetup({ domain, token }: { domain: string; token?: string }) {
  const accounts = useLoad(api.accounts);
  const [picked, setPicked] = useState<string>();
  const list = sorted(accounts.data ?? []);
  const id = picked ?? list[0]?.id;
  const items = Object.fromEntries(list.map((a) => [a.id, `${a.name} (${runtime(a)})`]));
  return (
    <div className="flex flex-col gap-2">
      {list.length > 1 && <Select label="Deploy into" className="w-64" items={items} value={id} onValueChange={(v) => setPicked(v as string)} />}
      <CodeBlock lang="bash" code={wranglerEnv(domain, id ?? "<account id>", token)} />
      <p className="text-xs text-kumo-subtle">
        A pool's name works as its account ID too. A new name makes a workerd pool; {"celld_<worker>"} makes a celld pool for that Worker, and takes only it.
      </p>
    </div>
  );
}
