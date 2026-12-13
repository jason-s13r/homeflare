import { Checkbox, Loader } from "@cloudflare/kumo";
import { api, type PermissionGroup } from "../api";
import { useLoad } from "../lib";

/** Where a token applies: everything, or chosen pools (accounts) and Workers. */
export type TokenScope = { all: boolean; accounts: string[]; workers: string[] };

export const everywhere: TokenScope = { all: true, accounts: [], workers: [] };

/** A token policy's resources for a scope, in Cloudflare's form. */
export function scopeResources(s: TokenScope): Record<string, string> {
  if (s.all) return { "com.cloudflare.api.account.*": "*" };
  return Object.fromEntries([
    ...s.accounts.map((id) => [`com.cloudflare.api.account.${id}`, "*"]),
    ...s.workers.map((w) => [`com.homeflare.worker.${w}`, "*"]),
  ]);
}

export const scopeEmpty = (s: TokenScope) => !s.all && s.accounts.length === 0 && s.workers.length === 0;

/** Pools (with their Workers) and Workers outside pools, to limit a token to. */
export function ScopePicker({ value, onChange }: { value: TokenScope; onChange: (s: TokenScope) => void }) {
  const pools = useLoad(api.pools);
  const toggle = (list: string[], v: string, on: boolean) => (on ? [...list, v] : list.filter((x) => x !== v));
  return (
    <fieldset className="flex flex-col gap-2">
      <legend className="mb-1 text-sm font-medium">Pools and Workers</legend>
      <Checkbox
        label="All of them, and Homeflare-wide settings"
        checked={value.all}
        onCheckedChange={(on) => onChange({ ...value, all: !!on })}
      />
      {!value.all &&
        (pools.data ? (
          <div className="ml-6 flex flex-col gap-2">
            {pools.data.map((p) =>
              p.worker ? (
                <Checkbox
                  key={p.id}
                  label={`Worker ${p.name}`}
                  checked={value.accounts.includes(p.id)}
                  onCheckedChange={(on) => onChange({ ...value, accounts: toggle(value.accounts, p.id, !!on) })}
                />
              ) : (
                <div key={p.id} className="flex flex-col gap-2">
                  <Checkbox
                    label={`Pool ${p.name}: its Workers and storage`}
                    checked={value.accounts.includes(p.id)}
                    onCheckedChange={(on) => onChange({ ...value, accounts: toggle(value.accounts, p.id, !!on) })}
                  />
                  {!value.accounts.includes(p.id) &&
                    p.apps.map((a) => (
                      <Checkbox
                        key={a}
                        className="ml-6"
                        label={`Worker ${a}`}
                        checked={value.workers.includes(a)}
                        onCheckedChange={(on) => onChange({ ...value, workers: toggle(value.workers, a, !!on) })}
                      />
                    ))}
                </div>
              ),
            )}
            <p className="text-xs text-kumo-subtle">
              A limited token reaches only these: Homeflare-wide pages such as DNS, AI, pools and settings need "All". A Worker on its own excludes its pool's
              storage.
            </p>
          </div>
        ) : (
          <Loader />
        ))}
    </fieldset>
  );
}

/** Permission groups under headings, as one selection. */
const sections: [string, (n: string) => boolean][] = [
  ["Workers", (n) => n.startsWith("Workers ") && !/R2|KV|AI/.test(n)],
  ["Storage", (n) => /^(D1|Workers R2|Workers KV|Queues)/.test(n)],
  ["Homeflare", (n) => /^(Workers AI|Homeflare|DNS|Account Analytics)/.test(n)],
  ["Account", () => true],
];

export function GroupPicker({ groups, value, onChange }: { groups: PermissionGroup[]; value: string[]; onChange: (v: string[]) => void }) {
  const placed = new Set<string>();
  return (
    <div className="flex flex-col gap-3">
      <div className="text-sm font-medium">Permissions</div>
      {sections.map(([title, match]) => {
        const items = groups.filter((g) => !placed.has(g.id) && match(g.name));
        items.forEach((g) => placed.add(g.id));
        if (items.length === 0) return null;
        return (
          <Checkbox.Group
            key={title}
            legend={title}
            value={value.filter((v) => items.some((g) => g.id === v))}
            onValueChange={(v) => onChange([...value.filter((x) => !items.some((g) => g.id === x)), ...(v as string[])])}
          >
            <div className="grid gap-x-4 gap-y-1 sm:grid-cols-2">
              {items.map((g) => (
                <Checkbox.Item key={g.id} value={g.id} label={g.name} />
              ))}
            </div>
          </Checkbox.Group>
        );
      })}
    </div>
  );
}
