// Imports what migrate-celld.sh read from a celld fleet bucket into the
// workerd pool an app runs in, through Homeflare's API:
//   node migrate-celld.mjs APP DIR [--replace] [--dry-run] [--by-id]
// DIR holds cells/<Class>:<id>.sqlite (celld cell export), r2/ (the bucket's
// r2/ prefix) and r2.json (its listing with metadata).
import { DatabaseSync } from "node:sqlite";
import { existsSync, readFileSync, readdirSync } from "node:fs";
import { join } from "node:path";
import v8 from "node:v8";

const [app, dir, ...flags] = process.argv.slice(2);
const replace = flags.includes("--replace"), dryRun = flags.includes("--dry-run");
// --by-id: the Worker was converted and keeps celld's namespace keys, so its
// objects keep their IDs. Otherwise objects go by their idFromName name.
const byId = flags.includes("--by-id");
const base = process.env.HOMEFLARE_API, token = process.env.CLOUDFLARE_API_TOKEN;
if (!app || !dir || !base || !token) {
  console.error("usage: HOMEFLARE_API=… CLOUDFLARE_API_TOKEN=… node migrate-celld.mjs APP DIR [--replace] [--dry-run]");
  process.exit(2);
}

async function call(method, path, body, headers = {}) {
  const res = await fetch(base + path, {
    method,
    headers: { authorization: "Bearer " + token, ...(typeof body === "string" ? { "content-type": "application/json" } : {}), ...headers },
    body,
  });
  const text = await res.text();
  let json;
  try { json = JSON.parse(text); } catch { json = undefined; }
  if (!res.ok) {
    const msg = json?.errors?.[0]?.message ?? json?.error ?? text.slice(0, 300);
    throw new Error(`${method} ${path}: HTTP ${res.status}: ${msg}`);
  }
  return json?.result !== undefined && json?.success !== undefined ? json.result : json;
}

// Values celld stored with storage.put are V8-serialized, as workerd's are;
// they cross the door tagged the way the door reads them.
const b64 = (b) => Buffer.from(b).toString("base64");
const enc = (v) => {
  if (v === null || typeof v === "string" || typeof v === "boolean") return v;
  if (typeof v === "number") return Number.isFinite(v) ? v : { $t: "number", v: String(v) };
  if (v === undefined) return { $t: "undefined" };
  if (typeof v === "bigint") return { $t: "bigint", v: String(v) };
  if (Array.isArray(v)) return { $t: "array", v: v.map(enc) };
  if (v instanceof Date) return { $t: "date", v: v.getTime() };
  if (v instanceof ArrayBuffer) return { $t: "buffer", v: b64(new Uint8Array(v)) };
  if (ArrayBuffer.isView(v)) return { $t: "bytes", c: v.constructor.name === "Buffer" ? "Uint8Array" : v.constructor.name, v: b64(new Uint8Array(v.buffer, v.byteOffset, v.byteLength)) };
  if (v instanceof Map) return { $t: "map", v: [...v].map(([k, x]) => [enc(k), enc(x)]) };
  if (v instanceof Set) return { $t: "set", v: [...v].map(enc) };
  if (v instanceof RegExp) return { $t: "regexp", v: v.source, f: v.flags };
  if (v instanceof Error) return { $t: "error", n: v.name, v: v.message };
  return { $t: "object", v: Object.fromEntries(Object.entries(v).map(([k, x]) => [k, enc(x)])) };
};
const sqlOut = (v) => v instanceof Uint8Array ? { $b: b64(v) } : typeof v === "bigint" ? Number(v) : v;

// A cell's own schema: not celld's tables, Litestream's or SQLite's.
const own = (db) => db.prepare(
  `SELECT type, name, sql FROM sqlite_master WHERE sql IS NOT NULL
     AND name NOT LIKE '\\_cf\\_%' ESCAPE '\\' AND name NOT LIKE '\\_litestream%' ESCAPE '\\' AND name NOT LIKE 'sqlite\\_%' ESCAPE '\\'
   ORDER BY CASE type WHEN 'table' THEN 0 WHEN 'index' THEN 1 ELSE 2 END, rowid`).all();

