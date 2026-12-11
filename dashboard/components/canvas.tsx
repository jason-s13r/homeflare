import { useCallback, useEffect, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { Button } from "@cloudflare/kumo";
import { CaretDownIcon, CaretUpIcon, CornersOutIcon, MagnifyingGlassMinusIcon, MagnifyingGlassPlusIcon } from "@phosphor-icons/react";

const MIN = 0.25;
const MAX = 2;
const PAD = 24; // px around the content when it's fitted
// The smallest scale the view starts at: text stays readable. Narrower
// panes start there, centred on the [data-focus] element, and Fit shows all.
const READABLE = 0.6;
// Things a press starts an action on, rather than a pan.
const INTERACTIVE = "a, button, input, select, textarea, label, [data-no-pan]";

type View = { x: number; y: number; s: number };

/**
 * A pane that shows its content at one fixed layout, whatever the screen,
 * and lets you move around it: drag the background to pan, pinch or
 * Ctrl/⌘-scroll to zoom, or use the buttons. It starts fitted to the pane
 * and keeps refitting (as the pane or content changes size) until you touch
 * it: moving it, or opening a box in it. Pressing links and buttons inside works as usual.
 */
export function Canvas({ children, label, actions }: { children: ReactNode; label: string; actions?: ReactNode }) {
  const pane = useRef<HTMLDivElement>(null);
  const content = useRef<HTMLDivElement>(null);
  const [view, setView] = useState<View>({ x: PAD, y: PAD, s: 1 });
  const [size, setSize] = useState({ w: 0, h: 0, cw: 0, ch: 0 });
  // 4:3 to start (within limits), or most of the screen when expanded.
  const [expanded, setExpanded] = useState(false);
  const touched = useRef(false); // has the user moved the view?
  const pointers = useRef(new Map<number, { x: number; y: number }>());
  const gesture = useRef<{ view: View; x: number; y: number; dist?: number } | null>(null);

  // The pane's height follows its width (4:3) or the screen (expanded), never
  // the content; size.h is it. The view starts showing everything if that's
  // readable, else at READABLE centred across on the [data-focus] element.
  // Either way the content's top sits at the padding: no empty band above.
  const byWidth = size.cw ? Math.min(1, (size.w - 2 * PAD) / size.cw) : 1;

  // all: the whole content, however small; else the starting view.
  const fit = useCallback(
    (all: boolean) => {
      if (!size.w || !size.cw || !size.h) return;
      const whole = Math.max(MIN, Math.min(byWidth, (size.h - 2 * PAD) / size.ch));
      const s = all ? whole : Math.min(1, Math.max(whole, READABLE));
      // Too wide: centred on the [data-focus] element, else from the left
      // (a tree grows rightward from its root).
      const focused = !!content.current?.querySelector("[data-focus]");
      const x = s * size.cw <= size.w - 2 * PAD ? (size.w - size.cw * s) / 2 : focused ? size.w / 2 - focusX() * s : PAD;
      setView({ s, x, y: PAD });
    },
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [size, byWidth],
  );
  // The middle of the focus element across the content, unscaled.
  const focusX = () => {
    const f = content.current?.querySelector<HTMLElement>("[data-focus]");
    if (!f || !content.current) return size.cw / 2;
    const cr = content.current.getBoundingClientRect();
    const r = f.getBoundingClientRect();
    return (r.left - cr.left + r.width / 2) / view.s;
  };

  const measure = useCallback(() => {
    const next = {
      w: pane.current?.clientWidth ?? 0,
      h: pane.current?.clientHeight ?? 0,
      cw: content.current?.offsetWidth ?? 0,
      ch: content.current?.offsetHeight ?? 0,
    };
    setSize((s) => (s.w === next.w && s.h === next.h && s.cw === next.cw && s.ch === next.ch ? s : next));
  }, []);
  // After every render (the content may have changed), and on resizes.
  useLayoutEffect(measure);
  useLayoutEffect(() => {
    const ro = new ResizeObserver(measure);
    if (pane.current) ro.observe(pane.current);
    if (content.current) ro.observe(content.current);
    return () => ro.disconnect();
  }, [measure]);
  useLayoutEffect(() => {
    if (!touched.current) fit(false);
  }, [fit]);

  // Zoom to s keeping the pane point (px, py) still.
  const zoomAt = (v: View, s: number, px: number, py: number): View => {
    s = Math.max(MIN, Math.min(MAX, s));
    return { s, x: px - ((px - v.x) * s) / v.s, y: py - ((py - v.y) * s) / v.s };
  };
  const zoomBy = (f: number) => {
    touched.current = true;
    setView((v) => zoomAt(v, v.s * f, size.w / 2, size.h / 2));
  };

  // Ctrl/⌘ + wheel (and trackpad pinch, which browsers send as ctrl+wheel)
  // zooms; a plain wheel scrolls the page as usual. Not passive, to stop
  // the browser zooming the whole page.
  useEffect(() => {
    const el = pane.current;
    if (!el) return;
    const wheel = (e: WheelEvent) => {
      if (!e.ctrlKey && !e.metaKey) return;
      e.preventDefault();
      touched.current = true;
      const r = el.getBoundingClientRect();
      setView((v) => zoomAt(v, v.s * Math.exp(-e.deltaY * 0.01), e.clientX - r.left, e.clientY - r.top));
    };
    el.addEventListener("wheel", wheel, { passive: false });
    return () => el.removeEventListener("wheel", wheel);
  }, []);

  const local = (e: React.PointerEvent) => {
    const r = pane.current!.getBoundingClientRect();
    return { x: e.clientX - r.left, y: e.clientY - r.top };
  };
  const start = () => {
    const ps = [...pointers.current.values()];
    const cx = ps.reduce((a, p) => a + p.x, 0) / ps.length;
    const cy = ps.reduce((a, p) => a + p.y, 0) / ps.length;
    const dist = ps.length > 1 ? Math.hypot(ps[0].x - ps[1].x, ps[0].y - ps[1].y) : undefined;
    gesture.current = { view, x: cx, y: cy, dist };
  };
  const onDown = (e: React.PointerEvent) => {
    // Any press, a box opening included, is the user's: stop refitting, so
    // the view doesn't jump as the content changes size under them.
    touched.current = true;
    if (e.button !== 0 || (e.target as Element).closest(INTERACTIVE)) return;
    pane.current!.setPointerCapture(e.pointerId);
    pointers.current.set(e.pointerId, local(e));
    start();
  };
  const onMove = (e: React.PointerEvent) => {
    if (!pointers.current.has(e.pointerId) || !gesture.current) return;
    pointers.current.set(e.pointerId, local(e));
    const g = gesture.current;
    const ps = [...pointers.current.values()];
    const cx = ps.reduce((a, p) => a + p.x, 0) / ps.length;
    const cy = ps.reduce((a, p) => a + p.y, 0) / ps.length;
    let v: View = { ...g.view, x: g.view.x + cx - g.x, y: g.view.y + cy - g.y };
    if (g.dist && ps.length > 1) {
      const d = Math.hypot(ps[0].x - ps[1].x, ps[0].y - ps[1].y);
      v = zoomAt(v, g.view.s * (d / g.dist), cx, cy);
    }
    touched.current = true;
    setView(v);
  };
  const onUp = (e: React.PointerEvent) => {
    if (!pointers.current.delete(e.pointerId)) return;
    if (pointers.current.size) start();
    else gesture.current = null;
  };

  return (
    <div className="@container relative overflow-hidden rounded-lg bg-kumo-tint/40 ring ring-kumo-line">
      <div
        ref={pane}
        role="group"
        aria-label={label}
        className="relative w-full cursor-grab touch-none select-none overflow-hidden active:cursor-grabbing"
        style={{
          height: expanded ? "calc(100dvh - 10rem)" : "clamp(17rem, 75cqw, 34rem)",
          backgroundImage: "radial-gradient(var(--color-kumo-line) 1px, transparent 1px)",
          backgroundSize: `${20 * view.s}px ${20 * view.s}px`,
          backgroundPosition: `${view.x}px ${view.y}px`,
        }}
        onPointerDown={onDown}
        onPointerMove={onMove}
        onPointerUp={onUp}
        onPointerCancel={onUp}
      >
        <div
          ref={content}
          className="absolute left-0 top-0 w-max origin-top-left"
          style={{ transform: `translate(${view.x}px, ${view.y}px) scale(${view.s})` }}
        >
          {children}
        </div>
      </div>
      {actions && (
        <div data-no-pan className="absolute right-2 top-2 flex items-center gap-1 rounded-lg bg-kumo-base p-1 shadow-sm ring ring-kumo-line">
          {actions}
        </div>
      )}
      <button
        type="button"
        data-no-pan
        onClick={() => setExpanded(!expanded)}
        aria-label={expanded ? "Make the diagram smaller" : "Make the diagram bigger"}
        aria-expanded={expanded}
        className="absolute bottom-2 left-2 flex items-center gap-1 rounded-full bg-kumo-base px-3 py-1 text-xs text-kumo-subtle shadow-sm ring ring-kumo-line hover:text-kumo-default"
      >
        {expanded ? <CaretUpIcon /> : <CaretDownIcon />}
        {expanded ? "Less" : "More"}
      </button>
      <div data-no-pan className="absolute bottom-2 right-2 flex items-center gap-1 rounded-lg bg-kumo-base p-1 shadow-sm ring ring-kumo-line">
        <Button size="sm" variant="ghost" shape="square" icon={MagnifyingGlassMinusIcon} aria-label="Zoom out" onClick={() => zoomBy(1 / 1.25)} />
        <span className="w-10 text-center text-xs tabular-nums text-kumo-subtle">{Math.round(view.s * 100)}%</span>
        <Button size="sm" variant="ghost" shape="square" icon={MagnifyingGlassPlusIcon} aria-label="Zoom in" onClick={() => zoomBy(1.25)} />
        <Button
          size="sm"
          variant="ghost"
          shape="square"
          icon={CornersOutIcon}
          aria-label="Fit to view"
          onClick={() => {
            touched.current = true;
            fit(true);
          }}
        />
      </div>
    </div>
  );
}
