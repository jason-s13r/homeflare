import { useEffect, useState } from "react";
import * as echarts from "echarts/core";
import { BarChart, LineChart } from "echarts/charts";
import {
  AriaComponent,
  BrushComponent,
  GridComponent,
  MarkLineComponent,
  ToolboxComponent,
  TooltipComponent,
} from "echarts/components";
import { CanvasRenderer } from "echarts/renderers";

echarts.use([
  BarChart,
  LineChart,
  GridComponent,
  TooltipComponent,
  BrushComponent,
  ToolboxComponent,
  MarkLineComponent,
  AriaComponent,
  CanvasRenderer,
]);

export { echarts };

export function useDarkMode() {
  const query = "(prefers-color-scheme: dark)";
  const [dark, setDark] = useState(() => window.matchMedia(query).matches);
  useEffect(() => {
    const m = window.matchMedia(query);
    const on = () => setDark(m.matches);
    m.addEventListener("change", on);
    return () => m.removeEventListener("change", on);
  }, []);
  return dark;
}

// Colors checked with the dataviz palette validator (light and dark).
// Status: 2xx good, 3xx neutral blue, 4xx amber, 5xx critical.
export const statusColors = (dark: boolean) => ({
  "2xx": "#0aac23",
  "3xx": "#4290F0",
  "4xx": dark ? "#C58B00" : "#D99A00",
  "5xx": "#dc3c3d",
});
export const seriesColors = {
  // Percentiles, checked with the dataviz palette validator; legends show
  // their values, as the lighter two are under 3:1 against light surfaces.
  p50: "#4290F0",
  p90: "#00b894",
  p95: "#f2a600",
  p99: "#E8649D",
  errors: "#dc3c3d",
  scheduled: "#4290F0",
};

export function formatMs(ms: number) {
  if (!ms) return "0 ms";
  if (ms < 1) return "<1 ms";
  if (ms < 1000) return `${Math.round(ms)} ms`;
  return `${(ms / 1000).toFixed(2)} s`;
}

// Percent change against the previous period, or nothing when there's no base.
export function change(
  now: number,
  before: number,
): { text: string; up: boolean } | undefined {
  if (!before) return undefined;
  const pct = ((now - before) / before) * 100;
  return { text: `${Math.abs(pct).toFixed(1)}%`, up: pct >= 0 };
}

// Sparkline: a small area chart without axes, for stat tiles. Hovering shows
// the time and value.
export function Sparkline({
  data,
  color,
  height = 96,
  format = (v: number) => v.toLocaleString(),
  bars,
  label,
}: {
  data: [number, number][];
  color: string;
  height?: number;
  format?: (v: number) => string;
  bars?: boolean;
  label: string;
}) {
  const [el, setEl] = useState<HTMLDivElement | null>(null);
  const dark = useDarkMode();
  useEffect(() => {
    if (!el) return;
    const chart = echarts.init(el, undefined, { renderer: "canvas" });
    chart.setOption({
      animation: false,
      grid: { left: 0, right: 0, top: 4, bottom: 0 },
      xAxis: { type: "time", show: false },
      yAxis: { type: "value", show: false, min: 0 },
      tooltip: {
        trigger: "axis",
        confine: true,
        backgroundColor: dark ? "#1f1f1e" : "#fff",
        borderColor: dark ? "#333" : "#e5e5e5",
        textStyle: { color: dark ? "#efede8" : "#1a1a1a", fontSize: 12 },
        formatter: (ps: { value: [number, number] }[]) => {
          const [t, v] = ps[0].value;
          return `${new Date(t).toLocaleString(undefined, { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" })}<br/><b>${format(v)}</b>`;
        },
      },
      series: [
        bars
          ? {
              type: "bar",
              data,
              itemStyle: { color, borderRadius: [2, 2, 0, 0] },
              barMaxWidth: 6,
            }
          : {
              type: "line",
              data,
              showSymbol: false,
              lineStyle: { color, width: 2 },
              itemStyle: { color },
              areaStyle: { color, opacity: 0.12 },
            },
      ],
      aria: { enabled: true, label: { description: label } },
    });
    const ro = new ResizeObserver(() => chart.resize());
    ro.observe(el);
    return () => {
      ro.disconnect();
      chart.dispose();
    };
  }, [el, data, color, dark, bars, format, label]);
  return <div ref={setEl} style={{ height }} className="w-full" />;
}

