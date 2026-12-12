// Package door is the module in front of a Worker's main module through
// which the platform reaches its Durable Objects' storage: workerd pools
// and celld both put it there.
package door

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// The door: a module in front of each app's main module, through which the
// admin Worker (and so the platform) imports and exports the app's Durable
// Objects, as when moving them from another runtime. Durable Object storage
// is only reachable from inside the object, so the door subclasses each
// class the app exports, adding the import and export to its fetch for
// requests that carry the pool's door key. Everything else goes to the app's
// own code unchanged.
const (
	// ModuleName is the door, the Worker's new main module.
	ModuleName = "__homeflare_door.js"
	// LibName is the door's code, imported by the door.
	LibName = "__homeflare_door_lib.js"
	// Binding is the door key's binding; Binding+Class each class's
	// namespace.
	Binding = "__HOMEFLARE_DOOR"
	// Path starts a door request's path: Path+Class/op.
	Path = "/__homeflare/door/"
	// Header carries the door key.
	Header = "x-homeflare-door"
)

// JSIdent is what a class name must be to be subclassed.
var JSIdent = regexp.MustCompile(`^[A-Za-z_$][A-Za-z0-9_$]*$`)

// Module is the door for a Worker whose main module is main and whose own
// Durable Object classes are classes.
func Module(main string, classes []string) string {
	spec := jsString("./" + strings.TrimPrefix(main, "./"))
	var b strings.Builder
	b.WriteString("// Written by the Homeflare platform: the app's main module behind a door\n")
	b.WriteString("// to its Durable Objects for the platform.\n")
	fmt.Fprintf(&b, "import * as app from %s;\nexport * from %s;\n", spec, spec)
	fmt.Fprintf(&b, "import { STATE, objectDoor, wrapDefault, meterEnv } from %s;\n", jsString("./"+LibName))
	b.WriteString("export default wrapDefault(app.default);\n")
	for _, c := range classes {
		fmt.Fprintf(&b, "export class %s extends app.%s {\n", c, c)
		b.WriteString("  constructor(ctx, env) { super(ctx, meterEnv(env, ctx)); this[STATE] = { ctx, env }; }\n")
		b.WriteString("  async fetch(request) { return (await objectDoor(this[STATE], request)) ?? super.fetch(request); }\n")
		b.WriteString("}\n")
	}
	return b.String()
}