const literal = (v) => {
  if (v === null || v === undefined) return "NULL";
  if (typeof v === "number" || typeof v === "bigint") return String(v);
  if (v instanceof Uint8Array) return "X'" + Buffer.from(v).toString("hex") + "'";
  return "'" + String(v).replaceAll("'", "''") + "'";
};

// D1's limit on one query's SQL text is 100,000 bytes; leave room for
// the PRAGMA a batch starts with.
const SQL_MAX = 90_000;
const bytes = (s) => Buffer.byteLength(s);

// A row too large for one statement: insert it with its large values
// empty, then append them a piece at a time.
const bigRow = (table, columns, head, row) => async (query) => {
  const q = `"${table.replaceAll('"', '""')}"`;
  const big = (v) => (v instanceof Uint8Array || typeof v === "string") && bytes(literal(v)) > 8_000;
  const first = row.map((v) => (!big(v) ? literal(v) : v instanceof Uint8Array ? "X''" : "''"));
  const sql = head + "(" + first.join(", ") + ") RETURNING rowid AS __rowid";
  if (bytes(sql) > SQL_MAX) throw new Error(`${table}: a row with too many columns to fit one statement`);
  const id = (await query(sql))[0].results?.[0]?.__rowid;
  if (id === undefined) throw new Error(`${table}: no rowid for a large row (a WITHOUT ROWID table?)`);
  for (const [i, v] of row.entries()) {
    if (!big(v)) continue;
    const col = `"${columns[i].replaceAll('"', '""')}"`;
    if (v instanceof Uint8Array) {
      for (let at = 0; at < v.length; at += 40_000) {
        const hex = Buffer.from(v.subarray(at, at + 40_000)).toString("hex");
        await query(`UPDATE ${q} SET ${col} = CAST(${col} || X'${hex}' AS BLOB) WHERE rowid = ${id}`);
      }
    } else {
      for (let at = 0; at < v.length;) {
        let end = Math.min(at + 20_000, v.length);
        if (end < v.length && /[\ud800-\udbff]/.test(v[end - 1])) end--; // keep a surrogate pair whole
        await query(`UPDATE ${q} SET ${col} = ${col} || ${literal(v.slice(at, end))} WHERE rowid = ${id}`);
        at = end;
      }
    }
  }
};

const summary = [];
const note = (line) => { console.log(line); summary.push(line); };

const appView = await call("GET", `/homeflare/v1/apps/${encodeURIComponent(app)}`);
const poolName = appView.pool;
if (!poolName) throw new Error(`${app} isn't in a pool: set its runtime to pool (or pool:<name>) first`);
const pool = (await call("GET", "/homeflare/v1/pools")).find((p) => p.name === poolName);
if (!pool) throw new Error(`no pool ${poolName}`);
const account = `/client/v4/accounts/${pool.id}`;
console.log(`${app} is in pool ${poolName}${dryRun ? " (dry run: nothing is written)" : ""}`);

// D1 databases: the cell's name is the database id, the same on Homeflare.
// Whether Homeflare knows the resource at path (in the pool): a cell can
// outlive its database or namespace in the fleet bucket.
async function known(path) {
  const res = await fetch(base + path, { headers: { authorization: "Bearer " + token } });
  await res.body?.cancel();
  if (res.status === 404) return false;
  if (!res.ok) throw new Error(`GET ${path}: HTTP ${res.status}`);
  return true;
}

