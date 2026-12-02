import { useEffect, useState } from "react";

// Recents: the Dashboard pages you opened lately, kept in this browser.

export type Recent = {
  path: string;
  section: string;
  title: string;
  at: number;
};

const KEY = "homeflare:recents";
const MAX = 8;

const sections: [RegExp, string, (m: RegExpMatchArray) => string][] = [
  [/^\/workers\/new$/, "Workers", () => "Create a Worker"],
  [/^\/workers\/([^/]+)$/, "Workers", (m) => decodeURIComponent(m[1])],
  [/^\/workers$/, "Compute", () => "Workers"],
  [/^\/builds$/, "Compute", () => "Builds"],
  [/^\/durable-objects$/, "Compute", () => "Durable Objects"],
  [/^\/logs$/, "Observability", () => "Logs"],
  [/^\/analytics$/, "Observability", () => "Analytics"],
  [/^\/processes$/, "Observability", () => "Processes"],
  [/^\/processes\/host\/host$/, "Processes", () => "This machine"],
  [
    /^\/processes\/[^/]+\/([^/]+)$/,
    "Processes",
    (m) => decodeURIComponent(m[1]),
  ],
  [/^\/domains\/([^/]+)$/, "Domains", (m) => decodeURIComponent(m[1])],
  [/^\/domains$/, "Networking", () => "Domains"],
  [/^\/dns$/, "Networking", () => "DNS"],
  [/^\/services\/([^/]+)$/, "Services", (m) => decodeURIComponent(m[1])],
  [/^\/services$/, "Networking", () => "Services"],
  [/^\/routes$/, "Networking", () => "Routes"],
  [/^\/d1\/([^/]+)$/, "D1", (m) => decodeURIComponent(m[1])],
  [/^\/d1$/, "Storage", () => "D1 SQL databases"],
  [/^\/r2\/([^/]+)$/, "R2", (m) => decodeURIComponent(m[1])],
  [/^\/r2$/, "Storage", () => "R2 object storage"],
  [/^\/s3\/([^/]+)$/, "S3", (m) => decodeURIComponent(m[1])],
  [/^\/s3$/, "Storage", () => "S3 storage"],
  [/^\/storage$/, "Storage", () => "Fleet storage"],
  [/^\/git-accounts$/, "Manage account", () => "Git accounts"],
  [/^\/tokens$/, "Manage account", () => "API Tokens"],
];

function read(): Recent[] {
  try {
    return JSON.parse(localStorage.getItem(KEY) ?? "[]") as Recent[];
  } catch {
    return [];
  }
}

export function recordVisit(path: string) {
  for (const [re, section, title] of sections) {
    const m = path.match(re);
    if (!m) continue;
    const next = [
      { path, section, title: title(m), at: Date.now() },
      ...read().filter((r) => r.path !== path),
    ].slice(0, MAX);
    try {
      localStorage.setItem(KEY, JSON.stringify(next));
    } catch {
      // Storage may be unavailable (private mode); Recents just stays empty.
    }
    return;
  }
}

export function useRecents() {
  const [list] = useState(read);
  return list;
}

export function useRecordVisits(path: string) {
  useEffect(() => recordVisit(path), [path]);
}