// EventsHistogram: events over time, failed ones stacked on top. Drag across
// it (or tap a bar) to zoom to that time.
export function EventsHistogram(props: {
  buckets: { t: number; events: number; errors: number }[];
  bucketMs: number;
  height?: number;
  onZoom: (since: number, until: number) => void;
}) {
  const [el, setEl] = useState<HTMLDivElement | null>(null);
  const dark = useDarkMode();
  const { buckets, bucketMs, onZoom } = props;
  useEffect(() => {
    if (!el) return;
    const chart = echarts.init(el, undefined, { renderer: "canvas" });
    const text = dark ? "#a3a19b" : "#6b6b6b";
    const span = (buckets.at(-1)?.t ?? 0) - (buckets[0]?.t ?? 0);
    const fmt = (t: number) =>
      new Date(t).toLocaleString(undefined, span > 36 * 3600e3 ? { month: "short", day: "numeric", hour: "2-digit" } : { hour: "2-digit", minute: "2-digit" });
    chart.setOption({
      animation: false,
      grid: { left: 36, right: 8, top: 8, bottom: 22 },
      xAxis: {
        type: "category",
        data: buckets.map((b) => b.t),
        axisLabel: { color: text, fontSize: 11, formatter: (v: string) => fmt(Number(v)), hideOverlap: true },
        axisTick: { show: false },
        axisLine: { lineStyle: { color: dark ? "#333" : "#e5e5e5" } },
      },
      yAxis: {
        type: "value",
        minInterval: 1,
        splitNumber: 3,
        axisLabel: { color: text, fontSize: 11 },
        splitLine: { lineStyle: { color: dark ? "#2a2a2a" : "#efefef" } },
      },
      tooltip: {
        trigger: "axis",
        confine: true,
        backgroundColor: dark ? "#1f1f1e" : "#fff",
        borderColor: dark ? "#333" : "#e5e5e5",
        textStyle: { color: dark ? "#efede8" : "#1a1a1a", fontSize: 12 },
        formatter: (ps: { dataIndex: number }[]) => {
          const b = buckets[ps[0].dataIndex];
          return `${new Date(b.t).toLocaleString()}<br/>${b.events - b.errors} OK · <b style="color:#dc3c3d">${b.errors} failed</b>`;
        },
      },
      brush: { xAxisIndex: 0, brushType: "lineX", brushMode: "single", transformable: false, throttleType: "debounce", brushStyle: { color: "rgba(66,144,240,0.15)", borderColor: "#4290F0" } },
      toolbox: { show: false },
      series: [
        { type: "bar", stack: "e", name: "OK", data: buckets.map((b) => b.events - b.errors), itemStyle: { color: "#4290F0" }, barCategoryGap: "20%" },
        { type: "bar", stack: "e", name: "Failed", data: buckets.map((b) => b.errors), itemStyle: { color: "#dc3c3d", borderRadius: [2, 2, 0, 0] } },
      ],
      aria: { enabled: true, label: { description: "Events over time; failed events stacked in red." } },
    });
    chart.dispatchAction({ type: "takeGlobalCursor", key: "brush", brushOption: { brushType: "lineX", brushMode: "single" } });
    chart.on("brushEnd", (e: unknown) => {
      const area = (e as { areas?: { coordRange?: [number, number] }[] }).areas?.[0]?.coordRange;
      if (!area) return;
      const [a, b] = area;
      const lo = buckets[Math.max(0, Math.min(a, b))];
      const hi = buckets[Math.min(buckets.length - 1, Math.max(a, b))];
      if (lo && hi) onZoom(lo.t, hi.t + bucketMs);
    });
    chart.on("click", (p: { dataIndex?: number }) => {
      const b = p.dataIndex !== undefined ? buckets[p.dataIndex] : undefined;
      if (b) onZoom(b.t, b.t + bucketMs);
    });
    const ro = new ResizeObserver(() => chart.resize());
    ro.observe(el);
    return () => {
      ro.disconnect();
      chart.dispose();
    };
  }, [el, buckets, bucketMs, dark, onZoom]);
  return <div ref={setEl} style={{ height: props.height ?? 140 }} className="w-full touch-pan-y" />;
}