async function d1(id, file) {
  if (!(await known(`${account}/d1/database/${id}`))) {
    note(`D1 ${id}: skipped, no such database (the cell outlived it)`);
    return;
  }
  const query = (sql) => call("POST", `${account}/d1/database/${id}/query`, JSON.stringify({ sql }));
  const db = new DatabaseSync(file, { readOnly: true });
  const objects = own(db);
  const tables = objects.filter((o) => o.type === "table");
  const there = ((await query("SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE '\\_cf\\_%' ESCAPE '\\' AND name NOT LIKE 'sqlite\\_%' ESCAPE '\\' ORDER BY rowid"))[0].results ?? []).map((r) => r.name);
  let held = 0;
  for (const t of there) held += Number((await query(`SELECT count(*) AS n FROM "${t.replaceAll('"', '""')}"`))[0].results?.[0]?.n ?? 0);
  if (held && !replace) {
    note(`D1 ${id}: skipped, it already holds ${held} rows in ${there.join(", ")} (--replace to overwrite)`);
    db.close();
    return;
  }
  // Triggers and views first: once a table they name is gone, SQLite
  // refuses any further change to the schema.
  const deps = ((await query("SELECT type, name FROM sqlite_master WHERE type IN ('trigger', 'view') AND name NOT LIKE '\\_cf\\_%' ESCAPE '\\'"))[0].results ?? []);
  const statements = [
    ...deps.map((d) => `DROP ${d.type.toUpperCase()} IF EXISTS "${d.name.replaceAll('"', '""')}"`),
    // Newest first: a table referring to another by foreign key was made
    // after it, and must go first.
    ...[...there].reverse().map((t) => `DROP TABLE IF EXISTS "${t.replaceAll('"', '""')}"`),
  ];
  // Every table before any row: a column added later may refer by foreign
  // key to a table made after its own.
  for (const t of tables) statements.push(t.sql);
  let rows = 0;
  for (const t of tables) {
    const { columns, rows: rs } = (() => {
      const st = db.prepare(`SELECT * FROM "${t.name.replaceAll('"', '""')}"`);
      st.setReturnArrays?.(true);
      const columns = st.columns().map((c) => c.name);
      return { columns, rows: st.all().map((r) => (Array.isArray(r) ? r : columns.map((c) => r[c]))) };
    })();
    const head = `INSERT INTO "${t.name.replaceAll('"', '""')}" (${columns.map((c) => `"${c.replaceAll('"', '""')}"`).join(", ")}) VALUES `;
    for (const r of rs) {
      const s = head + "(" + r.map(literal).join(", ") + ")";
      statements.push(bytes(s) <= SQL_MAX ? s : bigRow(t.name, columns, head, r));
    }
    rows += rs.length;
  }
  for (const o of objects) if (o.type !== "table") statements.push(o.sql);
  db.close();
  if (!dryRun) {
    // D1 refuses SQL text over 100,000 bytes, the whole of one query.
    let batch = [], size = 0;
    const flush = async () => {
      if (batch.length) await query(["PRAGMA defer_foreign_keys = true", ...batch].join(";\n"));
      batch = [], size = 0;
    };
    for (const s of statements) {
      if (typeof s === "function") { await flush(); await s(query); continue; }
      const n = bytes(s) + 2;
      if (batch.length && (batch.length >= 200 || size + n > SQL_MAX)) await flush();
      batch.push(s), size += n;
    }
    await flush();
  }
  note(`D1 ${id}: ${tables.length} tables, ${rows} rows${held ? " (replaced " + held + " rows)" : ""}`);
}

// KV values celld kept apart from the namespace's cell (large ones), under
// kv/ of the fleet bucket: DIR/kv holds them when it was copied, by digest.
const kvBlobs = new Map();
const walk = (d) => {
  if (!existsSync(d)) return;
  for (const e of readdirSync(d, { withFileTypes: true })) {
    const p = join(d, e.name);
    if (e.isDirectory()) walk(p);
    else kvBlobs.set(e.name, p);
  }
};
walk(join(dir, "kv"));

