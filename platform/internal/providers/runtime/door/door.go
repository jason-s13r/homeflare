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
	fmt.Fprintf(&b, "import { STATE, objectDoor, wrapDefault } from %s;\n", jsString("./"+LibName))
	b.WriteString("export default wrapDefault(app.default);\n")
	for _, c := range classes {
		fmt.Fprintf(&b, "export class %s extends app.%s {\n", c, c)
		b.WriteString("  constructor(ctx, env) { super(ctx, env); this[STATE] = { ctx, env }; }\n")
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

async function importObject(ctx, dump) {
  const st = ctx.storage;
  await st.deleteAll();
  await st.deleteAlarm();
  const counts = { tables: 0, rows: 0, kv: 0 };
  const objects = dump.tables ?? [];
  if (objects.length) {
    const sql = st.sql;
    const later = [];
    for (const o of objects) {
      if (o.type !== "table") { later.push(o); continue; }
      sql.exec(o.sql);
      counts.tables++;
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
    if (op === "export") return Response.json(await exportObject(state.ctx));
    if (op === "kv") return Response.json(await listObject(state.ctx, new URL(request.url)));
    if (op === "query" && request.method === "POST") {
      const r = queryObject(state.ctx, await request.json());
      return Response.json(r, { status: r.error ? 400 : 200 });
    }
    if (op === "import" && request.method === "POST") {
      const counts = await importObject(state.ctx, await request.json());
      // The object's code read its storage when it started, before the
      // import: start it again, on the imported data, at its next request.
      setTimeout(() => state.ctx.abort?.("Homeflare imported this object's data"), 0);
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

const bound = (o) => {
  const h = {};
  for (const k of Object.keys(o ?? {})) h[k] = typeof o[k] === "function" ? o[k].bind(o) : o[k];
  return h;
};
// wrapDefault puts the door in front of the app's default export.
export const wrapDefault = (D) => typeof D === "function"
  ? class extends D {
      async fetch(request) {
        return (await workerDoor(request, this.env)) ?? super.fetch(request);
      }
    }
  : {
      ...bound(D),
      async fetch(request, env, ctx) {
        const r = await workerDoor(request, env);
        if (r) return r;
        if (typeof D?.fetch !== "function") return new Response("Not found", { status: 404 });
        return D.fetch(request, env, ctx);
      },
    };
`
