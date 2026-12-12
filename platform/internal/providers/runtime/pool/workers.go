package pool

// The Workers Homeflare adds to every pool's base config.

// routerJS sends each request to its app: Caddy names it in X-Homeflare-App.
const routerJS = `// Written by the Homeflare platform.
export default {
  async fetch(request, env, ctx) {
    const app = request.headers.get("x-homeflare-app") ?? "";
    const binding = env.ROUTES[app];
    if (!binding) {
      return new Response("No Worker " + JSON.stringify(app) + " in this pool\n", { status: 404 });
    }
    ctx.waitUntil(env.SINK.add(app, { requests: 1 }));
    const headers = new Headers(request.headers);
    headers.delete("x-homeflare-app");
    return env[binding].fetch(new Request(request, { headers }));
  },
};
`

// tailJS posts each app's trace events (requests, logs, exceptions) to the
// platform's telemetry. Each app's tail binding names the app in its props.
const tailJS = `// Written by the Homeflare platform.
import { WorkerEntrypoint } from "cloudflare:workers";
export default class extends WorkerEntrypoint {
  async tail(events) {
    const app = this.ctx.props?.app;
    const token = app && this.env.TOKENS[app];
    if (!this.env.URL || !token || !this.env.PLATFORM) return;
    try {
      await this.env.PLATFORM.fetch(this.env.URL + "/" + encodeURIComponent(app), {
        method: "POST",
        headers: { authorization: "Bearer " + token, "content-type": "application/json" },
        body: JSON.stringify(events),
      });
    } catch (e) {
      console.error("homeflare tail: " + (e?.message ?? e));
    }
  }
}
`

// egressJS is every app's globalOutbound: Homeflare's own hostnames go in
// through Caddy, as a request from outside would; anything else goes to the
// public Internet only, never to a private address (the LAN, other pools).
const egressJS = `// Written by the Homeflare platform.
export default {
  async fetch(request, env) {
    const host = new URL(request.url).hostname.toLowerCase();
    if (env.EDGE && env.HOSTS.includes(host)) {
      return env.EDGE.fetch(request);
    }
    return env.PUBLIC.fetch(request);
  },
};
`