// A KV namespace: celld shards one into cells named <namespace id>/<shard>,
// each holding its keys in __kv.
async function kvNamespace(scope, file) {
  const db = new DatabaseSync(file, { readOnly: true });
  let id, rows;
  try {
    id = db.prepare("SELECT actor_name FROM _cf_METADATA WHERE scope = ?").get(scope)?.actor_name?.split("/")[0];
    const has = db.prepare("SELECT 1 FROM sqlite_master WHERE name = '__kv'").get();
    rows = has ? db.prepare("SELECT name, value, blob_id, metadata, expires_at FROM __kv").all() : [];
  } finally {
    db.close();
  }
  if (!id) {
    note(`${scope}: skipped, a KV namespace without its id`);
    return;
  }
  if (!(await known(`${account}/storage/kv/namespaces/${id}`))) {
    note(`KV ${id}: skipped, no such namespace (the cell outlived it)`);
    return;
  }
  const now = Date.now();
  const puts = [];
  for (const r of rows) {
    if (r.expires_at !== null && Number(r.expires_at) <= now) continue;
    let value = r.value;
    if (r.blob_id !== null && r.blob_id !== undefined) {
      const path = kvBlobs.get(String(r.blob_id).split(":").pop());
      if (!path) throw new Error(`KV ${id}: the value of ${r.name} is kept apart (${r.blob_id}) and wasn't copied`);
      value = readFileSync(path);
    }
    const put = { key: r.name, value: b64(value ?? new Uint8Array()), base64: true };
    if (r.metadata) put.metadata = JSON.parse(r.metadata);
    if (r.expires_at !== null) put.expiration = Math.ceil(Number(r.expires_at) / 1000);
    puts.push(put);
  }
  if (!dryRun) {
    for (let i = 0; i < puts.length; i += 1000) {
      await call("PUT", `${account}/storage/kv/namespaces/${id}/bulk`, JSON.stringify(puts.slice(i, i + 1000)));
    }
  }
  note(`KV ${id} (${scope.slice(scope.indexOf(":") + 1, scope.indexOf(":") + 9)}): ${puts.length} keys`);
}

// A Durable Object: through the app's door, by its celld ID (a converted
// Worker's classes keep celld's namespace keys, so the ID is the same in the
// pool), in pieces of about PIECE bytes, so an object of any size fits.
const PIECE = 8 * 1024 * 1024;
async function durableObject(cls, scope, file) {
  const id = scope.slice(scope.indexOf(":") + 1);
  const path = `/homeflare/v1/apps/${encodeURIComponent(app)}/durable-objects/${encodeURIComponent(cls)}`;
  const db = new DatabaseSync(file, { readOnly: true });
  try {
    const name = db.prepare("SELECT actor_name FROM _cf_METADATA WHERE scope = ?").get(scope)?.actor_name ?? null;
    const label = `${cls} ${name ?? id.slice(0, 12) + "…"}`;
    if (!byId && name === null) {
      note(`${label}: skipped, it has no name (made with newUniqueId; only a converted Worker keeps its IDs)`);
      return;
    }
    const q = byId ? "?id=" + encodeURIComponent(id) : "?name=" + encodeURIComponent(name);
    const objects = own(db);
    const tables = objects.filter((o) => o.type === "table" && !/^CREATE\s+VIRTUAL/i.test(o.sql));
    const kv = db.prepare("SELECT k, v FROM _cf_KV WHERE scope = ? ORDER BY k").all(scope)
      .map(({ k, v }) => [k, enc(v8.deserialize(Buffer.from(v)))]);
    const alarmRow = db.prepare("SELECT at_ms FROM _cf_ALARM WHERE scope = ?").get(scope);
    const alarm = alarmRow ? Number(alarmRow.at_ms) : null;
    let want = 0;
    for (const t of tables) want += Number(db.prepare(`SELECT count(*) AS n FROM "${t.name.replaceAll('"', '""')}"`).get().n);
    if (!replace) {
      const c = await call("GET", path + "/counts" + q);
      if (c.rows || c.kv) {
        note(`${label}: skipped, it already holds ${c.rows} rows and ${c.kv} keys (--replace to overwrite)`);
        return;
      }
    }
    if (!dryRun) {
      const send = (piece) => call("POST", path + "/import" + q, JSON.stringify(piece));
      // First the tables (without indexes or triggers), replacing all.
      await send({ tables: tables.map((t) => ({ type: "table", name: t.name, sql: t.sql })), kv: [], more: true });
      // Then keys and rows, appended.
      let piece = [], size = 0;
      for (const kvp of kv) {
        const n = JSON.stringify(kvp).length;
        if (piece.length && size + n > PIECE) { await send({ append: true, more: true, kv: piece }); piece = [], size = 0; }
        piece.push(kvp), size += n;
      }
      if (piece.length) await send({ append: true, more: true, kv: piece });
      for (const t of tables) {
        const st = db.prepare(`SELECT * FROM "${t.name.replaceAll('"', '""')}"`);
        st.setReturnArrays?.(true);
        const columns = st.columns().map((c) => c.name);
        let rows = [], size = 0;
        let sent = 0;
        const flush = async () => {
          await send({ append: true, more: true, tables: [{ type: "table", name: t.name, columns, rows }] });
          sent += rows.length;
          // Progress, not a result: lines starting "… " stay out of the job's log.
          console.log(`… ${label}: ${t.name}, ${sent} rows`);
        };
        for (const r of st.iterate()) {
          const row = (Array.isArray(r) ? r : columns.map((c) => r[c])).map(sqlOut);
          const n = JSON.stringify(row).length;
          if (rows.length && size + n > PIECE) { await flush(); rows = [], size = 0; }
          rows.push(row), size += n;
        }
        if (rows.length) await flush();
      }
      // Last, indexes, triggers and views, and the alarm.
      await send({ append: true, tables: objects.filter((o) => o.type !== "table"), alarm });
      const back = await call("GET", path + "/counts" + q);
      if (back.rows !== want || back.kv !== kv.length) {
        throw new Error(`${label}: imported ${want} rows and ${kv.length} keys, but it holds ${back.rows} and ${back.kv}`);
      }
    }
    note(`${label}: ${tables.length} tables, ${want} rows, ${kv.length} keys${alarm ? ", alarm " + new Date(alarm).toISOString() : ""}`);
  } finally {
    db.close();
  }
}

