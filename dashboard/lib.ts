import { useCallback, useEffect, useState } from "react";
import { useLocation, useSearch } from "wouter";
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

// The page's ?tab=, so a reload or a shared link opens the same tab. Changing
// tab drops the other query parameters, which belong to the tab left.
export function useTabParam(fallback: string): [string, (tab: string) => void] {
  const search = useSearch();
  const [location, navigate] = useLocation();
  const tab = new URLSearchParams(search).get("tab") ?? fallback;
  return [tab, (t: string) => navigate(`${location}?tab=${encodeURIComponent(t)}`, { replace: true })];
}

// A query parameter of the URL the page opened with.
export const initialParam = (name: string) => new URLSearchParams(window.location.search).get(name);

export const short = (id?: string) => (id ? id.slice(0, 8) : "");
