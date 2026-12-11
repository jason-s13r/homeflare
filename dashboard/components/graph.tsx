import { createContext, useContext, useEffect, useRef, useState, type ElementType, type ReactNode } from "react";
import { Link } from "wouter";
import { Badge } from "@cloudflare/kumo";
import { CaretDownIcon, CaretRightIcon, CaretUpIcon } from "@phosphor-icons/react";
import { Canvas } from "./canvas";

/*
 * Diagrams, all drawn the way Cloudflare draws a Worker: what reaches a
 * thing on the left, the thing in the middle (with where it runs below
 * it), what it uses on the right, joined by lines. Bigger things are made
 * of smaller ones: a pod of its containers, a pool of its Workers, the
 * system of its pools and pods. Each smaller one is a single box (a Sub)
 * until opened, when it becomes its own diagram in place.
 */

// Where lines meet a box: the middle of its header row (h-11).
const HEADER_Y = "top-[1.375rem]";

// Expand all and Collapse: each box and Sub follows the latest.
type Mode = { mode: "all" | "none" | null; n: number };
const ExpandContext = createContext<Mode>({ mode: null, n: 0 });

// useOpen is a box's open state: what the user (or Expand all) chose, else
// initial, which can change as data arrives.
function useOpen(initial: boolean): [boolean, (v: boolean) => void] {
  const { mode, n } = useContext(ExpandContext);
  const [chosen, setChosen] = useState<boolean | undefined>(mode === "all" ? true : undefined);
  const first = useRef(true);
  useEffect(() => {
    if (first.current) {
      first.current = false;
      return;
    }
    setChosen(mode === "all" ? true : undefined);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [n]);
  return [chosen ?? initial, setChosen];
}

/** A diagram on its own canvas, with Expand all and Collapse. */
export function GraphCanvas({ label, children }: { label: string; children: ReactNode }) {
  const [m, setM] = useState<Mode>({ mode: null, n: 0 });
  return (
    <ExpandContext.Provider value={m}>
      <Canvas
        label={label}
        actions={
          <>
            <button type="button" className="rounded-md px-2 py-1 text-sm text-kumo-link hover:bg-kumo-tint/50" onClick={() => setM({ mode: "all", n: m.n + 1 })}>
              Expand all
            </button>
            <button type="button" className="rounded-md px-2 py-1 text-sm text-kumo-link hover:bg-kumo-tint/50" onClick={() => setM({ mode: "none", n: m.n + 1 })}>
              Collapse
            </button>
          </>
        }
      >
        <div className="pb-8 pr-8 pt-12">{children}</div>
      </Canvas>
    </ExpandContext.Provider>
  );
}

// A line across to the next column, with an arrowhead.
function Arrow() {
  return (
    <div aria-hidden className="relative w-10 shrink-0 self-stretch">
      <span className={`absolute inset-x-0 border-t border-kumo-line ${HEADER_Y}`} />
      <span className={`absolute right-0 -translate-y-1/2 border-y-[4px] border-l-[6px] border-y-transparent border-l-kumo-subtle ${HEADER_Y}`} />
    </div>
  );
}

// A line down to the box below, with an arrowhead.
function Down({ dashed }: { dashed?: boolean }) {
  return (
    <div aria-hidden className="relative h-8">
      <span className={`absolute left-8 top-0 h-full border-l border-kumo-line ${dashed ? "border-dashed" : ""}`} />
      <span className="absolute bottom-0 left-8 -translate-x-1/2 border-x-[4px] border-t-[6px] border-x-transparent border-t-kumo-subtle" />
    </div>
  );
}

// A column of boxes joined by a rail on one side, the arrow leaving or
// arriving at the first box's header.
function Rail({ side, items }: { side: "left" | "right"; items: ReactNode[] }) {
  return (
    <div className="flex shrink-0 flex-col gap-3">
      {items.map((n, i) => (
        <div key={i} className="relative">
          {n}
          <span aria-hidden className={`absolute w-5 border-t border-kumo-line ${HEADER_Y} ${side === "left" ? "left-full" : "right-full"}`} />
          {i < items.length - 1 && (
            <span
              aria-hidden
              className={`absolute h-[calc(100%+0.75rem)] border-l border-kumo-line ${HEADER_Y} ${side === "left" ? "left-[calc(100%+1.25rem)]" : "right-[calc(100%+1.25rem)]"}`}
            />
          )}
        </div>
      ))}
    </div>
  );
}

/**
 * A diagram: left reaches the middle, the middle (a column, top to bottom:
 * the thing, then where it runs) reaches right. Empty sides are left out.
 */
export function Diagram({ left = [], center, right = [] }: { left?: ReactNode[]; center: ReactNode[]; right?: ReactNode[] }) {
  return (
    <div className="flex w-max items-start">
      {left.length > 0 && (
        <>
          <Rail side="left" items={left} />
          <Arrow />
        </>
      )}
      <div className="flex shrink-0 flex-col">
        {center.map((c, i) => (
          <div key={i}>
            {i > 0 && <Down />}
            {c}
          </div>
        ))}
      </div>
      {right.length > 0 && (
        <>
          <Arrow />
          <Rail side="right" items={right} />
        </>
      )}
    </div>
  );
}

/**
 * A box: a header (icon, title, count, status) and, while open, its body.
 * Opens if it has something to show; a long one starts shut.
 */
export function Card(props: {
  title: ReactNode;
  icon?: ElementType;
  count?: number;
  meta?: ReactNode;
  href?: string;
  manage?: string;
  width?: string;
  focus?: boolean;
  children?: ReactNode;
}) {
  const has = !!props.children && props.count !== 0;
  const [open, setOpen] = useOpen(has && (props.count === undefined || props.count <= 8));
  const Icon = props.icon;
  const Caret = open ? CaretUpIcon : CaretDownIcon;
  return (
    <div data-focus={props.focus || undefined} className={`${props.width ?? "w-72"} overflow-hidden rounded-lg bg-kumo-base shadow-xs ring ring-kumo-line`}>
      <div className="flex h-11 items-center gap-2 px-3 font-medium">
        {Icon && <Icon className="shrink-0" />}
        {props.href ? (
          <Link href={props.href} className="truncate text-kumo-link hover:underline">
            {props.title}
          </Link>
        ) : (
          <span className="truncate">{props.title}</span>
        )}
        {props.count !== undefined && <Badge variant={props.count ? "neutral" : "outline"}>{props.count}</Badge>}
        <span className="ml-auto flex shrink-0 items-center gap-2 text-xs font-normal text-kumo-subtle">
          {props.meta}
          {has && (
            <button type="button" onClick={() => setOpen(!open)} aria-expanded={open} aria-label={open ? "Close" : "Open"} className="rounded p-1 hover:bg-kumo-tint">
              <Caret />
            </button>
          )}
        </span>
      </div>
      {open && has && <div className="divide-y divide-kumo-line border-t border-kumo-line">{props.children}</div>}
      {open && has && props.manage && (
        <div className="border-t border-kumo-line px-3 py-1.5 text-right text-xs">
          <Link href={props.manage} className="text-kumo-link hover:underline">
            Manage
          </Link>
        </div>
      )}
    </div>
  );
}

/** A labelled group of lines in a Card. */
export function Section({ label, children }: { label?: ReactNode; children: ReactNode }) {
  return (
    <div className="px-3 py-2">
      {label && <div className="mb-1 text-xs text-kumo-subtle">{label}</div>}
      {children}
    </div>
  );
}

/** One line: an icon, what it is, and something at the end. */
export function Item(props: { icon?: ElementType; label?: ReactNode; href?: string; mono?: boolean; title?: string; children: ReactNode }) {
  const Icon = props.icon;
  const text = props.href ? (
    props.href.startsWith("http") ? (
      <a href={props.href} target="_blank" rel="noreferrer" className="truncate text-kumo-link hover:underline">
        {props.children}
      </a>
    ) : (
      <Link href={props.href} className="truncate text-kumo-link hover:underline">
        {props.children}
      </Link>
    )
  ) : (
    <span className="truncate">{props.children}</span>
  );
  return (
    <div className={`flex min-w-0 items-center gap-2 py-0.5 text-sm ${props.mono ? "font-mono" : ""}`} title={props.title}>
      {Icon && <Icon className="shrink-0 text-kumo-subtle" />}
      <span className="flex min-w-0 flex-1">{text}</span>
      {props.label !== undefined && <span className="max-w-[55%] shrink-0 truncate font-sans text-xs text-kumo-subtle">{props.label}</span>}
    </div>
  );
}

/** Label / value rows in a Card. */
export function Rows({ rows }: { rows: [string, ReactNode][] }) {
  return (
    <div className="px-3 py-2">
      {rows.map(([k, v]) => (
        <div key={k} className="flex items-center justify-between gap-3 py-0.5 text-sm">
          <span className="shrink-0 text-kumo-subtle">{k}</span>
          <span className="min-w-0 truncate text-right">{v}</span>
        </div>
      ))}
    </div>
  );
}

/**
 * A smaller diagram inside a bigger one: shut, one box saying what it is;
 * open, a frame holding its diagram (rendered only then, so it loads only
 * when wanted).
 */
export function Sub(props: { title: ReactNode; icon?: ElementType; meta?: ReactNode; href?: string; summary?: ReactNode; open?: boolean; children: () => ReactNode }) {
  const [open, setOpen] = useOpen(!!props.open);
  const Icon = props.icon;
  const Caret = open ? CaretDownIcon : CaretRightIcon;
  const header = (
    <div className="flex h-11 items-center gap-2 px-3 font-medium">
      <button type="button" onClick={() => setOpen(!open)} aria-expanded={open} aria-label={open ? "Close" : "Open"} className="-ml-1 rounded p-1 text-kumo-subtle hover:bg-kumo-tint">
        <Caret />
      </button>
      {Icon && <Icon className="shrink-0" />}
      {props.href ? (
        <Link href={props.href} className="truncate text-kumo-link hover:underline">
          {props.title}
        </Link>
      ) : (
        <span className="truncate">{props.title}</span>
      )}
      <span className="ml-auto flex shrink-0 items-center gap-2 text-xs font-normal text-kumo-subtle">{props.meta}</span>
    </div>
  );
  if (!open)
    return (
      <div className="w-72 overflow-hidden rounded-lg bg-kumo-base shadow-xs ring ring-kumo-line">
        {header}
        {props.summary && <div className="border-t border-kumo-line px-3 py-2 text-xs text-kumo-subtle">{props.summary}</div>}
      </div>
    );
  return (
    <div className="w-max min-w-72 rounded-xl border border-dashed border-kumo-line bg-kumo-tint/30">
      {header}
      <div className="px-4 pb-4">{props.children()}</div>
    </div>
  );
}

/** A status dot and its words. */
export function Status({ label, dot }: { label: ReactNode; dot: string }) {
  return (
    <span className="flex items-center gap-1.5">
      <span className={`size-2 rounded-full ${dot}`} />
      {label}
    </span>
  );
}

export const upDot = (up: number, all: number) => (all && up === all ? "bg-kumo-success" : up ? "bg-kumo-warning" : "bg-kumo-danger");
export const plural = (n: number, one: string) => `${n.toLocaleString()} ${one}${n === 1 ? "" : "s"}`;
