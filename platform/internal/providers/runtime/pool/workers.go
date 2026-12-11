package pool

// The Workers Homeflare adds to every pool's base config.

// routerJS sends each request to its app: Caddy names it in X-Homeflare-App.
const routerJS = `// Written by the Homeflare platform.
export default {
  async fetch(request, env) {
    const app = request.headers.get("x-homeflare-app") ?? "";
    const binding = env.ROUTES[app];
    if (!binding) {
      return new Response("No Worker " + JSON.stringify(app) + " in this pool\n", { status: 404 });
    }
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
          return Response.json({ objects: r.objects.map(r2Object), cursor: r.truncated ? r.cursor : "" });
        }
        if (op === "head") {
          const o = await r2.head(key);
          return o ? Response.json(r2Object(o)) : new Response("not found", { status: 404 });
        }
        if (op === "get") {
          const o = await r2.get(key);
          return o ? new Response(o.body) : new Response("not found", { status: 404 });
        }
        if (op === "put" && request.method === "PUT") {
          const h = request.headers, meta = h.get("x-custom-metadata");
          const httpMetadata = {};
          for (const [k, n] of [["contentType", "content-type"], ["contentLanguage", "content-language"], ["contentDisposition", "content-disposition"], ["contentEncoding", "x-object-encoding"], ["cacheControl", "cache-control"]]) {
            if (h.get(n)) httpMetadata[k] = h.get(n);
          }
          const len = Number(h.get("content-length") ?? 0);
          const body = len > 0 ? request.body.pipeThrough(new FixedLengthStream(len)) : await request.arrayBuffer();
          await r2.put(key, body, { httpMetadata, customMetadata: meta ? JSON.parse(meta) : undefined });
          return new Response(null, { status: 204 });
        }
        if (op === "delete" && request.method === "POST") {
          await r2.delete((await request.json()).keys);
          return new Response(null, { status: 204 });
        }
      }
      if (kind === "ready") return new Response("ok");
    } catch (e) {
      return Response.json({ error: String(e?.message ?? e) }, { status: e?.status ?? 500 });
    }
    return Response.json({ error: "not found" }, { status: 404 });
  },
};
`
