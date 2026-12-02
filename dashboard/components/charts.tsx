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
  p50: "#4290F0",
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