const cells = readdirSync(join(dir, "cells")).filter((f) => f.endsWith(".sqlite")).sort();
for (const f of cells) {
  const scope = f.slice(0, -".sqlite".length);
  const [cls] = scope.split(":");
  const file = join(dir, "cells", f);
  if (cls === "__D1Database") {
    const db = new DatabaseSync(file, { readOnly: true });
    const id = db.prepare("SELECT actor_name FROM _cf_METADATA WHERE scope = ?").get(scope)?.actor_name;
    db.close();
    if (!id) note(`${scope}: skipped, a D1 database without its id`);
    else await d1(id, file);
  } else if (cls === "__KvNamespace") {
    await kvNamespace(scope, file);
  } else if (cls.startsWith("__") || cls.startsWith(".")) {
    note(`${scope}: skipped, celld's own ${cls} isn't carried over by this script`);
  } else {
    await durableObject(cls, scope, file);
  }
}

// R2: each object with its HTTP and custom metadata (celld keeps both in
// its celld-r2 metadata).
// Without r2.json (the platform's convert copies R2 itself), no R2 here.
const objects = existsSync(join(dir, "r2.json")) ? JSON.parse(readFileSync(join(dir, "r2.json"), "utf8")) : [];
for (const o of objects) {
  const [bucket, ...rest] = o.Path.split("/");
  const key = rest.join("/");
  const meta = o.Metadata ?? {};
  let celld = {};
  try { celld = JSON.parse(meta["celld-r2"] ?? "{}"); } catch {}
  const http = celld.http ?? {};
  const headers = {
    "content-type": http.contentType ?? meta["content-type"] ?? "application/octet-stream",
    ...(http.contentEncoding ?? meta["content-encoding"] ? { "content-encoding": http.contentEncoding ?? meta["content-encoding"] } : {}),
    ...(http.contentLanguage ? { "content-language": http.contentLanguage } : {}),
    ...(http.contentDisposition ? { "content-disposition": http.contentDisposition } : {}),
    ...(http.cacheControl ? { "cache-control": http.cacheControl } : {}),
  };
  for (const [k, v] of Object.entries(celld.custom ?? {})) headers["x-amz-meta-" + k] = v;
  const url = `${account}/r2/buckets/${encodeURIComponent(bucket)}/objects/${key.split("/").map(encodeURIComponent).join("/")}`;
  if (!replace) {
    const res = await fetch(base + url, { method: "GET", headers: { authorization: "Bearer " + token } });
    if (res.ok) {
      await res.body?.cancel();
      note(`R2 ${bucket}/${key}: skipped, it exists (--replace to overwrite)`);
      continue;
    }
  }
  if (!dryRun) await call("PUT", url, readFileSync(join(dir, "r2", o.Path)), headers);
  note(`R2 ${bucket}/${key}: ${o.Size} bytes`);
}

console.log(`\n${summary.length} items: ${dryRun ? "dry run, nothing written" : "done"}`);
