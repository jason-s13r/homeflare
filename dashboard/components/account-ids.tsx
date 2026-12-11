import { useState } from "react";
import { Link } from "wouter";
import { Badge, ClipboardText, CodeBlock, Loader, Select, Table } from "@cloudflare/kumo";
import { api, type Account, type Pool } from "../api";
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

/** Every pool, its runtime and account ID (with a copy button). */
export function PoolTable({ pools }: { pools?: Pool[] }) {
  const accounts = useLoad(api.accounts);
  if (!accounts.data) return accounts.loading ? <Loader /> : null;
  const pool = (name: string) => pools?.find((p) => p.name === name);
  return (
    <Table>
      <Table.Header>
        <Table.Row>
          <Table.Head>Pool</Table.Head>
          <Table.Head>Runtime</Table.Head>
          <Table.Head>Account ID</Table.Head>
          <Table.Head>Workers</Table.Head>
        </Table.Row>
      </Table.Header>
      <Table.Body>
        {sorted(accounts.data).map((a) => {
          const p = pool(a.name);
          return (
            <Table.Row key={a.id}>
              <Table.Cell>
                <a
                  href={a.homeflare_worker ? `/workers/${encodeURIComponent(a.name)}` : `#${encodeURIComponent(a.name)}`}
                  className="font-medium text-kumo-link hover:underline"
                >
                  {a.name}
                </a>
              </Table.Cell>
              <Table.Cell>
                <Badge variant="secondary">{runtime(a)}</Badge>
              </Table.Cell>
              <Table.Cell>
                <ClipboardText text={a.id} size="sm" className="font-mono" />
              </Table.Cell>
              <Table.Cell className="text-sm">
                {p?.apps.length ? (
                  p.apps.map((w, i) => (
                    <span key={w}>
                      {i > 0 && ", "}
                      <Link href={`/workers/${encodeURIComponent(w)}`} className="text-kumo-link hover:underline">
                        {w}
                      </Link>
                    </span>
                  ))
                ) : (
                  <span className="text-kumo-subtle">None</span>
                )}
              </Table.Cell>
            </Table.Row>
          );
        })}
      </Table.Body>
    </Table>
  );
}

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
        A pool's name works as its account ID too. A new name makes a new workerd pool. A celld pool takes only its own Worker.
      </p>
    </div>
  );
}