// adminJS is the platform's way into the pool's storage: D1 queries (the
// Dashboard's console, wrangler d1 execute, migrations) and R2 objects. It
// listens on the admin port, which only the platform reaches.
const adminJS = `// Written by the Homeflare platform.
// STORES maps the pool's KV namespace ids and R2 bucket names to bindings.
const binding = (env, kind, id) => {
  const name = env.STORES[kind]?.[id];
  if (!name) throw Object.assign(new Error(kind + " " + id + " isn't in this pool"), { status: 404 });
  return env[name];
};
// An upload's content headers and customMetadata, as the platform sends them.
const r2Meta = (h) => {
  const httpMetadata = {}, meta = h.get("x-custom-metadata");
  for (const [k, n] of [["contentType", "content-type"], ["contentLanguage", "content-language"], ["contentDisposition", "content-disposition"], ["contentEncoding", "x-object-encoding"], ["cacheControl", "cache-control"]]) {
    if (h.get(n)) httpMetadata[k] = h.get(n);
  }
  return { httpMetadata, customMetadata: meta ? JSON.parse(meta) : undefined };
};
// A request's body, streamed when its length is known (R2 needs one).
const sized = async (request) => {
  const len = Number(request.headers.get("content-length") ?? 0);
  return len > 0 ? request.body.pipeThrough(new FixedLengthStream(len)) : await request.arrayBuffer();
};
const r2Object = (o) => ({
  key: o.key, size: o.size, etag: o.etag, uploaded: o.uploaded.getTime(),
  http_metadata: o.httpMetadata ? Object.fromEntries(Object.entries(o.httpMetadata).filter(([, v]) => v !== undefined && v !== null).map(([k, v]) => [k, v instanceof Date ? v.toISOString() : String(v)])) : undefined,
  custom_metadata: o.customMetadata,
});
export default {
  async fetch(request, env) {
    const url = new URL(request.url);
    const [kind, id, op, ...rest] = url.pathname.split("/").filter(Boolean).map(decodeURIComponent);
    const key = rest.join("/");
    const q = (k) => url.searchParams.get(k) ?? undefined;
    try {
      // door/<app>/<Class>/<import|export>?name=|id=: the app's door to
      // its Durable Objects (the platform's doorJS in front of its code).
      if (kind === "door" && id && op) {
        const worker = env[env.APPS[id]];
        if (!worker) return Response.json({ error: "No Worker " + JSON.stringify(id) + " in this pool" }, { status: 404 });
        const headers = new Headers({ "x-homeflare-door": env.DOOR, "content-type": "application/json" });
        return worker.fetch(new Request("https://door` + doorPath + `" + encodeURIComponent(op) + "/" + encodeURIComponent(key) + url.search, { method: request.method, headers, body: request.body }));
      }
      if (kind === "d1" && id && request.method === "POST") {
        const db = env.D1.get(env.D1.idFromName(id));
        const body = await request.json();
        if (op === "query") return Response.json(await db.run(body.queries, false));
        if (op === "dump") return Response.json(await db.dump(!!body.noSchema, !!body.noData, ...(body.tables ?? [])));
      }
      if (kind === "kv" && id) {
        const kv = binding(env, "kv", id);
        if (op === "list") {
          const r = await kv.list({ prefix: q("prefix"), cursor: q("cursor"), limit: Number(q("limit") ?? 1000) });
          return Response.json({ keys: r.keys, cursor: r.list_complete ? "" : r.cursor });
        }
        if (op === "get") {
          const r = await kv.getWithMetadata(key, { type: "stream" });
          if (r.value === null) return new Response("not found", { status: 404 });
          return new Response(r.value);
        }
        if (op === "put" && request.method === "POST") {
          for (const p of await request.json()) {
            const value = p.base64 ? Uint8Array.from(atob(p.value), (c) => c.charCodeAt(0)) : p.value;
            await kv.put(p.key, value, { expiration: p.expiration || undefined, expirationTtl: p.expiration_ttl || undefined, metadata: p.metadata ?? undefined });
          }
          return new Response(null, { status: 204 });
        }
        if (op === "delete" && request.method === "POST") {
          for (const k of (await request.json()).keys) await kv.delete(k);
          return new Response(null, { status: 204 });
        }
      }
      if (kind === "r2" && id) {
        const r2 = binding(env, "r2", id);
        if (op === "list") {
          const r = await r2.list({ prefix: q("prefix"), cursor: q("cursor"), startAfter: q("after"), limit: Number(q("limit") ?? 1000), include: ["httpMetadata", "customMetadata"] });
          // The cursor is the page's last key: Homeflare passes it back as
          // startAfter (R2's own cursor isn't a key).
          return Response.json({ objects: r.objects.map(r2Object), cursor: r.truncated && r.objects.length ? r.objects[r.objects.length - 1].key : "" });
        }
        if (op === "head") {
          const o = await r2.head(key);
          return o ? Response.json(r2Object(o)) : new Response("not found", { status: 404 });
        }
        if (op === "get") {
          const offset = q("offset"), length = q("length");
          if (offset !== undefined || length !== undefined) {
            const range = { offset: Number(offset ?? 0) };
            if (length !== undefined) range.length = Number(length);
            const o = await r2.get(key, { range });
            return o ? new Response(o.body, { headers: { "x-homeflare-range": "1" } }) : new Response("not found", { status: 404 });
          }
          const o = await r2.get(key);
          return o ? new Response(o.body) : new Response("not found", { status: 404 });
        }
        if (op === "put" && request.method === "PUT") {
          await r2.put(key, await sized(request), r2Meta(request.headers));
          return new Response(null, { status: 204 });
        }
        // Multipart uploads, whose parts the bucket's store keeps.
        if (op === "uploads" && request.method === "POST") {
          return Response.json({ upload: (await r2.createMultipartUpload(key, r2Meta(request.headers))).uploadId });
        }
        if (op === "part" && request.method === "PUT") {
          const p = await r2.resumeMultipartUpload(key, q("upload")).uploadPart(Number(q("part")), await sized(request));
          return Response.json({ etag: p.etag });
        }
        if (op === "complete" && request.method === "POST") {
          const { parts } = await request.json();
          const o = await r2.resumeMultipartUpload(key, q("upload")).complete(parts.map((p) => ({ partNumber: p.part, etag: p.etag })));
          return Response.json(r2Object(o));
        }
        if (op === "abort" && request.method === "POST") {
          await r2.resumeMultipartUpload(key, q("upload")).abort();
          return new Response(null, { status: 204 });
        }
        if (op === "delete" && request.method === "POST") {
          await r2.delete((await request.json()).keys);
          return new Response(null, { status: 204 });
        }
      }
      if (kind === "meter" && id === "flush") { await env.SINK.flushNow(); return new Response(null, { status: 204 }); }
      if (kind === "ready") return new Response("ok");
    } catch (e) {
      // R2's errors end with their code, as "(10024)".
      const m = /\((\d+)\)\s*$/.exec(String(e?.message ?? ""));
      return Response.json({ error: String(e?.message ?? e), code: m ? Number(m[1]) : undefined }, { status: e?.status ?? 500 });
    }
    return Response.json({ error: "not found" }, { status: 404 });
  },
};
`

