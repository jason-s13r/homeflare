import { useEffect, useState } from "react";
import * as echarts from "echarts/core";
import { BarChart, LineChart } from "echarts/charts";
import { AriaComponent, BrushComponent, GridComponent, MarkLineComponent, ToolboxComponent, TooltipComponent } from "echarts/components";
import { CanvasRenderer } from "echarts/renderers";

echarts.use([BarChart, LineChart, GridComponent, TooltipComponent, BrushComponent, ToolboxComponent, MarkLineComponent, AriaComponent, CanvasRenderer]);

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
export const seriesColors = { p50: "#4290F0", p99: "#E8649D", errors: "#dc3c3d", scheduled: "#4290F0" };

export function formatMs(ms: number) {
  if (!ms) return "0 ms";
  if (ms < 1) return "<1 ms";
  if (ms < 1000) return `${Math.round(ms)} ms`;
  return `${(ms / 1000).toFixed(2)} s`;
}

// Percent change against the previous period, or nothing when there's no base.
export function change(now: number, before: number): { text: string; up: boolean } | undefined {
  if (!before) return undefined;
  const pct = ((now - before) / before) * 100;
  return { text: `${Math.abs(pct).toFixed(1)}%`, up: pct >= 0 };
}
