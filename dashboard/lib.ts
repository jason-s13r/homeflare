import { useCallback, useEffect, useState } from "react";
import { createKumoToastManager } from "@cloudflare/kumo";

// One toast manager for the whole app, usable outside components too.
export const toasts = createKumoToastManager();

export function notify(title: string, description?: string) {
  toasts.add({ title, description });
}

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
  return { data, error, loading, reload: run, setData };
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
// /workers/<name>/edit is the code editor, a page of its own beside the tabs.
export const workerTabs = ["overview", "metrics", "deployments", "logs", "issues", "domains", "runtime", "settings", "edit"] as const;
export type WorkerTab = (typeof workerTabs)[number];
export const workerPath = (name: string, tab: WorkerTab = "overview", query = "") =>
  `/workers/${encodeURIComponent(name)}${tab === "overview" ? "" : `/${tab}`}${query ? `?${query}` : ""}`;

export const serviceTabs = ["overview", "metrics", "logs", "issues", "output", "resources"] as const;
export type ServiceTab = (typeof serviceTabs)[number];
export const servicePath = (name: string, tab: ServiceTab = "overview", query = "") =>
  `/services/${encodeURIComponent(name)}${tab === "overview" ? "" : `/${tab}`}${query ? `?${query}` : ""}`;

// A pod's (or network group's) page: /pods/<name> is its overview.
export const podTabs = ["overview", "metrics", "logs", "issues", "output"] as const;
export type PodTab = (typeof podTabs)[number];
export const podPath = (name: string, tab: PodTab = "overview") =>
  `/pods/${encodeURIComponent(name)}${tab === "overview" ? "" : `/${tab}`}`;

// Tabs that were merged into others (Builds into Deployments, Variables and
// Secrets into Settings, the Editor into its own page), so old links and
// bookmarks still land somewhere sensible.
export const legacyWorkerTab: Record<string, WorkerTab> = {
  builds: "deployments",
  variables: "settings",
  lifecycle: "settings",
  editor: "edit",
};

// A query parameter of the URL the page opened with.
export const initialParam = (name: string) => new URLSearchParams(window.location.search).get(name);

export const short = (id?: string) => (id ? id.slice(0, 8) : "");
