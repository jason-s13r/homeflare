import type { ReactNode } from "react";
import { Link } from "wouter";
import { Banner } from "@cloudflare/kumo";
import {
  ArrowSquareOutIcon,
  CubeIcon,
  FileCodeIcon,
  FolderIcon,
  GearSixIcon,
  GlobeHemisphereWestIcon,
  HardDriveIcon,
  HouseIcon,
  NetworkIcon,
  PlugIcon,
  ShippingContainerIcon,
  StackIcon,
  TextTIcon,
} from "@phosphor-icons/react";
import { api, type ProcessKind } from "../api";
import { ago, useLoad } from "../lib";
import { Canvas } from "./canvas";
import { GroupIcon } from "./group-icon";
import { Arrow, Down, HEADER_Y, Item, Node } from "./worker-diagram";
import { isUp, shownNetworks, type ProcessGroup } from "./process-groups";

const processPath = (kind: string, name: string, tab = "") =>
  `/processes/${kind}/${encodeURIComponent(name)}${tab ? `?tab=${tab}` : ""}`;

/**
 * A container or service unit at a glance, drawn like a Worker's Overview:
 * what reaches it (Homeflare hostnames, published ports) on the left, the
 * container in the middle with the systemd unit and pod it runs in below,
 * what it uses (mounts, environment, networks) on the right.
 */
