import { useEffect, useState } from "react";
import { Button, Dialog, Input, Select } from "@cloudflare/kumo";
import { api } from "../api";
import { bounds, custom, isCustom, presetLabel, presetMs, presets, rangeLabel, type TimeRange } from "../range";
export * from "../range";

// How many days back Homeflare keeps logs, metrics and samples.
let retention: Promise<number> | undefined;
function useRetentionDays() {
  const [days, setDays] = useState<number>();
  useEffect(() => {
    retention ??= api
      .session()
      .then((s) => (s as { retention_days?: number }).retention_days ?? 7)
      .catch(() => 7);
    void retention.then(setDays);
  }, []);
  return days;
}

const toInput = (t: number) => {
  const d = new Date(t - new Date(t).getTimezoneOffset() * 60e3);
  return d.toISOString().slice(0, 16);
};

/**
 * Picks a time range: presets back from now, up to how long Homeflare keeps
 * data (or max), and a custom from/to.
 */
export function TimeRangePicker({
  value,
  onChange,
  min,
  max,
  className = "w-48",
  label,
}: {
  value: TimeRange;
  onChange: (r: TimeRange) => void;
  /** The shortest and longest presets offered, like "1h" and "30d". */
  min?: TimeRange;
  max?: TimeRange;
  className?: string;
  label?: string;
}) {
  const days = useRetentionDays();
  const keep = (days ?? 7) * 86400e3;
  const lo = min ? presetMs(min) : 0;
  const hi = max ? presetMs(max) : Infinity;
  // A preset that's past retention shows only what's kept, so offer one
  // past it (to see everything kept) and none further.
  const shown = presets.filter((p) => presetMs(p) >= lo && presetMs(p) <= hi);
  const firstPast = shown.find((p) => presetMs(p) >= keep);
  const list = shown.filter((p) => presetMs(p) < keep || p === firstPast || p === value);
  const items: Record<string, string> = Object.fromEntries(list.map((p) => [p, presetLabel(p)]));
  if (isCustom(value)) items[value] = rangeLabel(value);
  else if (!items[value]) items[value] = presetLabel(value);
  items.__custom = "Custom range…";

  const [open, setOpen] = useState(false);
  const b = bounds(value);
  const [from, setFrom] = useState(toInput(b.since));
  const [to, setTo] = useState(toInput(b.until));
  const start = () => {
    const now = bounds(value);
    setFrom(toInput(now.since));
    setTo(toInput(now.until));
    setOpen(true);
  };
  const s = new Date(from).getTime();
  const u = new Date(to).getTime();
  const bad = !(s < u) ? "From has to be before To." : s < Date.now() - keep ? `Homeflare keeps ${days ?? 7} days: earlier than that is empty.` : "";
  return (
    <>
      <Select
        aria-label={label ?? "Time range"}
        label={label}
        className={className}
        items={items}
        value={value}
        onValueChange={(v) => (v === "__custom" ? start() : onChange(String(v)))}
      />
      <Dialog.Root open={open} onOpenChange={setOpen}>
        <Dialog size="base" className="p-6">
          <Dialog.Title className="mb-4 text-lg font-semibold">Custom range</Dialog.Title>
          <div className="flex flex-col gap-3 sm:flex-row">
            <Input type="datetime-local" label="From" value={from} max={to} onChange={(e) => setFrom(e.target.value)} />
            <Input type="datetime-local" label="To" value={to} min={from} max={toInput(Date.now())} onChange={(e) => setTo(e.target.value)} />
          </div>
          <div className="mt-3 flex flex-wrap gap-2">
            {[
              ["Today", new Date().setHours(0, 0, 0, 0), Date.now()],
              ["Yesterday", new Date().setHours(0, 0, 0, 0) - 86400e3, new Date().setHours(0, 0, 0, 0)],
              ["This week", Date.now() - ((new Date().getDay() + 6) % 7) * 86400e3 - (Date.now() - new Date().setHours(0, 0, 0, 0)), Date.now()],
            ].map(([n, a, z]) => (
              <Button key={n as string} size="sm" variant="ghost" onClick={() => (setFrom(toInput(a as number)), setTo(toInput(z as number)))}>
                {n}
              </Button>
            ))}
          </div>
          {bad && <p className="mt-2 text-sm text-kumo-subtle">{bad}</p>}
          <div className="mt-4 flex justify-end gap-2">
            <Button onClick={() => setOpen(false)}>Cancel</Button>
            <Button
              variant="primary"
              disabled={!(s < u)}
              onClick={() => {
                onChange(custom(s, Math.min(u, Date.now())));
                setOpen(false);
              }}
            >
              Show
            </Button>
          </div>
        </Dialog>
      </Dialog.Root>
    </>
  );
}
