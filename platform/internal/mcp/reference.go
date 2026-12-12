package mcp

// reference is homeflare_api_reference's answer. {app} is a Worker's name.
const reference = `Homeflare's API. Responses are {"success", "errors", "result"}.

Homeflare (/homeflare/v1):
- Overview: GET /overview, /status, /about, /usage, /disk-usage, /metrics?range=1h|24h|7d|30d
- Workers: GET /apps, /apps/{app}, /apps/{app}/runtime, /apps/{app}/source, /apps/{app}/vars, /apps/{app}/domains
  POST /apps/{app}/{action} (start | stop | restart | archive | unarchive), POST /apps/{app}/runtime {"runtime": "celld" | "pool:<name>"}, DELETE /apps/{app}
  PUT|DELETE /apps/{app}/vars/{name} {"value": "..."}
- Deployments: POST /apps/{app}/deployments/{id}/rollback
- Builds (git): GET /builds, /apps/{app}/builds, /apps/{app}/builds/{id}, /apps/{app}/builds/{id}/log
  POST /apps/{app}/builds (builds the production branch's head), POST /apps/{app}/builds/{id}/cancel
  GET|PUT|DELETE /apps/{app}/git, GET /git/accounts, /git/accounts/{id}/repos
- Logs: GET /logs, /apps/{app}/logs, /services/{name}/logs. Query: limit, offset, before (ms), since (ms), q (text),
  outcome (ok,exception,...), level (log,warn,error), type (fetch,scheduled,queue,alarm), status (500,4xx), method, min_ms,
  where=field=value (repeatable). GET .../logs/stats for counts.
- Metrics and issues: GET /apps/{app}/metrics?range=24h, /apps/{app}/issues, PUT /apps/{app}/issues/{id} {"status": "active" | "resolved" | "ignored"}
- Durable Objects: GET /apps/{app}/durable-objects/{class}/counts, /apps/{app}/durable-objects/{class}/kv,
  /apps/{app}/durable-objects-invocations, POST /apps/{app}/durable-objects/{class}/query?id=... (or ?name=) {"sql": "...", "limit": 100}
- Pools (workerd): GET /pools, POST /pools, DELETE /pools/{pool}. GET /apps/{app}/convert (celld to workerd check)
- Domains and routing: PUT|DELETE /domains/{hostname}, GET /rules, POST /rules, PUT|DELETE /rules/{id}, GET /zones
- DNS: GET /dns, /dns/zones/{zone}, /dns/lookup?name=..., POST /dns/zones/{zone}/records, PUT|DELETE /dns/zones/{zone}/records/{id}
- Services (proxied hosts): GET /services, /services/{name}/metrics, /services/{name}/issues, PUT|DELETE /services/{name}
- Processes: GET /processes, /processes/{kind}/{name}/resources, /processes/{kind}/{name}/logs, /processes/{kind}/{name}/inspect
- Storage: GET /storage, /storage/{app}/list, /s3/buckets, /s3/buckets/{bucket}/objects, /s3/keys
- Queues: GET /queues, /queues/{name}, /queues/{name}/messages, POST /queues/{name}/{action} (pause | resume | purge | redrive)
- Containers: GET /containers, POST /containers/{name}/{action}
- Workers AI: GET /ai, POST /ai/try {"model": "...", "inputs": {...}}. Browser Rendering: GET /browser. Media: GET /media

Cloudflare-compatible (/client/v4/accounts/{account_id}, same shapes as Cloudflare's API):
- Workers: GET /workers/scripts, /workers/scripts/{name}/settings, /workers/scripts/{name}/versions, /workers/scripts/{name}/deployments,
  /workers/scripts/{name}/schedules, /workers/scripts/{name}/secrets, PUT /workers/scripts/{name}/secrets {"name","text","type":"secret_text"}
- D1: GET /d1/database, /d1/database/{id}, POST /d1/database/{id}/query {"sql": "...", "params": [...]}
- R2: GET /r2/buckets, /r2/buckets/{bucket}/objects?prefix=&delimiter=/, GET|PUT|DELETE /r2/buckets/{bucket}/objects/{key}
- KV: GET /storage/kv/namespaces, /storage/kv/namespaces/{ns}/keys, GET|PUT|DELETE /storage/kv/namespaces/{ns}/values/{key}
- Queues: GET /queues, /queues/{id}, /queues/{id}/consumers
- Workflows: GET /workflows, /workflows/{name}. Durable Objects: GET /workers/durable_objects/namespaces, .../{id}/objects
- Secrets Store: GET /secrets_store/stores, /secrets_store/stores/{id}/secrets
- Tokens: GET /client/v4/user/tokens, /client/v4/user/tokens/verify
`