export function ProcessDiagram({ kind, name }: { kind: ProcessKind; name: string }) {
  const info = useLoad(() => api.processInspect(kind, name), [kind, name]);
  const list = useLoad(api.processes);
  const svcs = useLoad(api.services);
  if (info.error) return <Banner variant="error">{info.error.message}</Banner>;
  const d = info.data;
  const c = d?.container;
  const u = d?.unit;
  const me = list.data?.processes.find((p) => p.kind === kind && p.name === name);
  // Services routed here: by this process, or by its container or unit.
  const routed = (svcs.data?.services ?? []).filter((s) =>
    list.data?.processes.some(
      (p) => p.services.includes(s.name) && (p.name === name || p.name === c?.name || p.name === u?.unit),
    ) || me?.services.includes(s.name),
  );
  const state = (s: string) => (s === "running" || s === "active" ? "bg-kumo-success" : s === "exited" || s === "inactive" || s === "failed" ? "bg-kumo-danger" : "bg-kumo-warning");

  const inputs: { key: string; node: ReactNode }[] = [
    {
      key: "hosts",
      node: (
        <Node title="Hostnames" count={routed.length} href="/services">
          {routed.map((s) => (
            <Item key={s.name} icon={s.exposure === "public" ? GlobeHemisphereWestIcon : HouseIcon} label={s.exposure === "public" ? "Public" : "Internal"}>
              <Link href={`/services/${encodeURIComponent(s.name)}`} className="truncate text-kumo-link hover:underline">
                {s.name}
              </Link>
            </Item>
          ))}
        </Node>
      ),
    },
    ...(c
      ? [
          {
            key: "ports",
            node: (
              <Node title="Published ports" count={c.ports.length}>
                {c.ports.map((p) => (
                  <Item key={p.container_port + p.host_port} icon={PlugIcon} label={p.container_port}>
                    <span className="truncate font-mono">
                      {p.host_ip && p.host_ip !== "0.0.0.0" ? `${p.host_ip}:` : ":"}
                      {p.host_port}
                    </span>
                  </Item>
                ))}
              </Node>
            ),
          },
        ]
      : []),
  ];

  const row = (label: string, value: ReactNode) => (
    <div className="flex items-center justify-between gap-3 py-1 text-sm">
      <span className="shrink-0 text-kumo-subtle">{label}</span>
      <span className="min-w-0 truncate text-right">{value}</span>
    </div>
  );
  const card = (icon: ReactNode, title: string, status: string | undefined, body: ReactNode, focus?: boolean) => (
    <div data-focus={focus || undefined} className="overflow-hidden rounded-lg bg-kumo-base shadow-sm ring ring-kumo-line">
      <div className="flex h-11 items-center gap-2 border-b border-kumo-line px-3 font-medium">
        {icon}
        <span className="truncate">{title}</span>
        {status && (
          <span className="ml-auto flex shrink-0 items-center gap-1.5 text-xs font-normal text-kumo-subtle">
            <span className={`size-2 rounded-full ${state(status)}`} />
            {status}
          </span>
        )}
      </div>
      <div className="px-3 py-2">{body}</div>
    </div>
  );
  const obs = (k: string, n: string) => (
    <span className="flex gap-2">
      <Link href={processPath(k, n, "output")} className="text-kumo-link hover:underline">Output</Link>
      <Link href={processPath(k, n, "resources")} className="text-kumo-link hover:underline">Resources</Link>
    </span>
  );

  const middle: ReactNode[] = [];
  if (c)
    middle.push(
      card(
        <ShippingContainerIcon className="shrink-0" />,
        c.name,
        c.health ? `${c.state} · ${c.health}` : c.state,
        <>
          {row("Image", <span className="font-mono text-xs">{c.image}</span>)}
          {c.command?.length ? row("Command", <span className="font-mono text-xs" title={c.command.join(" ")}>{c.command.join(" ")}</span>) : null}
          {c.started_at && row("Started", ago(c.started_at))}
          {row("Restarts", `${c.restarts}${c.restart_policy && c.restart_policy !== "no" ? ` · ${c.restart_policy}` : ""}`)}
          {row("Observability", obs("container", c.name))}
        </>,
        true,
      ),
    );
  if (u)
    middle.push(
      card(
        <GearSixIcon className="shrink-0" />,
        u.unit,
        u.sub_state || u.active_state,
        <>
          {u.description && row("Description", u.description)}
          {u.since ? row("Since", ago(new Date(u.since).toISOString())) : null}
          {row("Restart", `${u.restart ?? "no"} · ${u.restarts} so far`)}
          {d?.quadlet
            ? row("Quadlet", <span className="font-mono text-xs" title={d.quadlet.path}>{d.quadlet.path.split("/").slice(-2).join("/")}</span>)
            : u.fragment && row("Unit file", <span className="font-mono text-xs" title={u.fragment}>{u.fragment.split("/").pop()}</span>)}
          {!c && row("Observability", obs("unit", u.unit))}
        </>,
        !c,
      ),
    );
  if (c?.pod)
    middle.push(
      card(
        <CubeIcon className="shrink-0" />,
        `pod ${c.pod.name}`,
        undefined,
        <div className="-mx-3 divide-y divide-kumo-line">
          {c.pod.containers.map((n) => {
            const p = list.data?.processes.find((x) => x.kind === "container" && x.name === n);
            return (
              <div key={n} className="flex items-center gap-2 px-3 py-1.5 text-sm">
                <span className={`size-2 shrink-0 rounded-full ${state(p?.state ?? "")}`} />
                {n === c.name ? (
                  <span className="truncate font-medium">{n}</span>
                ) : (
                  <Link href={processPath("container", n)} className="truncate text-kumo-link hover:underline">
                    {n}
                  </Link>
                )}
                {n.endsWith("-infra") && <span className="ml-auto text-xs text-kumo-subtle">holds the network</span>}
              </div>
            );
          })}
        </div>,
      ),
    );

  const outputs: ReactNode[] = c
    ? [
        <Node key="mounts" title="Mounts" count={c.mounts.length}>
          {c.mounts.map((m) => (
            <div key={m.destination} className="px-3 py-2 text-sm">
              <div className="flex items-center gap-2">
                {m.type === "volume" ? <HardDriveIcon className="shrink-0 text-kumo-subtle" /> : <FolderIcon className="shrink-0 text-kumo-subtle" />}
                <code className="min-w-0 truncate font-mono">{m.destination}</code>
                <span className="ml-auto shrink-0 text-xs text-kumo-subtle">{m.rw ? "read-write" : "read-only"}</span>
              </div>
              <div className="truncate pl-6 font-mono text-xs text-kumo-subtle" title={m.source}>
                ← {m.type === "volume" ? `volume ${m.name}` : m.source}
              </div>
            </div>
          ))}
        </Node>,
        <Node key="env" title="Environment" count={c.env.length}>
          <div className="px-3 py-2">
            <div className="mb-1 text-xs text-kumo-subtle">Names only; values stay on the machine.</div>
            <div className="flex flex-wrap gap-1">
              {c.env.map((e) => (
                <code key={e} className="rounded bg-kumo-tint px-1.5 py-0.5 font-mono text-xs">
                  {e}
                </code>
              ))}
            </div>
          </div>
        </Node>,
        <Node key="net" title="Networks" count={c.networks.length}>
          {c.networks.map((n) => (
            <Item key={n.name} icon={NetworkIcon} label={n.ip}>
              <span className="truncate">{n.name}</span>
            </Item>
          ))}
        </Node>,
        ...(c.labels && Object.keys(c.labels).length
          ? [
              <Node key="labels" title="Labels" count={Object.keys(c.labels).length}>
                {Object.entries(c.labels).map(([k, v]) => (
                  <Item key={k} icon={TextTIcon}>
                    <span className="min-w-0 truncate font-mono text-xs" title={`${k}=${v}`}>
                      {k}={v}
                    </span>
                  </Item>
                ))}
              </Node>,
            ]
          : []),
      ]
    : u
      ? [
          <Node key="exec" title="Runs" count={u.exec_start?.length ?? 0}>
            {(u.exec_start ?? []).map((e) => (
              <div key={e} className="break-all px-3 py-2 font-mono text-xs">
                {e}
              </div>
            ))}
          </Node>,
          <Node key="deps" title="Depends on" count={(u.requires?.length ?? 0) + (u.after?.length ?? 0)}>
            {[...(u.requires ?? []), ...(u.after ?? []).filter((x) => !u.requires?.includes(x))].map((x) => (
              <Item key={x} icon={StackIcon} label={u.requires?.includes(x) ? "requires" : "after"}>
                <span className="truncate font-mono text-xs">{x}</span>
              </Item>
            ))}
          </Node>,
        ]
      : [];

  if (!d) return <div className="h-64 animate-pulse rounded-lg bg-kumo-tint/40" />;
  return (
    <>
      <Canvas label={`${name}: what reaches it, what runs it, and what it uses`}>
        <div className="grid grid-cols-[17rem_2.5rem_20rem_2.5rem_19rem] items-start">
          <div className="flex flex-col gap-3">
            {inputs.map((n, i) => (
              <div key={n.key} className="relative">
                {n.node}
                <span aria-hidden className={`absolute left-full w-5 border-t border-kumo-line ${HEADER_Y}`} />
                {i < inputs.length - 1 && (
                  <span aria-hidden className={`absolute left-[calc(100%+1.25rem)] h-[calc(100%+0.75rem)] border-l border-kumo-line ${HEADER_Y}`} />
                )}
              </div>
            ))}
          </div>
          <Arrow />
          <div className="flex flex-col">
            {middle.map((m, i) => (
              <div key={i}>
                {i > 0 && <Down dashed={i > 1} />}
                {m}
              </div>
            ))}
          </div>
          {outputs.length > 0 ? <Arrow /> : <div />}
          <div className="flex flex-col gap-3">{outputs}</div>
        </div>
      </Canvas>
      {d.quadlet?.text && (
        <details className="mt-4 overflow-hidden rounded-lg bg-kumo-base ring ring-kumo-line">
          <summary className="flex cursor-pointer items-center gap-2 px-4 py-2.5 text-sm font-medium">
            <FileCodeIcon /> Quadlet file <span className="font-mono text-xs font-normal text-kumo-subtle">{d.quadlet.path}</span>
          </summary>
          <pre className="overflow-auto border-t border-kumo-line p-4 font-mono text-xs">{d.quadlet.text}</pre>
        </details>
      )}
      {d.errors && (
        <Banner variant="default" className="mt-4">
          {Object.entries(d.errors).map(([k, v]) => `${k}: ${v}`).join(" · ")}
        </Banner>
      )}
      {c?.unit && kind === "container" && !u && (
        <p className="mt-2 text-sm text-kumo-subtle">
          Run by <Link href={processPath("unit", c.unit)} className="text-kumo-link hover:underline">{c.unit}<ArrowSquareOutIcon className="inline" /></Link>
        </p>
      )}
    </>
  );
}

