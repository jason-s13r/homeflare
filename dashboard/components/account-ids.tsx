import { useState } from "react";
import { Badge, ClipboardText, CodeBlock, Loader, Select, Table } from "@cloudflare/kumo";
import { api, type Account, type Pool } from "../api";
import { useLoad } from "../lib";

// Homeflare's accounts are what Cloudflare's API and Wrangler call accounts:
// Homeflare's own is the first, then one per pool. Its id is
// CLOUDFLARE_ACCOUNT_ID: a Worker deployed with a pool's id lands in that
// pool; with Homeflare's, a Worker stays where it runs and a new one starts
// on the default runtime (HOMEFLARE_NEW_APP_RUNTIME).

/** Which account a new Worker deploys into with this id. */
export function accountRole(a: Account, i: number): string {
  return i === 0 ? "Any Worker, where it runs now; a new one on the default runtime" : `Into pool ${a.name}`;
}

export const wranglerEnv = (domain: string, accountId: string, token?: string) =>
  `export CLOUDFLARE_API_BASE_URL=https://api.${domain}/client/v4
export CLOUDFLARE_API_TOKEN=${token || "<an API token>"}
export CLOUDFLARE_ACCOUNT_ID=${accountId}
npx wrangler deploy`;

/** A table of every account and its id, each with a copy button. */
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
          <Table.Head>Deploys</Table.Head>
          <Table.Head>Workers</Table.Head>
        </Table.Row>
      </Table.Header>
      <Table.Body>
        {accounts.data.map((a, i) => (
          <Table.Row key={a.id}>
            <Table.Cell>
              <span className="flex items-center gap-2">
                <span className="font-medium">{a.name}</span>
                <Badge variant={i === 0 ? "primary" : "secondary"}>{i === 0 ? "own account" : "pool"}</Badge>
              </span>
            </Table.Cell>
            <Table.Cell>
              <ClipboardText text={a.id} size="sm" className="font-mono" />
            </Table.Cell>
            <Table.Cell className="text-sm text-kumo-subtle">{accountRole(a, i)}</Table.Cell>
            <Table.Cell className="text-sm">{i === 0 ? "" : (workers(a.name) ?? "")}</Table.Cell>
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
  const list = accounts.data ?? [];
  const id = picked ?? list[0]?.id;
  const items = Object.fromEntries(list.map((a, i) => [a.id, i === 0 ? `${a.name} (default runtime)` : `pool ${a.name}`]));
  return (
    <div className="flex flex-col gap-2">
      {list.length > 1 && (
        <Select label="Deploy into" className="w-64" items={items} value={id} onValueChange={(v) => setPicked(v as string)} />
      )}
      <CodeBlock lang="bash" code={wranglerEnv(domain, id ?? "<account id>", token)} />
    </div>
  );
}
