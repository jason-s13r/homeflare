import { useState } from "react";
import { Link } from "wouter";
import { Badge, ClipboardText, CodeBlock, Loader, Select, Table } from "@cloudflare/kumo";
import { api, type Account, type Pool } from "../api";
import { useLoad } from "../lib";

// Accounts are what Cloudflare's API and Wrangler call accounts: one per
// pool, and one per Worker outside a pool (its own celld fleet or workerd
// process). The id is CLOUDFLARE_ACCOUNT_ID.

const kind = (a: Account) => (a.homeflare_pool ? "pool" : (a.homeflare_runtime ?? "celld"));
const pick = (a: Account) => (a.homeflare_pool ? `pool ${a.name}` : `${a.name} (${kind(a)})`);

export const wranglerEnv = (domain: string, accountId: string, token?: string) =>
  `export CLOUDFLARE_API_BASE_URL=https://api.${domain}/client/v4
export CLOUDFLARE_API_TOKEN=${token || "<an API token>"}
export CLOUDFLARE_ACCOUNT_ID=${accountId}
npx wrangler deploy`;

/** Pools first, then Workers on their own. */
const sorted = (list: Account[]) => [...list].sort((a, b) => Number(!a.homeflare_pool) - Number(!b.homeflare_pool) || a.name.localeCompare(b.name));

/** Every account and its id, each with a copy button. */
export function AccountIdTable({ pools }: { pools?: Pool[] }) {
  const accounts = useLoad(api.accounts);
  if (!accounts.data) return accounts.loading ? <Loader /> : null;
  const workers = (name: string) => pools?.find((p) => p.name === name)?.apps.length;
  return (
    <Table>
      <Table.Header>
        <Table.Row>
          <Table.Head>Account</Table.Head>
          <Table.Head>Account ID</Table.Head>
          <Table.Head>Workers</Table.Head>
        </Table.Row>
      </Table.Header>
      <Table.Body>
        {sorted(accounts.data).map((a) => (
          <Table.Row key={a.id}>
            <Table.Cell>
              <span className="flex items-center gap-2">
                {a.homeflare_worker ? (
                  <Link href={`/workers/${encodeURIComponent(a.name)}`} className="font-medium text-kumo-link hover:underline">
                    {a.name}
                  </Link>
                ) : (
                  <a href={`#${encodeURIComponent(a.name)}`} className="font-medium text-kumo-link hover:underline">
                    {a.name}
                  </a>
                )}
                <Badge variant="secondary">{kind(a)}</Badge>
              </span>
            </Table.Cell>
            <Table.Cell>
              <ClipboardText text={a.id} size="sm" className="font-mono" />
            </Table.Cell>
            <Table.Cell className="text-sm">{a.homeflare_pool ? (workers(a.name) ?? "") : 1}</Table.Cell>
          </Table.Row>
        ))}
      </Table.Body>
    </Table>
  );
}

/** Pick an account; the Wrangler environment for it, ready to copy. */
export function WranglerSetup({ domain, token }: { domain: string; token?: string }) {
  const accounts = useLoad(api.accounts);
  const [picked, setPicked] = useState<string>();
  const list = sorted(accounts.data ?? []);
  const id = picked ?? list[0]?.id;
  const items = Object.fromEntries(list.map((a) => [a.id, pick(a)]));
  return (
    <div className="flex flex-col gap-2">
      {list.length > 1 && <Select label="Deploy into" className="w-64" items={items} value={id} onValueChange={(v) => setPicked(v as string)} />}
      <CodeBlock lang="bash" code={wranglerEnv(domain, id ?? "<account id>", token)} />
      <p className="text-xs text-kumo-subtle">
        A pool's name works as its account ID too, and a new name makes a new pool. A Worker's own account takes only that Worker.
      </p>
    </div>
  );
}