/**
 * A pod (or a set of containers sharing a network) at a glance, like a
 * Worker: what reaches any of it on the left, the group and each of its
 * containers down the middle, and the storage, environment and networks they
 * use on the right. Storage mounted by several members is marked shared.
 */
export function GroupDiagram({ group }: { group: ProcessGroup }) {
  const containers = group.members.filter((m) => m.kind === "container");
  const key = containers.map((c) => c.name).join(",");
  const info = useLoad(
    () => Promise.all(containers.map((c) => api.processInspect("container", c.name).then((d) => d.container).catch(() => undefined))),
    [key],
  );
  const svcs = useLoad(api.services);
  const byName = new Map((info.data ?? []).filter(Boolean).map((c) => [c!.name, c!]));
  const routed = (svcs.data?.services ?? []).flatMap((s) => {
    const m = group.members.find((p) => p.services.includes(s.name));
    return m ? [{ s, m }] : [];
  });
  const ports = new Map<string, { host: string; to: string; member: string }>();
  for (const c of byName.values())
    for (const p of c.ports) {
      const host = `${p.host_ip && p.host_ip !== "0.0.0.0" ? p.host_ip : ""}:${p.host_port}`;
      if (!ports.has(host)) ports.set(host, { host, to: p.container_port, member: c.pod ? `pod ${c.pod.name}` : c.name });
    }
  const mounts = new Map<string, { label: string; type: string; uses: { member: string; dest: string; rw: boolean }[] }>();
  for (const c of byName.values())
    for (const m of c.mounts) {
      const src = m.type === "volume" ? `volume ${m.name}` : m.source;
      const e = mounts.get(src) ?? { label: src, type: m.type, uses: [] };
      e.uses.push({ member: c.name, dest: m.destination, rw: m.rw });
      mounts.set(src, e);
    }
  const mountList = [...mounts.values()].sort((a, b) => b.uses.length - a.uses.length || a.label.localeCompare(b.label));
  const up = group.members.filter(isUp).length;
  // Boxes open by what they hold when first drawn: wait for it.
  if (!info.data || !svcs.data) return <div className="h-64 animate-pulse rounded-lg bg-kumo-tint/40" />;

  const inputs: { key: string; node: ReactNode }[] = [
    {
      key: "hosts",
      node: (
        <Node title="Hostnames" count={routed.length} href="/services">
          {routed.map(({ s, m }) => (
            <Item key={s.name} icon={s.exposure === "public" ? GlobeHemisphereWestIcon : HouseIcon} label={m.name}>
              <Link href={`/services/${encodeURIComponent(s.name)}`} className="truncate text-kumo-link hover:underline">
                {s.name}
              </Link>
            </Item>
          ))}
        </Node>
      ),
    },
    {
      key: "ports",
      node: (
        <Node title="Published ports" count={ports.size}>
          {[...ports.values()].map((p) => (
            <Item key={p.host} icon={PlugIcon} label={p.to}>
              <span className="truncate font-mono">{p.host}</span>
            </Item>
          ))}
        </Node>
      ),
    },
  ];

  return (
    <Canvas label={`${group.kind} ${group.name}: what reaches it, its containers, and what they use`}>
      <div className="grid grid-cols-[17rem_2.5rem_20rem_2.5rem_20rem] items-start">
        <div className="flex flex-col gap-3">
          {inputs.map((n, i) => (
            <div key={n.key} className="relative">
              {n.node}
              <span aria-hidden className={`absolute left-full w-5 border-t border-kumo-line ${HEADER_Y}`} />
              {i < inputs.length - 1 && (
                <span aria-hidden className={`absolute left-[calc(100%+1.25rem)] h-[calc(100%+0.75rem)] border-l border-kumo-line ${HEADER_Y}`} />
              )}
            </div>
          ))}
        </div>
        <Arrow />
        <div className="flex flex-col">
          <div data-focus className="overflow-hidden rounded-lg bg-kumo-base shadow-sm ring ring-kumo-line">
            <div className="flex h-11 items-center gap-2 border-b border-kumo-line px-3 font-medium">
              <GroupIcon g={group} className="shrink-0" />
              <span className="truncate">{group.name}</span>
              <span className="ml-auto flex shrink-0 items-center gap-1.5 text-xs font-normal text-kumo-subtle">
                <span className={`size-2 rounded-full ${up === group.members.length ? "bg-kumo-success" : up ? "bg-kumo-warning" : "bg-kumo-danger"}`} />
                {up} of {group.members.length} up
              </span>
            </div>
            <div className="divide-y divide-kumo-line">
              {group.members.map((m) => {
                const c = byName.get(m.name);
                return (
                  <Link key={m.key} href={`/processes/${m.kind}/${encodeURIComponent(m.name)}`} className="block px-3 py-2 hover:bg-kumo-tint/50">
                    <div className="flex items-center gap-2 text-sm">
                      <span className={`size-2 shrink-0 rounded-full ${isUp(m) ? "bg-kumo-success" : "bg-kumo-danger"}`} />
                      <span className="truncate font-medium text-kumo-link">{m.name}</span>
                      {group.attached.has(m.key) && <span className="ml-auto shrink-0 text-xs text-kumo-subtle">{group.attached.get(m.key)}</span>}
                      {!group.attached.has(m.key) && m.name.endsWith("-infra") && <span className="ml-auto shrink-0 text-xs text-kumo-subtle">holds the network</span>}
                    </div>
                    <div className="truncate pl-4 font-mono text-xs text-kumo-subtle">
                      {m.worker ? `Worker ${m.worker}'s runtime` : (m.image ?? m.description)}
                      {c?.unit ? ` · ${c.unit}` : ""}
                      {c && c.mounts.length ? ` · ${c.mounts.length} mount${c.mounts.length > 1 ? "s" : ""}` : ""}
                    </div>
                  </Link>
                );
              })}
            </div>
          </div>
        </div>
        <Arrow />
        <div className="flex flex-col gap-3">
          <Node title="Storage" count={mountList.length}>
            {mountList.map((m) => (
              <div key={m.label} className="px-3 py-2 text-sm">
                <div className="flex items-center gap-2">
                  {m.type === "volume" ? <HardDriveIcon className="shrink-0 text-kumo-subtle" /> : <FolderIcon className="shrink-0 text-kumo-subtle" />}
                  <span className="min-w-0 truncate font-mono text-xs" title={m.label}>
                    {m.label}
                  </span>
                  {m.uses.length > 1 && <span className="ml-auto shrink-0 rounded bg-(--hf-accent)/15 px-1.5 text-xs text-(--hf-accent)">shared</span>}
                </div>
                {m.uses.map((u) => (
                  <div key={u.member + u.dest} className="truncate pl-6 font-mono text-xs text-kumo-subtle" title={`${u.member}: ${u.dest}`}>
                    → {u.member}:{u.dest}
                    {u.rw ? "" : " (ro)"}
                  </div>
                ))}
              </div>
            ))}
          </Node>
          <Node title="Environment" count={[...byName.values()].reduce((n, c) => n + c.env.length, 0)}>
            {[...byName.values()]
              .filter((c) => c.env.length)
              .map((c) => (
                <Item key={c.name} icon={TextTIcon} label={`${c.env.length} names`}>
                  <span className="truncate font-mono text-xs" title={c.env.join(", ")}>
                    {c.name}
                  </span>
                </Item>
              ))}
          </Node>
          <Node title="Networks" count={shownNetworks(group.networks).length}>
            {shownNetworks(group.networks).map((n) => (
              <Item key={n} icon={NetworkIcon}>
                <span className="truncate">{n}</span>
              </Item>
            ))}
          </Node>
          {group.quadlets.length > 0 && (
            <Node title="Quadlet files" count={group.quadlets.length}>
              {[...group.quadlets]
                .filter((q) => !q.name.includes("@.") && !q.name.startsWith("homeflare-rt-"))
                .sort((a, b) => a.name.localeCompare(b.name))
                .map((q) => (
                  <Item key={q.name} icon={FileCodeIcon} label={quadletStatus(q.status)}>
                    <span className="truncate font-mono text-xs" title={q.path}>
                      {q.name}
                    </span>
                  </Item>
                ))}
            </Node>
          )}
        </div>
      </div>
    </Canvas>
  );
}

// quadletStatus shortens Podman's unit status: "active/running" → running.
function quadletStatus(s: string) {
  if (s === "Not loaded") return "not loaded";
  const [active, sub] = s.split("/");
  return sub && sub !== "dead" ? sub : active;
}
