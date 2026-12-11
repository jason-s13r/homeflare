import { useState, type ElementType, type ReactNode } from "react";
import { Link } from "wouter";
import { CaretDownIcon, CaretRightIcon } from "@phosphor-icons/react";

// A tree of what's what: high level at first, each node opening to its
// details and the things under it. Every diagram in the Dashboard is one.

export type TreeNode = {
  id: string;
  icon?: ElementType;
  title: ReactNode;
  /** Beside the title, subtle: what it is, a count. */
  note?: ReactNode;
  /** At the row's end: a status badge, a value. */
  meta?: ReactNode;
  href?: string;
  /** Shown when the node is open, above its children. */
  details?: [string, ReactNode][];
  children?: TreeNode[];
  /** Open from the start, whatever the depth. */
  open?: boolean;
};

const opens = (n: TreeNode) => !!(n.children?.length || n.details?.length);

function allIds(nodes: TreeNode[], out = new Set<string>()) {
  for (const n of nodes) {
    if (opens(n)) out.add(n.id);
    if (n.children) allIds(n.children, out);
  }
  return out;
}

function startIds(nodes: TreeNode[], depth: number, level = 0, out = new Set<string>()) {
  for (const n of nodes) {
    if (opens(n) && (n.open || level < depth)) out.add(n.id);
    if (n.children) startIds(n.children, depth, level + 1, out);
  }
  return out;
}

/** A tree, open to depth levels, with Expand all and Collapse. */
export function Tree({ nodes, depth = 1, label, actions }: { nodes: TreeNode[]; depth?: number; label: string; actions?: ReactNode }) {
  const [open, setOpen] = useState<Set<string>>(() => startIds(nodes, depth));
  const toggle = (id: string) =>
    setOpen((s) => {
      const n = new Set(s);
      if (!n.delete(id)) n.add(id);
      return n;
    });
  return (
    <div className="flex flex-col gap-2">
      <div className="flex flex-wrap items-center justify-end gap-3 text-xs">
        {actions}
        <button type="button" className="text-kumo-link hover:underline" onClick={() => setOpen(allIds(nodes))}>
          Expand all
        </button>
        <button type="button" className="text-kumo-link hover:underline" onClick={() => setOpen(startIds(nodes, depth))}>
          Collapse
        </button>
      </div>
      <ul role="tree" aria-label={label} className="flex flex-col gap-0.5">
        {nodes.map((n) => (
          <Branch key={n.id} node={n} open={open} toggle={toggle} />
        ))}
      </ul>
    </div>
  );
}

function Branch({ node, open, toggle }: { node: TreeNode; open: Set<string>; toggle: (id: string) => void }) {
  const can = opens(node);
  const isOpen = can && open.has(node.id);
  const Icon = node.icon;
  const title = node.href ? (
    node.href.startsWith("http") ? (
      <a href={node.href} target="_blank" rel="noreferrer" className="truncate text-kumo-link hover:underline">
        {node.title}
      </a>
    ) : (
      <Link href={node.href} className="truncate text-kumo-link hover:underline">
        {node.title}
      </Link>
    )
  ) : (
    <span className="truncate">{node.title}</span>
  );
  return (
    <li role="treeitem" aria-expanded={can ? isOpen : undefined}>
      <div className="flex min-h-8 items-center gap-1.5 rounded-md px-1 text-sm hover:bg-kumo-tint">
        {can ? (
          <button type="button" onClick={() => toggle(node.id)} aria-label={isOpen ? "Collapse" : "Expand"} className="flex size-5 shrink-0 items-center justify-center text-kumo-subtle">
            {isOpen ? <CaretDownIcon /> : <CaretRightIcon />}
          </button>
        ) : (
          <span className="size-5 shrink-0" />
        )}
        {Icon && <Icon className="shrink-0 text-kumo-subtle" />}
        <span className="flex min-w-0 items-baseline gap-2 font-medium" onDoubleClick={() => can && toggle(node.id)}>
          {title}
          {node.note && <span className="truncate text-xs font-normal text-kumo-subtle">{node.note}</span>}
        </span>
        {node.meta && <span className="ml-auto flex shrink-0 items-center gap-2 pl-2 text-xs text-kumo-subtle">{node.meta}</span>}
      </div>
      {isOpen && (
        <div className="ml-3.5 border-l border-kumo-line pl-3">
          {node.details && node.details.length > 0 && (
            <dl className="grid grid-cols-[minmax(6rem,auto)_minmax(0,1fr)] gap-x-3 gap-y-1 py-1.5 pl-6 text-xs">
              {node.details.map(([k, v]) => (
                <div key={k} className="contents">
                  <dt className="text-kumo-subtle">{k}</dt>
                  <dd className="min-w-0 break-words">{v}</dd>
                </div>
              ))}
            </dl>
          )}
          {node.children && node.children.length > 0 && (
            <ul role="group" className="flex flex-col gap-0.5">
              {node.children.map((c) => (
                <Branch key={c.id} node={c} open={open} toggle={toggle} />
              ))}
            </ul>
          )}
        </div>
      )}
    </li>
  );
}
