import { useState, type ElementType, type ReactNode } from "react";
import { Link } from "wouter";
import { CaretDownIcon, CaretRightIcon } from "@phosphor-icons/react";
import { Canvas } from "./canvas";

// A tree drawn as a graph on a canvas: boxes joined by lines, growing to
// the right. High level at first; opening a box shows its details and the
// things under it. Things with nothing under them are lines in their
// parent's box (a Worker's env names, say); the rest are boxes of their own.

export type TreeNode = {
  id: string;
  icon?: ElementType;
  title: ReactNode;
  /** Under the title, subtle: what it is, a count. */
  note?: ReactNode;
  /** At the header's end: a status, a value. */
  meta?: ReactNode;
  href?: string;
  /** Shown when the box is open. */
  details?: [string, ReactNode][];
  children?: TreeNode[];
  /** Open from the start, whatever the depth. */
  open?: boolean;
};

const isLeaf = (n: TreeNode) => !n.children?.length;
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

/** A tree on a canvas, open to depth levels, with Expand all and Collapse. */
export function Tree({ nodes, depth = 1, label }: { nodes: TreeNode[]; depth?: number; label: string }) {
  const [open, setOpen] = useState<Set<string>>(() => startIds(nodes, depth));
  const toggle = (id: string) =>
    setOpen((s) => {
      const n = new Set(s);
      if (!n.delete(id)) n.add(id);
      return n;
    });
  return (
    <Canvas
      label={label}
      actions={
        <>
          <button type="button" className="rounded-md px-2 py-1 text-sm text-kumo-link hover:bg-kumo-tint/50" onClick={() => setOpen(allIds(nodes))}>
            Expand all
          </button>
          <button type="button" className="rounded-md px-2 py-1 text-sm text-kumo-link hover:bg-kumo-tint/50" onClick={() => setOpen(startIds(nodes, depth))}>
            Collapse
          </button>
        </>
      }
    >
      <div className="flex flex-col gap-6 pr-6 pb-10">
        {nodes.map((n) => (
          <Branch key={n.id} node={n} open={open} toggle={toggle} />
        ))}
      </div>
    </Canvas>
  );
}

function Title({ node, className = "" }: { node: TreeNode; className?: string }) {
  if (!node.href) return <span className={`truncate ${className}`}>{node.title}</span>;
  const cls = `truncate text-kumo-link hover:underline ${className}`;
  return node.href.startsWith("http") ? (
    <a href={node.href} target="_blank" rel="noreferrer" className={cls}>
      {node.title}
    </a>
  ) : (
    <Link href={node.href} className={cls}>
      {node.title}
    </Link>
  );
}

function Branch({ node, open, toggle }: { node: TreeNode; open: Set<string>; toggle: (id: string) => void }) {
  const isOpen = opens(node) && open.has(node.id);
  const branches = (node.children ?? []).filter((c) => !isLeaf(c));
  return (
    <div className="flex items-start">
      <Box node={node} isOpen={isOpen} toggle={toggle} />
      {isOpen && branches.length > 0 && (
        <>
          <span aria-hidden className="mt-5 w-6 shrink-0 border-t border-kumo-line" />
          <div className="flex flex-col gap-3">
            {branches.map((c, i) => (
              <div key={c.id} className="relative flex pl-6">
                <span aria-hidden className="absolute left-0 top-5 w-6 border-t border-kumo-line" />
                {branches.length > 1 && (
                  <span
                    aria-hidden
                    className={`absolute left-0 border-l border-kumo-line ${i === 0 ? "top-5 -bottom-3" : i === branches.length - 1 ? "top-0 h-5" : "top-0 -bottom-3"}`}
                  />
                )}
                <Branch node={c} open={open} toggle={toggle} />
              </div>
            ))}
          </div>
        </>
      )}
    </div>
  );
}

function Box({ node, isOpen, toggle }: { node: TreeNode; isOpen: boolean; toggle: (id: string) => void }) {
  const Icon = node.icon;
  const leaves = (node.children ?? []).filter(isLeaf);
  const can = opens(node);
  const body = isOpen && (node.details?.length || leaves.length);
  return (
    <div className="w-72 shrink-0 overflow-hidden rounded-lg bg-kumo-base shadow-sm ring ring-kumo-line">
      <div className="flex h-10 items-center gap-2 px-2">
        {can ? (
          <button
            type="button"
            onClick={() => toggle(node.id)}
            aria-expanded={isOpen}
            aria-label={isOpen ? "Close" : "Open"}
            className="flex size-6 shrink-0 items-center justify-center rounded text-kumo-subtle hover:bg-kumo-tint"
          >
            {isOpen ? <CaretDownIcon /> : <CaretRightIcon />}
          </button>
        ) : (
          <span className="size-6 shrink-0" />
        )}
        {Icon && <Icon className="shrink-0 text-kumo-subtle" />}
        <Title node={node} className="min-w-0 text-sm font-medium" />
        {node.meta && <span className="ml-auto flex shrink-0 items-center gap-1.5 pl-1 text-xs text-kumo-subtle">{node.meta}</span>}
      </div>
      {node.note && <div className="-mt-1.5 truncate px-3 pb-2 pl-10 text-xs text-kumo-subtle">{node.note}</div>}
      {body ? (
        <div className="border-t border-kumo-line px-3 py-2">
          {node.details && node.details.length > 0 && (
            <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-1 text-xs">
              {node.details.map(([k, v]) => (
                <div key={k} className="contents">
                  <dt className="text-kumo-subtle">{k}</dt>
                  <dd className="min-w-0 break-words text-right">{v}</dd>
                </div>
              ))}
            </dl>
          )}
          {node.details?.length && leaves.length ? <div className="my-2 border-t border-kumo-line" /> : null}
          {leaves.map((l) => (
            <Leaf key={l.id} node={l} />
          ))}
        </div>
      ) : null}
    </div>
  );
}

// Leaf: one line in its parent's box, its details (if any) beneath it.
function Leaf({ node }: { node: TreeNode }) {
  const Icon = node.icon;
  return (
    <div className="py-0.5">
      <div className="flex items-center gap-2 text-sm">
        {Icon && <Icon className="shrink-0 text-kumo-subtle" />}
        <Title node={node} className="min-w-0" />
        {node.meta && <span className="ml-auto max-w-[50%] shrink-0 truncate pl-1 text-xs text-kumo-subtle">{node.meta}</span>}
      </div>
      {node.note && <div className="truncate pl-6 text-xs text-kumo-subtle">{node.note}</div>}
      {node.details?.map(([k, v]) => (
        <div key={k} className="truncate pl-6 text-xs text-kumo-subtle">
          {k}: {v}
        </div>
      ))}
    </div>
  );
}