// meterJS sits between an app's D1, KV or R2 binding and the storage
// Worker: it forwards every request unchanged and counts it (D1 queries and
// rows, KV reads, writes, deletes and lists, R2 class A and B operations),
// for usage against Cloudflare's tiers. METER names the app and binding;
// counts go to the pool's meter sink.
const meterJS = `// Written by the Homeflare platform.
const R2_CLASS_A = new Set(["put", "list", "copy", "createMultipartUpload", "uploadPart", "completeMultipartUpload", "abortMultipartUpload"]);
const R2_CLASS_B = new Set(["get", "head"]);
async function r2Method(request) {
  const header = request.headers.get("cf-r2-request");
  if (header) { try { return [JSON.parse(header).method, request]; } catch { return ["", request]; } }
  const size = Number(request.headers.get("cf-r2-metadata-size") ?? 0);
  if (!size || !request.body) return ["", request];
  // The operation leads the body: read it from one branch, send the other.
  const [mine, theirs] = request.body.tee();
  const reader = mine.getReader();
  let buf = new Uint8Array(0);
  while (buf.length < size) {
    const { value, done } = await reader.read();
    if (done) break;
    const next = new Uint8Array(buf.length + value.length);
    next.set(buf); next.set(value, buf.length); buf = next;
  }
  reader.cancel().catch(() => {});
  let method = "";
  try { method = JSON.parse(new TextDecoder().decode(buf.subarray(0, size))).method; } catch {}
  return [method, new Request(request, { body: theirs })];
}
export default {
  async fetch(request, env, ctx) {
    const m = env.METER, counts = {};
    if (m.kind === "kv") {
      const op = { GET: new URL(request.url).pathname === "/" ? "kv_lists" : "kv_reads", PUT: "kv_writes", POST: "kv_writes", DELETE: "kv_deletes" }[request.method];
      if (op) counts[op] = 1;
    }
    if (m.kind === "r2") {
      let method;
      [method, request] = await r2Method(request);
      if (R2_CLASS_A.has(method)) counts.r2_class_a = 1;
      else if (R2_CLASS_B.has(method)) counts.r2_class_b = 1;
    }
    const response = await env.TARGET.fetch(request);
    if (m.kind === "d1") {
      counts.d1_queries = 1;
      ctx.waitUntil(response.clone().json().then((body) => {
        for (const r of Array.isArray(body) ? body : [body]) {
          counts.d1_rows_read = (counts.d1_rows_read ?? 0) + (r?.meta?.rows_read ?? 0);
          counts.d1_rows_written = (counts.d1_rows_written ?? 0) + (r?.meta?.rows_written ?? 0);
        }
      }).catch(() => {}).then(() => env.SINK.add(m.app, counts)));
    } else {
      ctx.waitUntil(env.SINK.add(m.app, counts));
    }
    return response;
  },
};
`

// sinkJS adds up the meters' counts in each instance and posts them to the
// platform every few seconds (POST <URL>, the pool's token). Counts in an
// instance that stops before posting are lost: usage is an estimate.
const sinkJS = `// Written by the Homeflare platform.
import { WorkerEntrypoint } from "cloudflare:workers";
let pending = {}, last = Date.now(), flushing = null;
async function flush(env) {
  const body = pending; pending = {}; last = Date.now();
  if (!Object.keys(body).length) return;
  if (!env.URL || !env.PLATFORM) return;
  try {
    const r = await env.PLATFORM.fetch(env.URL, { method: "POST", headers: { authorization: "Bearer " + env.TOKEN, "content-type": "application/json" }, body: JSON.stringify(body) });
    if (!r.ok) throw new Error("HTTP " + r.status);
  } catch (e) {
    // Keep them for the next try.
    for (const [app, c] of Object.entries(body)) for (const [k, v] of Object.entries(c)) add(app, k, v);
  }
}
function add(app, k, v) {
  const c = (pending[app] ??= {});
  c[k] = (c[k] ?? 0) + v;
}
export default class extends WorkerEntrypoint {
  async add(app, counts) {
    for (const [k, v] of Object.entries(counts)) add(app, k, v);
    if (Date.now() - last > 5000 && !flushing) {
      flushing = flush(this.env).finally(() => { flushing = null; });
      this.ctx.waitUntil(flushing);
    }
  }
  async flushNow() { await (flushing ?? flush(this.env)); }
  async fetch() { return new Response("meter sink"); }
}
`