func jsString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// Lib is the door's code.
const Lib = `const PATH = ` + "`" + Path + "`" + `;
const KEY = ` + "`" + Binding + "`" + `;
export const STATE = Symbol("homeflare");
const opened = (request, env) => {
  const key = env?.[KEY];
  return !!key && request.headers.get("x-homeflare-door") === key && new URL(request.url).pathname.startsWith(PATH);
};

// Values cross the door as JSON; what JSON can't say is tagged.
const b64 = (bytes) => { let s = ""; for (let i = 0; i < bytes.length; i += 0x8000) s += String.fromCharCode(...bytes.subarray(i, i + 0x8000)); return btoa(s); };
const unb64 = (s) => Uint8Array.from(atob(s), (c) => c.charCodeAt(0));
const enc = (v) => {
  if (v === null || typeof v === "string" || typeof v === "boolean") return v;
  if (typeof v === "number") return Number.isFinite(v) ? v : { $t: "number", v: String(v) };
  if (v === undefined) return { $t: "undefined" };
  if (typeof v === "bigint") return { $t: "bigint", v: String(v) };
  if (Array.isArray(v)) return { $t: "array", v: v.map(enc) };
  if (v instanceof Date) return { $t: "date", v: v.getTime() };
  if (v instanceof ArrayBuffer) return { $t: "buffer", v: b64(new Uint8Array(v)) };
  if (ArrayBuffer.isView(v)) return { $t: "bytes", c: v.constructor.name, v: b64(new Uint8Array(v.buffer, v.byteOffset, v.byteLength)) };
  if (v instanceof Map) return { $t: "map", v: [...v].map(([k, x]) => [enc(k), enc(x)]) };
  if (v instanceof Set) return { $t: "set", v: [...v].map(enc) };
  if (v instanceof RegExp) return { $t: "regexp", v: v.source, f: v.flags };
  if (v instanceof Error) return { $t: "error", n: v.name, v: v.message };
  return { $t: "object", v: Object.fromEntries(Object.entries(v).map(([k, x]) => [k, enc(x)])) };
};
const dec = (v) => {
  if (v === null || typeof v !== "object") return v;
  switch (v.$t) {
    case "number": return Number(v.v);
    case "undefined": return undefined;
    case "bigint": return BigInt(v.v);
    case "array": return v.v.map(dec);
    case "date": return new Date(v.v);
    case "buffer": return unb64(v.v).buffer;
    case "bytes": { const b = unb64(v.v); const C = globalThis[v.c] ?? Uint8Array; return C === Uint8Array ? b : new C(b.buffer, 0, b.byteLength / (C.BYTES_PER_ELEMENT ?? 1)); }
    case "map": return new Map(v.v.map(([k, x]) => [dec(k), dec(x)]));
    case "set": return new Set(v.v.map(dec));
    case "regexp": return new RegExp(v.v, v.f);
    case "error": return Object.assign(new Error(v.v), { name: v.n });
    case "object": return Object.fromEntries(Object.entries(v.v).map(([k, x]) => [k, dec(x)]));
  }
  throw new Error("unknown value tag " + v.$t);
};
// SQL values: blobs as {$b: base64}.
const sqlOut = (v) => v instanceof ArrayBuffer ? { $b: b64(new Uint8Array(v)) } : v;
const sqlIn = (v) => v !== null && typeof v === "object" && "$b" in v ? unb64(v.$b).buffer : v;
const quote = (name) => '"' + String(name).replaceAll('"', '""') + '"';

// The object's own SQL schema: everything but workerd's, celld's
// (Litestream's) and SQLite's.
const schema = (sql) => sql.exec("SELECT type, name, tbl_name, sql FROM sqlite_master WHERE sql IS NOT NULL AND name NOT LIKE '\\_cf\\_%' ESCAPE '\\' AND name NOT LIKE 'sqlite\\_%' ESCAPE '\\' AND name NOT LIKE '\\_litestream\\_%' ESCAPE '\\' ORDER BY CASE type WHEN 'table' THEN 0 WHEN 'index' THEN 1 ELSE 2 END, rowid").toArray();

async function exportObject(ctx) {
  const st = ctx.storage;
  const out = { tables: [], kv: [], alarm: await st.getAlarm() };
  let sql = null;
  try { sql = st.sql; sql.databaseSize; } catch { sql = null; }
  if (sql) {
    for (const o of schema(sql)) {
      const t = { type: o.type, name: o.name, sql: o.sql };
      if (o.type === "table" && !/^CREATE\s+VIRTUAL/i.test(o.sql)) {
        const cur = sql.exec("SELECT * FROM " + quote(o.name));
        t.columns = cur.columnNames;
        t.rows = [...cur.raw()].map((r) => r.map(sqlOut));
      }
      out.tables.push(t);
    }
  }
  for (const [k, v] of await st.list()) out.kv.push([k, enc(v)]);
  return out;
}

// An import in pieces: the first replaces everything, later ones (append)
// add rows to tables already made, and more says another piece follows.
async function importObject(ctx, dump) {
  const st = ctx.storage;
  if (!dump.append) {
    await st.deleteAll();
    await st.deleteAlarm();
  }
  const counts = { tables: 0, rows: 0, kv: 0 };
  const objects = dump.tables ?? [];
  if (objects.length) {
    const sql = st.sql;
    const later = [];
    for (const o of objects) {
      if (o.type !== "table") { later.push(o); continue; }
      if (o.sql) { sql.exec(o.sql); counts.tables++; }
      if (o.rows?.length) {
        const ins = "INSERT INTO " + quote(o.name) + " (" + o.columns.map(quote).join(", ") + ") VALUES (" + o.columns.map(() => "?").join(", ") + ")";
        for (const r of o.rows) { sql.exec(ins, ...r.map(sqlIn)); counts.rows++; }
      }
    }
    for (const o of later) sql.exec(o.sql);
  }
  const kv = dump.kv ?? [];
  for (let i = 0; i < kv.length; i += 128) {
    await st.put(Object.fromEntries(kv.slice(i, i + 128).map(([k, v]) => [k, dec(v)])));
  }
  counts.kv = kv.length;
  if (dump.alarm != null) await st.setAlarm(dump.alarm);
  await st.sync?.();
  return counts;
}

// countObject is what an object holds: rows of its own tables, and keys.
async function countObject(ctx) {
  let rows = 0, tables = 0;
  try {
    const sql = ctx.storage.sql;
    const names = schema(sql).filter((o) => o.type === "table" && !/^CREATE\s+VIRTUAL/i.test(o.sql)).map((o) => o.name);
    for (const n of names) rows += Number([...sql.exec("SELECT count(*) FROM " + quote(n)).raw()][0][0]);
    tables = names.length;
  } catch {}
  let kv = 0, start;
  for (;;) {
    const page = await ctx.storage.list({ limit: 1000, ...(start === undefined ? {} : { startAfter: start }) });
    kv += page.size;
    if (page.size < 1000) break;
    start = [...page.keys()].pop();
  }
  return { tables, rows, kv, alarm: await ctx.storage.getAlarm() };
}

// queryObject runs one SQL statement in the object (the Dashboard's data
// browser): its columns and rows, blobs as {$b}.
function queryObject(ctx, q) {
  let sql = null;
  try { sql = ctx.storage.sql; sql.databaseSize; } catch { sql = null; }
  if (!sql) return { error: "this object has no SQL storage (it uses key-value storage)" };
  const cur = sql.exec(String(q.sql ?? ""), ...(q.params ?? []).map(sqlIn));
  const rows = [...cur.raw()].slice(0, Math.min(Number(q.limit ?? 1000), 10000)).map((r) => r.map(sqlOut));
  return { columns: cur.columnNames, rows, rows_read: cur.rowsRead, rows_written: cur.rowsWritten, database_size: sql.databaseSize };
}

// listObject lists the object's key-value storage, a page at a time.
async function listObject(ctx, url) {
  const p = url.searchParams;
  const opts = { limit: Math.min(Number(p.get("limit") ?? 100), 1000) };
  if (p.get("prefix")) opts.prefix = p.get("prefix");
  if (p.get("start")) opts.startAfter = p.get("start");
  const out = [];
  for (const [k, v] of await ctx.storage.list(opts)) out.push([k, enc(v)]);
  let size = null;
  try { size = ctx.storage.sql.databaseSize; } catch {}
  return { kv: out, alarm: await ctx.storage.getAlarm(), database_size: size };
}

// objectDoor answers the door's requests inside an object, or null.
export async function objectDoor(state, request) {
  if (!opened(request, state.env)) return null;
  const op = new URL(request.url).pathname.slice(PATH.length);
  try {
    // The name it was made with (idFromName), where the runtime knows it:
    // what recreates the object elsewhere.
    if (op === "export") return Response.json({ ...(await exportObject(state.ctx)), name: state.ctx.id?.name ?? null });
    if (op === "kv") return Response.json(await listObject(state.ctx, new URL(request.url)));
    if (op === "query" && request.method === "POST") {
      const r = queryObject(state.ctx, await request.json());
      return Response.json(r, { status: r.error ? 400 : 200 });
    }
    if (op === "counts") return Response.json(await countObject(state.ctx));
    if (op === "import" && request.method === "POST") {
      const dump = await request.json();
      const counts = await importObject(state.ctx, dump);
      // The object's code read its storage when it started, before the
      // import: start it again, on the imported data, at its next request.
      if (!dump.more) setTimeout(() => state.ctx.abort?.("Homeflare imported this object's data"), 0);
      return Response.json(counts);
    }
    return Response.json({ error: "no door operation " + op }, { status: 404 });
  } catch (e) {
    return Response.json({ error: String(e?.message ?? e) }, { status: 500 });
  }
}

// workerDoor sends a door request to an object: <PATH><Class>/<op>?name=|id=
async function workerDoor(request, env) {
  if (!opened(request, env)) return null;
  const url = new URL(request.url);
  const [cls, op] = url.pathname.slice(PATH.length).split("/").map(decodeURIComponent);
  // A pool binds KEY+Class for the door; celld, which allows one binding
  // per class, names the app's own binding for each class in KEY_NS.
  let via = env[KEY + "_NS"];
  try { if (typeof via === "string") via = JSON.parse(via); } catch { via = null; }
  const ns = env[KEY + cls] ?? env[via?.[cls]];
  if (!ns) return Response.json({ error: "no Durable Object class " + cls }, { status: 404 });
  const name = url.searchParams.get("name"), id = url.searchParams.get("id");
  const stub = ns.get(name !== null ? ns.idFromName(name) : ns.idFromString(id ?? ""));
  return stub.fetch(new Request("https://door" + PATH + op + url.search, request));
}

// The meter: where a runtime doesn't meter storage itself (celld), the
// Worker's D1, KV and R2 bindings named in the var METER go through counting
// proxies, for usage against Cloudflare's tiers. Counts are posted to the
// platform every few seconds; an isolate that stops first loses its last
// ones: usage is an estimate. Without METER, env is left as it is.
const METER = KEY + "_METER";
const R2_CLASS_A = new Set(["put", "list", "createMultipartUpload"]);
const R2_CLASS_B = new Set(["get", "head"]);
let meterCfg = null, meterRaw = null, pending = {}, lastFlush = Date.now();
const unwrapped = new WeakMap();
const count = (k, n = 1) => { if (n) pending[k] = (pending[k] ?? 0) + n; };
const flush = (cfg, ctx) => {
  if (Date.now() - lastFlush < 5000) return;
  const body = pending; pending = {}; lastFlush = Date.now();
  if (!Object.keys(body).length) return;
  const p = fetch(cfg.url, { method: "POST", headers: { authorization: "Bearer " + cfg.token, "content-type": "application/json" }, body: JSON.stringify({ [cfg.app]: body }) })
    .then((r) => { if (!r.ok) throw new Error("HTTP " + r.status); })
    .catch(() => { for (const [k, v] of Object.entries(body)) count(k, v); });
  try { ctx?.waitUntil?.(p); } catch {}
};
const pass = (t, k) => { const v = Reflect.get(t, k, t); return typeof v === "function" ? v.bind(t) : v; };
// meterProxy keeps what the app assigns to a metered object (its own
// wrappers, as for timing) on the proxy, never on the binding beneath: the
// meter always calls the binding's own methods, so the app's wrappers and
// the meter's stack instead of calling each other forever.
const meterProxy = (target, get) => {
  const own = new Map();
  return new Proxy(target, {
    get(t, k) { return own.has(k) ? own.get(k) : get(t, k); },
    set(t, k, v) { own.set(k, v); return true; },
    defineProperty(t, k, d) { own.set(k, "value" in d ? d.value : d.get?.call(target)); return true; },
    deleteProperty(t, k) { return own.delete(k) || true; },
  });
};
const d1Result = (r) => { count("d1_queries"); count("d1_rows_read", r?.meta?.rows_read ?? 0); count("d1_rows_written", r?.meta?.rows_written ?? 0); return r; };
function meterStmt(s, tick) {
  const p = meterProxy(s, (t, k) => {
    if (k === "bind") return (...a) => meterStmt(t.bind(...a), tick);
    if (k === "all" || k === "run") return async (...a) => { const r = d1Result(await t[k](...a)); tick(); return r; };
    if (k === "raw") return async (...a) => { const r = await t.raw(...a); count("d1_queries"); count("d1_rows_read", Array.isArray(r) ? r.length : 0); tick(); return r; };
    if (k === "first") return async (...a) => { const r = await t.first(...a); count("d1_queries"); count("d1_rows_read", r == null ? 0 : 1); tick(); return r; };
    return pass(t, k);
  });
  unwrapped.set(p, s);
  return p;
}
function meterD1(db, tick) {
  return meterProxy(db, (t, k) => {
    if (k === "prepare") return (sql) => meterStmt(t.prepare(sql), tick);
    if (k === "batch") return async (list, ...a) => { const out = await t.batch(list.map((s) => unwrapped.get(s) ?? s), ...a); for (const r of out ?? []) d1Result(r); tick(); return out; };
    if (k === "exec") return async (...a) => { const out = await t.exec(...a); count("d1_queries", out?.count ?? 1); tick(); return out; };
    if (k === "withSession") return (...a) => meterD1(t.withSession(...a), tick);
    return pass(t, k);
  });
}
function meterKV(kv, tick) {
  const ops = { get: "kv_reads", getWithMetadata: "kv_reads", put: "kv_writes", delete: "kv_deletes", list: "kv_lists" };
  return meterProxy(kv, (t, k) => {
    if (!ops[k]) return pass(t, k);
    return async (...a) => { const r = await t[k](...a); count(ops[k], Array.isArray(a[0]) ? a[0].length : 1); tick(); return r; };
  });
}
function meterUpload(u, tick) {
  return meterProxy(u, (t, k) => {
    if (k === "uploadPart" || k === "complete" || k === "abort") return async (...a) => { const r = await t[k](...a); count("r2_class_a"); tick(); return r; };
    return pass(t, k);
  });
}
function meterR2(b, tick) {
  return meterProxy(b, (t, k) => {
    if (k === "resumeMultipartUpload") return (...a) => meterUpload(t.resumeMultipartUpload(...a), tick);
    if (!R2_CLASS_A.has(k) && !R2_CLASS_B.has(k)) return pass(t, k);
    return async (...a) => {
      const r = await t[k](...a);
      count(R2_CLASS_A.has(k) ? "r2_class_a" : "r2_class_b"); tick();
      return k === "createMultipartUpload" ? meterUpload(r, tick) : r;
    };
  });
}
const meters = { d1: meterD1, kv: meterKV, r2: meterR2 };
export function meterEnv(env, ctx) {
  const raw = env?.[METER];
  if (!raw) return env;
  if (raw !== meterRaw) { try { meterCfg = JSON.parse(raw); } catch { meterCfg = null; } meterRaw = raw; }
  const cfg = meterCfg;
  if (!cfg?.bindings || !cfg.url) return env;
  const tick = () => flush(cfg, ctx);
  const made = new Map();
  return new Proxy(env, { get(t, k) {
    const v = Reflect.get(t, k);
    const kind = typeof k === "string" ? cfg.bindings[k] : undefined;
    if (!kind || !v || !meters[kind]) return v;
    if (!made.has(k)) made.set(k, meters[kind](v, tick));
    return made.get(k);
  } });
}
// wrapDefault puts the door in front of the app's default export, and the
// meter (if any) in its env.
export const wrapDefault = (D) => typeof D === "function"
  ? class extends D {
      constructor(ctx, env) { super(ctx, meterEnv(env, ctx)); this[STATE] = env; }
      async fetch(request) {
        return (await workerDoor(request, this[STATE])) ?? super.fetch(request);
      }
    }
  : (() => {
      // Each handler (fetch, scheduled, queue, ...) gets the metered env.
      const h = {};
      for (const k of Object.keys(D ?? {})) {
        h[k] = typeof D[k] === "function" ? (a, env, ctx, ...rest) => D[k].call(D, a, meterEnv(env, ctx), ctx, ...rest) : D[k];
      }
      h.fetch = async (request, env, ctx) => {
        const r = await workerDoor(request, env);
        if (r) return r;
        if (typeof D?.fetch !== "function") return new Response("Not found", { status: 404 });
        return D.fetch(request, meterEnv(env, ctx), ctx);
      };
      return h;
    })();
`
