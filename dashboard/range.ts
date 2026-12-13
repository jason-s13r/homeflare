/**
 * A time range: a preset back from now ("15m", "6h", "30d"), or a custom
 * stretch, "<since>~<until>" in unix milliseconds.
 */
export type TimeRange = string;

const unitMs = { m: 60e3, h: 3600e3, d: 86400e3 } as const;

/** Presets, shortest first. */
export const presets: TimeRange[] = ["15m", "1h", "3h", "6h", "12h", "24h", "2d", "7d", "14d", "30d", "90d"];

export function isCustom(r: TimeRange) {
  return r.includes("~");
}

export function custom(since: number, until: number): TimeRange {
  return `${Math.round(since)}~${Math.round(until)}`;
}

/** A preset's length in milliseconds (0 when it isn't one). */
export function presetMs(r: TimeRange) {
  const m = /^(\d+)(m|h|d)$/.exec(r);
  return m ? Number(m[1]) * unitMs[m[2] as keyof typeof unitMs] : 0;
}

/** Where a range starts and ends, now for a preset. */
export function bounds(r: TimeRange, now = Date.now()): { since: number; until: number } {
  if (isCustom(r)) {
    const [s, u] = r.split("~").map(Number);
    return { since: s, until: u };
  }
  return { since: now - presetMs(r), until: now };
}

/** A range's length in milliseconds. */
export function spanMs(r: TimeRange) {
  const b = bounds(r);
  return b.until - b.since;
}

/** The query string the API reads a range from. */
export function rangeQuery(r: TimeRange) {
  if (!isCustom(r)) return `range=${encodeURIComponent(r)}`;
  const b = bounds(r);
  return `since=${b.since}&until=${b.until}`;
}

export const presetLabel = (r: TimeRange) => {
  const m = /^(\d+)(m|h|d)$/.exec(r);
  if (!m) return r;
  const n = Number(m[1]);
  const unit = { m: "minute", h: "hour", d: "day" }[m[2] as "m" | "h" | "d"];
  return n === 1 ? `Last ${unit}` : `Last ${n} ${unit}s`;
};

const fmt = (t: number, withYear = false) =>
  new Date(t).toLocaleString(undefined, { day: "numeric", month: "short", hour: "2-digit", minute: "2-digit", ...(withYear ? { year: "numeric" } : {}) });

export function rangeLabel(r: TimeRange) {
  if (!isCustom(r)) return presetLabel(r);
  const b = bounds(r);
  return `${fmt(b.since)} – ${fmt(b.until)}`;
}

/** An axis tick formatter that suits the range's length. */
export function tickFormat(r: TimeRange) {
  const span = spanMs(r);
  return (t: number) => {
    const d = new Date(t);
    if (span > 14 * 86400e3) return d.toLocaleDateString(undefined, { day: "numeric", month: "short" });
    if (span > 2 * 86400e3) return d.toLocaleDateString(undefined, { weekday: "short", day: "numeric" });
    if (span > 86400e3) return d.toLocaleString(undefined, { weekday: "short", hour: "2-digit" });
    return d.toLocaleTimeString(undefined, { hour: "2-digit", minute: "2-digit" });
  };
}

