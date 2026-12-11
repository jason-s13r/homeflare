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
export default {
  async fetch(request, env) {
    const url = new URL(request.url);
    const [kind, id, op, ...rest] = url.pathname.split("/").filter(Boolean).map(decodeURIComponent);
    try {
      if (kind === "d1" && id && request.method === "POST") {
        const db = env.D1.get(env.D1.idFromName(id));
        const body = await request.json();
        if (op === "query") return Response.json(await db.run(body.queries, false));
        if (op === "dump") return Response.json(await db.dump(!!body.noSchema, !!body.noData, ...(body.tables ?? [])));
      }
      if (kind === "r2" && id) {
        // The bucket service's own HTTP API, under <bucket>/.
        const path = [id, op, ...rest].filter((p) => p !== undefined).map(encodeURIComponent).join("/");
        return env.R2.fetch(new Request("http://r2/" + path + url.search, request));
      }
      if (kind === "ready") return new Response("ok");
    } catch (e) {
      return Response.json({ error: String(e?.message ?? e) }, { status: 500 });
    }
    return Response.json({ error: "not found" }, { status: 404 });
  },
};
`
