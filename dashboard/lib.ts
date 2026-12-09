import { useCallback, useEffect, useState } from "react";
import { createKumoToastManager } from "@cloudflare/kumo";

// One toast manager for the whole app, usable outside components too.
export const toasts = createKumoToastManager();

export function notifyError(err: unknown, title = "Something went wrong") {
  toasts.add({ title, description: err instanceof Error ? err.message : String(err), variant: "error" });
}

// Loads data on mount and on reload(); keeps the previous data while reloading.
export function useLoad<T>(load: () => Promise<T>, deps: unknown[] = []) {
  const [data, setData] = useState<T>();
  const [error, setError] = useState<Error>();
  const [loading, setLoading] = useState(true);
  const run = useCallback(() => {
    setLoading(true);
    return load()
      .then((d) => {
        setData(d);
        setError(undefined);
      })
      .catch((e: Error) => setError(e))
      .finally(() => setLoading(false));
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, deps);
  useEffect(() => {
    run();
  }, [run]);
  return { data, error, loading, reload: run };
}

const units: [Intl.RelativeTimeFormatUnit, number][] = [
  ["year", 365 * 24 * 3600],
  ["month", 30 * 24 * 3600],
  ["day", 24 * 3600],
  ["hour", 3600],
  ["minute", 60],
];
const rtf = new Intl.RelativeTimeFormat(undefined, { numeric: "auto" });

export function ago(iso?: string): string {
  if (!iso) return "—";
  const secs = (new Date(iso).getTime() - Date.now()) / 1000;
  for (const [unit, size] of units) {
    if (Math.abs(secs) >= size) return rtf.format(Math.round(secs / size), unit);
  }
  return "just now";
}

export function fullDate(iso?: string): string {
  return iso ? new Date(iso).toLocaleString() : "";
}

// Every tab of a Worker or Service page is its own URL, as on Cloudflare:
// /workers/<name> is the overview, /workers/<name>/<tab> the rest.
export const workerTabs = ["overview", "metrics", "deployments", "builds", "editor", "logs", "domains", "variables", "runtime", "settings"] as const;
export type WorkerTab = (typeof workerTabs)[number];
export const workerPath = (name: string, tab: WorkerTab = "overview", query = "") =>
  `/workers/${encodeURIComponent(name)}${tab === "overview" ? "" : `/${tab}`}${query ? `?${query}` : ""}`;

export const serviceTabs = ["metrics", "logs", "resources", "output"] as const;
export type ServiceTab = (typeof serviceTabs)[number];
export const servicePath = (name: string, tab: ServiceTab = "metrics", query = "") =>
  `/services/${encodeURIComponent(name)}${tab === "metrics" ? "" : `/${tab}`}${query ? `?${query}` : ""}`;

// Before tabs were paths they were ?tab=, with "settings" for Variables and
// Secrets and "lifecycle" for Settings. Old links and bookmarks still work.
export const legacyWorkerTab: Record<string, WorkerTab> = { settings: "variables", lifecycle: "settings" };

// A query parameter of the URL the page opened with.
export const initialParam = (name: string) => new URLSearchParams(window.location.search).get(name);

export const short = (id?: string) => (id ? id.slice(0, 8) : "");
