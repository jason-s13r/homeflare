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
import { api, type Process, type ProcessKind } from "../api";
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

type ContainerInfo = NonNullable<Awaited<ReturnType<typeof api.processInspect>>["container"]>;

// Names every image sets: not worth listing or calling shared.
const baseEnv = new Set(["PATH", "HOME", "HOSTNAME", "TERM", "container", "LANG", "LC_ALL"]);
const mountSource = (m: ContainerInfo["mounts"][number]) => (m.type === "volume" ? `volume ${m.name}` : m.source);

/**
 * A pod (or a set of containers sharing a network) as a diagram of
 * diagrams: the group as a frame, each of its containers a block inside it
 * with what reaches it and what it uses, placed by where it runs (in the
 * pod, beside it, outside it). Only what several members share (storage,
 * environment names) and the group's own networks and files sit outside the
 * frame.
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

  // Storage and environment names used by more than one member.
  const mountUses = new Map<string, { type: string; uses: { member: string; dest: string; rw: boolean }[] }>();
  const envUses = new Map<string, string[]>();
  for (const c of byName.values()) {
    for (const m of c.mounts) {
      const e = mountUses.get(mountSource(m)) ?? { type: m.type, uses: [] };
      e.uses.push({ member: c.name, dest: m.destination, rw: m.rw });
      mountUses.set(mountSource(m), e);
    }
    for (const n of new Set(c.env)) if (!baseEnv.has(n)) envUses.set(n, [...(envUses.get(n) ?? []), c.name]);
  }
  const sharedMounts = [...mountUses].filter(([, e]) => e.uses.length > 1).sort((a, b) => b[1].uses.length - a[1].uses.length || a[0].localeCompare(b[0]));
  const sharedEnv = [...envUses].filter(([, ms]) => ms.length > 1).sort((a, b) => b[1].length - a[1].length || a[0].localeCompare(b[0]));
  const isSharedMount = (m: ContainerInfo["mounts"][number]) => (mountUses.get(mountSource(m))?.uses.length ?? 0) > 1;
  const isSharedEnv = (n: string) => (envUses.get(n)?.length ?? 0) > 1;

  const up = group.members.filter(isUp).length;
  // Members by where they run: the pod first, then each kind of attachment.
  const where = (m: Process) => {
    const a = group.attached.get(m.key) ?? "";
    return a.startsWith("Worker ") ? "Worker runtimes" : a;
  };
  const sections = new Map<string, Process[]>();
  for (const m of group.members) sections.set(where(m), [...(sections.get(where(m)) ?? []), m]);
  const order = [...sections.keys()].sort((a, b) => (a === "" ? -1 : b === "" ? 1 : a.localeCompare(b)));
  const heading = (k: string) =>
    k === "" ? (group.pod ? `In pod ${group.pod}` : group.kind === "network" ? `On network ${group.name}` : "Members") : k[0].toUpperCase() + k.slice(1);

  if (!info.data || !svcs.data) return <div className="h-64 animate-pulse rounded-lg bg-kumo-tint/40" />;
  const quadlets = group.quadlets.filter((q) => !q.name.includes("@.") && !q.name.startsWith("homeflare-rt-")).sort((a, b) => a.name.localeCompare(b.name));
  const networks = shownNetworks(group.networks);

  return (
    <Canvas label={`${group.kind} ${group.name}: its containers, what reaches each, and what they share`}>
      <div className="grid grid-cols-[auto_2.5rem_20rem] items-start">
        <div data-focus className="rounded-xl bg-kumo-tint/30 p-3 ring ring-kumo-line">
          <div className="mb-3 flex items-center gap-2 px-1 font-medium">
            <GroupIcon g={group} className="shrink-0" />
            <span className="truncate">{group.name}</span>
            <span className="ml-auto flex shrink-0 items-center gap-1.5 text-xs font-normal text-kumo-subtle">
              <span className={`size-2 rounded-full ${up === group.members.length ? "bg-kumo-success" : up ? "bg-kumo-warning" : "bg-kumo-danger"}`} />
              {up} of {group.members.length} up
            </span>
          </div>
          <div className="flex flex-col gap-4">
            {order.map((k) => (
              <div key={k}>
                <div className="mb-2 px-1 text-xs font-medium uppercase tracking-wide text-kumo-subtle">{heading(k)}</div>
                <div className="grid grid-cols-[repeat(2,20rem)] items-start gap-3">
                  {sections.get(k)!.map((m) => (
                    <MemberNode
                      key={m.key}
                      m={m}
                      c={byName.get(m.name)}
                      hosts={(svcs.data?.services ?? []).filter((s) => m.services.includes(s.name))}
                      sharedMount={isSharedMount}
                      sharedEnv={isSharedEnv}
                    />
                  ))}
                </div>
              </div>
            ))}
          </div>
        </div>
        <Arrow />
        <div className="flex flex-col gap-3">
          <Node title="Shared storage" count={sharedMounts.length}>
            {sharedMounts.map(([src, e]) => (
              <div key={src} className="px-3 py-2 text-sm">
                <div className="flex items-center gap-2">
                  {e.type === "volume" ? <HardDriveIcon className="shrink-0 text-kumo-subtle" /> : <FolderIcon className="shrink-0 text-kumo-subtle" />}
                  <span className="min-w-0 truncate font-mono text-xs" title={src}>
                    {src}
                  </span>
                </div>
                {e.uses.map((u) => (
                  <div key={u.member + u.dest} className="truncate pl-6 font-mono text-xs text-kumo-subtle" title={`${u.member}: ${u.dest}`}>
                    → {u.member}
                    {u.rw ? "" : " (ro)"}
                  </div>
                ))}
              </div>
            ))}
          </Node>
          <Node title="Shared environment" count={sharedEnv.length}>
            {sharedEnv.map(([n, ms]) => (
              <Item key={n} icon={TextTIcon} label={`${ms.length} containers`}>
                <span className="truncate font-mono text-xs" title={ms.join(", ")}>
                  {n}
                </span>
              </Item>
            ))}
          </Node>
          <Node title="Networks" count={networks.length}>
            {networks.map((n) => (
              <Item key={n} icon={NetworkIcon}>
                <span className="truncate">{n}</span>
              </Item>
            ))}
          </Node>
          {quadlets.length > 0 && (
            <Node title="Quadlet files" count={quadlets.length}>
              {quadlets.map((q) => (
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

// MemberNode is one container (or unit) of a group: its own small diagram
// of what reaches it and what it uses. Shared storage and environment are
// tagged; the frame's side lists who else uses them.
function MemberNode(props: {
  m: Process;
  c?: ContainerInfo;
  hosts: { name: string; exposure?: string }[];
  sharedMount: (m: ContainerInfo["mounts"][number]) => boolean;
  sharedEnv: (n: string) => boolean;
}) {
  const { m, c, hosts } = props;
  const env = (c?.env ?? []).filter((n) => !baseEnv.has(n));
  const own = env.filter((n) => !props.sharedEnv(n));
  const shared = env.length - own.length;
  const label = (t: string, n?: number) => (
    <div className="mt-2 flex items-center gap-1.5 text-[11px] font-medium uppercase tracking-wide text-kumo-subtle">
      {t}
      {n !== undefined && <span className="tabular-nums">{n}</span>}
    </div>
  );
  return (
    <div className={`overflow-hidden rounded-lg bg-kumo-base shadow-xs ring ring-kumo-line ${isUp(m) ? "" : "opacity-70"}`}>
      <Link href={processPath(m.kind, m.name)} className="flex h-10 items-center gap-2 border-b border-kumo-line px-3 hover:bg-kumo-tint/50">
        <span className={`size-2 shrink-0 rounded-full ${isUp(m) ? "bg-kumo-success" : "bg-kumo-danger"}`} />
        {m.kind === "unit" ? <GearSixIcon className="shrink-0 text-kumo-subtle" /> : <ShippingContainerIcon className="shrink-0 text-kumo-subtle" />}
        <span className="truncate text-sm font-medium text-kumo-link">{m.name}</span>
        <span className="ml-auto shrink-0 text-xs text-kumo-subtle">{c?.state ?? m.state}</span>
      </Link>
      <div className="px-3 pb-2.5 pt-1.5 text-sm">
        <div className="truncate font-mono text-xs text-kumo-subtle" title={m.image ?? m.description}>
          {m.worker ? (
            <Link href={`/workers/${encodeURIComponent(m.worker)}`} className="text-kumo-link hover:underline">
              Worker {m.worker}'s runtime
            </Link>
          ) : (
            (m.image ?? m.description)
          )}
        </div>
        {c?.unit && <div className="truncate font-mono text-xs text-kumo-subtle">{c.unit}</div>}

        {(hosts.length > 0 || (c?.ports.length ?? 0) > 0) && (
          <>
            {label("Reached by")}
            {hosts.map((s) => (
              <div key={s.name} className="flex items-center gap-1.5 py-0.5">
                {s.exposure === "public" ? <GlobeHemisphereWestIcon className="shrink-0 text-kumo-subtle" /> : <HouseIcon className="shrink-0 text-kumo-subtle" />}
                <Link href={`/services/${encodeURIComponent(s.name)}`} className="truncate text-xs text-kumo-link hover:underline">
                  {s.name}
                </Link>
              </div>
            ))}
            {c?.ports.map((p) => (
              <div key={p.host_port + p.container_port} className="flex items-center gap-1.5 py-0.5 font-mono text-xs">
                <PlugIcon className="shrink-0 text-kumo-subtle" />
                <span className="truncate">
                  {p.host_ip && p.host_ip !== "0.0.0.0" ? p.host_ip : ""}:{p.host_port} → {p.container_port}
                </span>
              </div>
            ))}
          </>
        )}

        {c && c.mounts.length > 0 && (
          <>
            {label("Storage", c.mounts.length)}
            {c.mounts.map((mt) => (
              <div key={mt.destination} className="py-0.5" title={`${mountSource(mt)} → ${mt.destination}`}>
                <div className="flex items-center gap-1.5">
                  {mt.type === "volume" ? <HardDriveIcon className="shrink-0 text-kumo-subtle" /> : <FolderIcon className="shrink-0 text-kumo-subtle" />}
                  <code className="min-w-0 truncate font-mono text-xs">{mt.destination}</code>
                  {!mt.rw && <span className="shrink-0 text-[11px] text-kumo-subtle">ro</span>}
                  {props.sharedMount(mt) && <span className="ml-auto shrink-0 rounded bg-(--hf-accent)/15 px-1.5 text-[11px] text-(--hf-accent)">shared</span>}
                </div>
                <div className="truncate pl-5 font-mono text-[11px] text-kumo-subtle">← {mountSource(mt)}</div>
              </div>
            ))}
          </>
        )}

        {env.length > 0 && (
          <>
            {label("Environment", env.length)}
            <div className="mt-1 flex flex-wrap gap-1">
              {own.map((n) => (
                <code key={n} className="rounded bg-kumo-tint px-1.5 py-0.5 font-mono text-[11px]">
                  {n}
                </code>
              ))}
              {shared > 0 && (
                <span className="rounded bg-(--hf-accent)/15 px-1.5 py-0.5 text-[11px] text-(--hf-accent)" title={env.filter(props.sharedEnv).join(", ")}>
                  +{shared} shared
                </span>
              )}
            </div>
          </>
        )}
        {c && c.networks.length > 0 && (
          <div className="mt-2 flex flex-wrap gap-x-3 gap-y-0.5 text-xs text-kumo-subtle">
            {c.networks.map((n) => (
              <span key={n.name} className="flex items-center gap-1">
                <NetworkIcon className="shrink-0" />
                {n.name}
                {n.ip && <span className="font-mono">{n.ip}</span>}
              </span>
            ))}
          </div>
        )}
      </div>
    </div>
  );
}

// quadletStatus shortens Podman's unit status: "active/running" → running.
function quadletStatus(s: string) {
  if (s === "Not loaded") return "not loaded";
  const [active, sub] = s.split("/");
  return sub && sub !== "dead" ? sub : active;
}
