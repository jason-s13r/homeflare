# Homeflare — Spec (v1)

## What it is
Homeflare runs [celld](https://celld.dev) behind a Cloudflare-compatible API and dashboard, so Wrangler-based projects deploy, route and run on your own hardware with the same ease as Cloudflare.

- Audience: personal use first, plausible as FOSS later.
- Scope v1: everything celld supports — Workers, Durable Objects, KV, Queues, D1, R2, Workflows, Cron Triggers, static assets, Dynamic Workers, and Containers (experimental in celld). Scope grows as celld's does.
- Positioning: self-hosted replacement platform + dashboard. Hybrid with real Cloudflare possible later, not a v1 goal.
- One installation = one home = one account. A second home is a second installation.

## Principles
- Start with the simplest approach that works; use celld's own mechanisms where they exist.
- Keep each integration point configurable so it can be swapped, extended or proxied later: runtime, fleet bucket, telemetry sink, ingress, DNS, reverse proxy, git source, build runner, identity.
- Homeflare stays out of celld's critical path (no proxying the fleet bucket by default).
- celld is isolated behind the runtime provider (`providers/runtime/celld/`). celld is being merged into workerd (announced Oct 2026), so its CLI, flags and bucket layout may change. Pin the celld version.
- Everything ships together as one project; no npm publishing. Container images may go to GHCR later.

## Key constraint: one celld fleet per app
celld runs **one application per fleet**. A fleet is the set of celld nodes sharing one bucket prefix. So Homeflare runs one celld fleet per Worker app:

- Each app's state lives under `<HOMEFLARE_BUCKET>/apps/<app>/` (celld's `--bucket NAME/PREFIX`).
- Each node runs one celld container per app (`homeflare-runtime-<app>`), started from the Quadlet template `homeflare-runtime@.container`.
- Caddy routes `<app>.<HOMEFLARE_DOMAIN>` to `homeflare-runtime-<app>:8080`; new apps need no proxy change.
- Deploys hot-swap: running nodes adopt a new version at their next pointer poll.
- Multi-node later: every node runs `homeflare-runtime-<app>` for every app, and each node's internal listener must be reachable by the other nodes (needs per-app host ports or an overlay; designed when the second node arrives).

Verified locally with celld v0.6.3: two apps in one bucket under different prefixes, each served by its own celld, routed by hostname through Caddy.

## Tech choices
- Platform (control plane): Go. Fits alongside Caddy, cloudflared and Podman; single static binary. Talks to celld through its CLI and bucket (the stable boundary). celld itself is Rust; its internal crates aren't reused because of the workerd merge. Deno ruled out (runtime development ends ~Oct 2027).
- Dashboard: React + Vite + [Kumo](https://github.com/cloudflare/kumo) (`@cloudflare/kumo`, MIT), Cloudflare's own dashboard design system.
- API contract: OpenAPI specs in `api/`; Go and TypeScript types generated from them.
- Containers: rootless Podman 5+ with Quadlet; Compose export for Docker later.
- Branding: Homeflare's own name and logo; no Cloudflare logo/wordmark. Palette (from celld.dev, dark theme): accent `#68c17a`, deep green `#356d45` (white text), background `#131312`, foreground `#efede8`. Light theme TBD.

## Repo layout
```
homeflare/
├─ README.md, SPEC.md, LICENSE
├─ api/                          # OpenAPI: cloudflare.yaml (CF /client/v4 subset) + homeflare.yaml
├─ deploy/
│  ├─ quadlet/                   # homeflare.network, caddy, platform, homeflare-runtime@ template, cloudflared
│  ├─ caddy/                     # Containerfile (Caddy + Cloudflare DNS), Caddyfile, public.caddy
│  ├─ runtime/                   # Containerfile (celld + esbuild)
│  ├─ homeflare.env.example
│  └─ scripts/                   # install, check-bucket, deploy-app
├─ platform/                     # Go module (milestone 2+)
│  ├─ cmd/homeflare-platform/
│  └─ internal/
│     ├─ config/  auth/  store/  builds/  edge/  deploy/  telemetry/
│     ├─ api/cloudflare/         # /client/v4 Cloudflare-compatible routes
│     ├─ api/homeflare/          # /homeflare/... extra routes (nodes, builds, telemetry, settings, login)
│     ├─ wrangler/               # parse wrangler.json/jsonc/toml → Homeflare's Worker model
│     └─ providers/
│        ├─ runtime/  runtime.go + celld/   # incl. celld config conversion
│        ├─ dns/      cloudflare/
│        ├─ ingress/  cloudflared/
│        ├─ proxy/    caddy/
│        ├─ bucket/   s3/
│        ├─ identity/ local/ (oidc later)
│        └─ git/      generic/ (github, forgejo later)
├─ dashboard/                    # React + Kumo + Vite (milestone 2+)
├─ examples/hello-worker/
└─ test/e2e/
```
- No Homeflare CLI for now; the API is the interface.
- `homeflared` is reserved for a possible future Homeflare tunnel endpoint.

## Components
| Piece | Role |
|---|---|
| `homeflare` pod | Groups Caddy, the platform and cloudflared; they share a network namespace and reach each other on localhost. The pod joins the `homeflare` network. App runtimes stay outside it (each celld uses the same ports, and apps keep running while the pod restarts). |
| `homeflare` network | Shared Podman network; Caddy reaches each app by container name |
| homeflare-caddy | TLS (wildcard cert via ACME DNS-01 on Cloudflare), `<app>.<domain>` → `homeflare-runtime-<app>`, `:8000` for tunnel traffic (public hostname → app map) |
| homeflare-runtime@\<app\> | One celld node per app (fleet prefix `apps/<app>`), restarted by systemd without a limit |
| homeflare-cloudflared | Optional public ingress; serves the public custom domains (and any hostnames mapped by hand in `public.caddy`) |
| homeflare-platform (M2+) | Control plane: API, deploys, runtime/edge management, builds, telemetry, state |
| dashboard (M2+) | Web UI; a client of the platform API |
| homeflare-media (optional) | Media Transformations by ffmpeg for `media` bindings (`HOMEFLARE_MEDIA=on`); runtimes reach it at `CELLD_MEDIA_URL` |
| homeflare-peertube-runner (optional) | PeerTube's remote runner for a PeerTube-compatible Worker such as palm (`HOMEFLARE_PEERTUBE_RUNNER_URL`) |

Containers for Worker code (celld Containers, `HOMEFLARE_CONTAINERS=on`) run on the Podman socket in `HOMEFLARE_CONTAINERS_SOCKET`. The original plan was a separate user's socket, isolated from the one that controls Homeflare; see Risks for why it's the same user's for now. Plain containers made in the Dashboard's container manager run on the user's socket, labelled `homeflare.managed=true`.

### Platform manages runtimes (M2+)
- On deploy: `celld deploy` into `apps/<app>`; for a new app, create and start `homeflare-runtime@<app>`.
- On delete: stop/remove the runtime, its routes and DNS; optionally delete `apps/<app>/`.
- Status, logs, restarts, celld upgrades across apps.
- Mechanism: the user's systemd bus (`/run/user/<uid>/bus`) to start/stop Quadlet units (preferred: apps survive platform restarts, start at boot, journald logs), or the Podman socket. Either socket is root-equivalent for that user's containers, which is why the platform is the privileged component.
- Multiple nodes need something local on each node to run `homeflare-runtime@<app>`: the platform on every node, or a small node agent.

## External requirement: fleet bucket
- S3-compatible endpoint + credentials in `homeflare.env` (MinIO fork, R2, S3, Tigris…).
- Must support conditional create/overwrite, read-after-write, ranged reads. `check-bucket.sh` runs `celld diagnose`, which tests this. B2, Hetzner, DO Spaces and Garage fail.
- The bucket holds everything: deployments, cell state (DO/D1/KV/Queues/Workflows), R2 binding data (`r2/<bucket_name>/`), container images, telemetry, leases, peer secret. Bucket credentials = full control.

## Auth
- The platform API closely matches Cloudflare's: one **account** (the installation), **users** (single user initially), **memberships**, and user-owned **API tokens**.
- `/client/v4/...`: Cloudflare-compatible. Auth = `Authorization: Bearer <token>` (what Wrangler's `CLOUDFLARE_API_TOKEN` uses) or a Dashboard session. Includes `/user`, `/user/tokens`, `/user/tokens/verify`, `/user/tokens/permission_groups`, `/accounts`, `/memberships`. Errors use Cloudflare's envelope and codes.
- `/homeflare/...`: extra routes for the Dashboard/admin (nodes, builds, telemetry, settings) and login.
- Tokens: many per user, scoped with a subset of Cloudflare permission group names, optional expiry, shown once, stored hashed, revocable.
- Login: Homeflare's own endpoint (not part of the public API). Any user known to Homeflare can log into the Dashboard. Passkey or password + second factor; OIDC later.
- Not supported: Global API Key. `wrangler login` (OAuth) maybe later; use `CLOUDFLARE_API_TOKEN` meanwhile.
- Bootstrap: one-time setup token in the platform logs creates user 1; a reset command in the platform container covers lockout.
- Internal sockets (celld operator listener, Caddy admin API, Podman/systemd) stay on localhost/private sockets; the platform is the only gatekeeper.

## Feature list
1. Dashboard manages runtimes: deploys, nodes/health (`diagnose`, `/state`), DO instances (`cell list`), queues (info/peek/pause/resume/redrive), D1 (`d1 execute`), KV (get/list), R2 (list/get).
2. Dashboard manages domains, TLS and DNS.
3. Deploy from git: generic webhook (token URL) or polling → Homeflare build runner; or the host's own CI runs `wrangler deploy` against Homeflare.
4. Deployment and build history; versions + rollback.
5. Containers (celld, experimental) on a Podman engine, with optional gVisor/kata; a manager for plain Podman containers.
6. Cloudflare-compatible API usable by Wrangler (deploy, secrets, tail, versions first).
7. Vars and secrets per Worker/environment.
8. Observability: logs, tail, traces, request analytics.
9. Nodes view.
10. Exposure per hostname: internal (default) or public.
11. Auth as above.
12. Fleet bucket backups.
13. Later: GitHub/Forgejo integrations (PR comments, checks, repo picker), branch/commit preview URLs.

## Observability
| Cloudflare feature | Source |
|---|---|
| HTTP analytics | Caddy access logs |
| Worker logs, `console.log`, exceptions, tail | celld OTel logs + spans, joined with Caddy's access log |
| Traces | celld OTel spans (requests, cell events incl. DO alarms, outbound fetch, cell starts) |
| Worker metrics | Derived from spans (celld records no metrics yet) |
| Cron / alarm history | `celld.alarm` spans (cell `.cron:<app>` for crons) |
| Queue / Workflows history | Not named in celld telemetry — investigate |
| Cert status | Caddy |
| Tunnel health | cloudflared metrics |

Done: each runtime exports OTLP/HTTP protobuf to the platform (`CELLD_OTEL=http://homeflare:8787/otlp`, 1s flush, a per-app bearer token derived from the secret key, set in a Quadlet drop-in). celld's spans carry no URL, method or status, so Caddy's `tracing` stamps each request with a W3C trace id (exporter `none`) that celld continues, and Caddy streams its JSON access log to the platform (`output net localhost:8789`). The platform joins access line + entry span + log records by trace id into one event (after 1.2s quiet, at most 6s), stores JSONL per app and day (7-day retention), and fans out to the Logs tab (SSE) and `wrangler tail` (Cloudflare's `/tails` API + a `trace-v1` WebSocket). celld's Parquet sink isn't used (CELLD_OTEL takes one destination). Schema is `v0-unstable`.

## Wrangler handling
- `platform/internal/wrangler/` parses any Wrangler config (JSON, JSONC, TOML) into Homeflare's Worker model.
- `providers/runtime/celld/` converts that model into a config celld accepts:
  - `routes` / custom domains stripped and handed to the `edge` package (Caddy, plus DNS and the tunnel if public).
  - TOML → JSON (celld accepts `wrangler.json`/`.jsonc` only).
  - Secrets merged into `vars` at deploy (celld has no secrets mechanism; values sit in the deployment in the bucket, inside celld's trust boundary).
  - celld vars are strings only: non-string vars are passed as JSON text (with a warning).
  - `version_metadata` becomes Cloudflare's `{id, tag, timestamp}` from Homeflare's version record with celld-homeflare, or a string var holding the deployment ID with upstream celld.
  - Other non-behavioural keys stripped with a warning; unsupported bindings (Workers AI, Vectorize, Hyperdrive, Browser Rendering) fail clearly. `ratelimits` and `send_email` pass to a celld with those features (and `send_email` only with the email relay on); `containers` pass with HOMEFLARE_CONTAINERS=on, keeping the keys celld takes.

## Domains & DNS
- Default domain per app: `<app>.<HOMEFLARE_DOMAIN>` (e.g. `hello.homeflare.1j.nz`), internal by default.
- Wildcard cert via DNS-01 keeps app names out of CT logs.
- LAN resolution without Tailscale: grey-cloud public wildcard `*.<HOMEFLARE_DOMAIN>` → Caddy's LAN IP (check router DNS-rebinding protection), or a local resolver override.
- Custom domains (`edge` package): each hostname belongs to one app and has an exposure.
  - Sources: Wrangler `routes` on deploy (whole hostnames; path and wildcard routes are warned about), the Dashboard, `PUT /homeflare/v1/domains/{hostname}`, or Cloudflare's `/accounts/{id}/workers/domains`.
  - Internal: a Caddy site per hostname (TLS via DNS-01) in `edge/sites.caddy`; a DNS-only A/AAAA record → `HOMEFLARE_EDGE_IP`.
  - Public: a host matcher in `edge/public.caddy` inside the `:8000` site; a proxied CNAME → `<tunnel>.cfargotunnel.com`; the tunnel's remote config (ingress) is replaced with every public hostname → `http://localhost:8000` plus a 404 catch-all.
  - Providers: `proxy/caddy` (writes files, reloads `homeflare-caddy.service` over D-Bus when they change), `dns/cloudflare` (records tagged "Managed by Homeflare"; unmanaged records are conflicts), `ingress/cloudflared` (account and tunnel IDs read from `TUNNEL_TOKEN`).
  - Without `CF_API_TOKEN`, DNS is left to the user and each hostname carries a note. Without a tunnel, hostnames can only be internal.
  - Status per hostname (active / error + message); the platform re-applies all routes at startup.
- Hand-managed public hostnames: add them to the tunnel by hand and map them in `public.caddy`.

## Networking
- Network-agnostic; Tailscale/Headscale/WireGuard/LAN are user choices.
- celld peer traffic is unencrypted: keep internal listeners on a trusted network or overlay.

## Milestones
1. **Bootstrap (this PR):** Quadlet stack (network, Caddy, runtime template, optional cloudflared), check-bucket, deploy-app script, hello-worker at `hello.<domain>`.
2. Platform + Dashboard (in progress): Go platform (runtime/edge/store/auth), Dashboard served by the platform.
   - Done: setup token → user 1 + admin token; Cloudflare-style tokens (create/list/get/delete/verify, permission groups, can't exceed creator); `/user`, `/accounts`, `/memberships`, workers scripts list; `/homeflare/v1/apps` + tarball deploys (Wrangler JSON/JSONC/TOML, `?env=`); celld conversion; starting `homeflare-runtime@<app>` over the user's systemd bus; `api.<domain>` in Caddy.
   - Done (2): Worker secrets (AES-256-GCM, Cloudflare's `/workers/scripts/{name}/secrets`, changes redeploy the current build); stored builds + rollback; password login + session cookie (same-origin check for cookie writes); Dashboard (React + Kumo) served by the platform at `dash.<domain>`: setup, login, Workers list/detail (deployments, rollback, secrets), API tokens.
   - Done (3): custom domains (internal via Caddy + DNS, public via the Cloudflare Tunnel) from routes, the Dashboard's Domains tab and the API.
   - Done (4): `wrangler deploy` — script uploads (`PUT /workers/scripts/{name}`, `POST .../versions` + `.../deployments`) become a generated Wrangler project stored as a build; static assets via Cloudflare's upload-session flow (content-addressed blobs, HS256 session JWTs), including assets-only Workers (no `main_module`, no `main` in the generated config); bindings incl. `inherit`, `keep_vars`, Durable Object migrations (accumulated per app and merged per upload), cron schedules; D1 registry + `/d1/database` API with `query` through `celld d1 execute` on the owning Worker's fleet; R2 bucket registry + `/r2/buckets` API; services/settings/subdomain/workers endpoints Wrangler reads. Tested end to end with Tessera's own deploy (Wrangler 4.148).
   - Done (5): Worker variables (plain text / JSON) as app settings like secrets: API, Dashboard, applied on every deploy over the config's vars; Wrangler uploads set them (merged with `keep_vars`).
   - Done (6): logs and `wrangler tail` (see Observability); Logs tab with search, outcome/level filters and live mode. Public custom domains more than one level below their zone get a Universal SSL warning; UDP 443 is published for HTTP/3.
   - Done (7): Dashboard storage pages: D1 (tables, rows, SQL console through the owning Worker), R2 (folder browser, upload/download/delete), Durable Objects (classes per Worker, instances from `celld cell list`). Cloudflare's R2 object API (`/r2/buckets/{b}/objects[/{key}]`, so `wrangler r2 object --remote` works) and Durable Object namespace API, both through `celld r2` / `celld cell`, which read the fleet bucket without a running node.
   - Done (8): Wrangler gaps. Routes on `wrangler deploy` (PUT `.../routes`, the custom-domain changeset + `domains/records`, synthetic `/zones` and `/zones/{id}/workers/routes`) become route-sourced custom domains, added not replaced; unsupported path/wildcard routes are recorded as deployment warnings. D1: `params` inlined as literals by `d1sql.Bind` (skips strings, quoted identifiers and comments; SQLite's `?NNN` numbering), `batch`, `/raw`, `--file` imports through Wrangler's init/upload/ingest flow with token URLs, exports built from `sqlite_master` + paged SELECTs. KV: namespace registry (claimed by the binding Worker on deploy, auto-provisioning), keys/values/metadata/bulk through `celld kv` on the owning fleet.
   - Done (9): storage. `HOMEFLARE_BUCKET` may hold `{app}` for a bucket per app (the platform creates it on first deploy with a small SigV4 client; celld writes at the bucket root). Each runtime's bucket comes from its Quadlet drop-in (`HOMEFLARE_APP_BUCKET`), written by the platform (with telemetry) or the scripts. `HOMEFLARE_STORAGE=rustfs` adds RustFS 1.0.4 to the pod (`homeflare:9000` on the network, not published) with `s3://homeflare-{app}`; `switch-to-rustfs.sh` moves an existing install (stop, rclone each app's prefix into its bucket, switch env, reinstall). Optional `homeflare-backup.timer` mirrors every fleet bucket and the platform volume to an offsite bucket with rclone.
   - Done (10): Overview and Metrics tabs (requests by status class, errors, p50/p99, previous-period comparison), phone layout, real client IPs through Caddy (`CF-Connecting-IP`, `X-Real-IP`, `X-Forwarded-For`; opt-in pasta port forwarder), Fleet storage browser and per-Worker Runtime tab (`celld diagnose`, cells).
   - Done (11): Create a Worker in the Dashboard (Hello World, static HTML page, uploaded static folder with SPA fallback) and an Editor tab. Both go through `PUT /homeflare/v1/apps/{app}/source`, which applies file changes (text or base64, null deletes) to the current build or an empty one, stores a new build and deploys it with source `dashboard` or `editor`.
   - Done (12): git deploys. A Worker's `git` settings (repository, branch, root directory, build and deploy commands, build variables, sealed access token and webhook secret, polling). Builds run `deploy/builder/build.sh` in the `homeflare-builder` image as transient `homeflare-build-<id>` units over the user bus (`podman run --rm --network homeflare`, the `homeflare-builds` volume shared with the platform at `/builds`, `homeflare-build-cache` for package managers); `HOMEFLARE_BUILD_SCRIPT` runs the script directly instead. The script clones the commit, installs from the lockfile, runs the build command and the deploy command (`npx wrangler deploy` by default) with `CLOUDFLARE_API_BASE_URL=http://homeflare:8787/client/v4` and a token created for the build (Workers Scripts, D1, R2 and KV write; deleted when it ends). A script upload made with a build's token must be for that build's Worker and records `git` (build, branch, commit, message) on the deployment. Triggers: push webhooks (GitHub/Forgejo/Gitea HMAC-SHA256, GitLab token), polling the branch head through git's smart HTTP ref advertisement, and Build now. One build per Worker at a time; a newer queued build replaces older queued ones. Builds tab with live logs (SSE); Create → Import a repository. Git accounts (`/homeflare/v1/git/accounts`: GitHub, Forgejo/Gitea, GitLab, sealed tokens checked against `/user`) list repositories for a picker; a Worker's `git.account_id` makes builds and polling clone with that account's token. Branches (and the default branch, from the `symref=HEAD` capability) come from the ref advertisement, so the branch picker works for any repository. Public webhook hostname, switched on and off in the Dashboard (`PUT /homeflare/v1/settings/webhooks`): a tunnel hostname with a proxied DNS record whose Caddy route (`host` + `path /homeflare/v1/apps/*/git/webhook` + `method POST`) goes to the platform on localhost; other requests fall through to the 404.
   - Done (13): Worker lifecycle. Restart; stop (`stopped` flag: unit stopped and unlinked so it stays down at boot, deploys record versions without starting it, startup skips it); archive (`archived`: unit link and drop-in removed, its hostnames left out of Caddy and the tunnel but kept with their DNS records, builds/polling/deploys refused) and unarchive (Ensure + edge apply); delete (runtime, hostnames with DNS, store entries, stored builds, git build logs, Worker logs; with `?data=true` the fleet too: its prefix in a shared bucket, or the whole per-app bucket, plus its D1/R2/KV registry entries). Dashboard Settings tab; archived Workers in their own section.
   - Done (14): push webhooks created through the Worker's git account (GitHub `/repos/{o}/{r}/hooks`, Forgejo/Gitea type `gitea` with a branch filter, GitLab `/projects/{path}/hooks` with the secret as token); the hook id and URL are kept so a changed webhook address can be updated, and the hook is deleted on disconnect, repository change or Worker delete.
   - Done (15): S3 manager (`/homeflare/v1/s3`, admin only): all buckets labelled fleet / standalone (`r2-` prefix) / other; standalone buckets created and deleted (with `force` to empty them); object browse, streamed upload (UNSIGNED-PAYLOAD), download, delete by key or prefix; fleet buckets read-only. Access keys are RustFS service accounts of the root user (`/rustfs/admin/v3/add-service-accounts`, plain JSON, SigV4) with an embedded policy for the picked buckets (all actions, or read-only; fleet buckets read-only), optional expiry; other S3 servers report the admin API as unsupported.
   - Done (16): Services and Routes. A service is a hostname with an upstream instead of a Worker (`Hostname.Upstream`, http or https with optional skip-verify), served like custom domains: its own Caddy site (no Worker logs) or a public tunnel route, with a DNS record. Rules (`/homeflare/v1/rules`) apply to served hostnames in order: redirect (status, optionally appending `{uri}`), to a Worker, or to an address; each is a `handle` block in `edge/rules.caddy`, imported at the top of the wildcard site, every generated site and `:8000` (handle blocks with named matchers keep their order and run before a site's own handlers). Rules go with their hostname. `caddy.d/*.caddy` is imported for hand-written config. An `s3.<domain>` service preset points at RustFS.
   - Done (17): Account home at `/` (search, Workers, services, Recents kept in the browser, Homeflare-wide analytics tiles with sparklines and change, Worker health, busiest Workers, recent deployments and builds) from `GET /homeflare/v1/overview`; Homeflare-wide Logs (`/logs`, `/logs/live`, `?apps=`), Analytics (`/metrics` with a per-app breakdown) and Builds (`/builds`). Sidebar: Account home, Observability, Compute (Workers, Builds, Durable Objects), Networking, Storage, Manage account.
   - Done (18): Add service picker: `GET /homeflare/v1/services/candidates` lists the user's containers from Podman's API socket (`%t/podman` mounted at `/run/podman`, `podman.socket` enabled by install.sh; `PODMAN_SYSTEMD_UNIT` label for the unit) with reachable addresses (published ports via `host.containers.internal`, by name on the `homeflare` network; host-network containers flagged), and user service units whose unit file is in `~/.config/systemd/user` (D-Bus `ListUnits` + `FragmentPath`). Homeflare's containers are left out; addresses already used by a service are marked.
   - Done (19): Service logs and metrics. Every generated Caddy site imports `worker_logs`, services included. The platform attributes a request to a service when its Host is a service hostname (checked before the `<app>.<domain>` label), storing it under `@<hostname>` (`telemetry.ServicePrefix`); `/homeflare/v1/services/{name}/logs`, `/logs/live` and `/metrics` read it. Homeflare-wide Logs and Analytics stay Workers-only. Header values whose names match auth, token, key, secret, session, cookie, password, credential or signature are stored as `REDACTED` (except `Sec-WebSocket-Key`). Dashboard: `/services/:name` with Metrics and Logs tabs.
   - Done (20): Processes and traces. Events keep their trace (`spans`: Caddy's request span from the access line's `spanID`, then celld's spans including outbound fetches, at most 200), shown as a waterfall. `resources.Sampler` reads Podman's `/libpod/containers/stats`, each user service's cgroup properties over D-Bus (`CPUUsageNSec`, `MemoryCurrent`, `MemoryMax`, `TasksCurrent`, `IO*Bytes`, `IP*Bytes`; unset counters are -1) and `/proc/stat` + `/proc/meminfo` every 10s, turns counters into rates (a counter going back means a restart: no sample), keeps the last hour in memory and writes minute rollups (average plus CPU and memory peaks) per process per day under `<data>/resources/`. Output: Podman's `/containers/{name}/logs` (Docker's multiplexed frames, timestamps) and, for user units, `journalctl --user --output=json` started as a transient unit (oneshot, or exec with `--follow`) whose `StandardOutputFile` is in `%t/homeflare`, mounted into the platform at `/run/homeflare-host` (godbus 5.0.4 can't pass a file descriptor nested in the properties, and a FIFO races journalctl exiting before the reader opens it); the platform reads the file when the start job ends, or tails it and stops the unit when the client leaves. `GET /homeflare/v1/processes` (containers, user units, the machine, latest samples, which Worker or service each runs), `/processes/{kind}/{name}/logs[/live]`, `/resources?range=15m|1h|24h|7d`, `/services/{name}/process`. A service's `process` (`container:<name>` or `unit:<name>.service`) is set by the picker; without it Homeflare matches the upstream to a container by name, pod name or published port. Dashboard: Processes page (machine meters, process table), process pages (Resources, Output), Resources and Output tabs on services, resources and celld output on a Worker's Runtime tab.
   - Done (21): Domains and DNS. `localdns` writes CoreDNS's config into `~/.config/homeflare/dns` (mounted into the platform at `/dns`): a `Corefile` that imports `homeflare.d/*.conf` (generated, one server per network: `.:5300` for the LAN, `.:5301` for the tailnet when `HOMEFLARE_TAILSCALE_IP` is set) and `corefile.d/*.conf` (the user's). Each server answers with `template` blocks in order: the user's records (exact names, or `*.name` for everything under it; `@` is this machine's address on that network), internal hostnames outside the domain (from the edge on every apply), NXDOMAIN for local-only zones, the domain itself with AAAA answered empty, Firefox's DoH canary, then `forward` and `cache 300`. Files are written only when they change, then `homeflare-dns.service` is reloaded (`ExecReload` sends SIGUSR1; CoreDNS keeps its old config when the new one is broken). `homeflare-dns` runs `coredns/coredns:1.15.0` on the host's network, listening on every address (so it starts before Tailscale); the firewall forwards 53 on each address to that network's port. Store: `DNSSettings` (upstreams, query log, zones with `local`, records with zone, type A/AAAA/TXT, value, TTL, network). API: `/homeflare/v1/dns`, `/dns/settings`, `/dns/lookup` (asks each network's port through `host.containers.internal`), `/dns/zones[/{zone}[/records[/{id}]]]` (record names relative to the zone unless they end with it), and `/zones`: Homeflare's domain, the resolver's zones and the Cloudflare account's (`GET /zones`, needs Zone Read; cached a minute). Dashboard: Domains, a domain's DNS records (Homeflare's generated records listed with their source), DNS (networks, lookup, upstreams, query log), and the Worker's Add domain picks a domain then a subdomain. `HOMEFLARE_DNS=on` turns it on; `install.sh` fills `HOMEFLARE_TAILSCALE_IP`, writes a placeholder Corefile, and prints the firewall commands.
   - Done (22): Queues. Cloudflare's `/accounts/{id}/queues` API (list with repeated `name` filters and paging, create, get, delete; consumers POST/PUT/DELETE, `Queues Read`/`Queues Write` permission groups, in the admin group and build tokens), enough for `wrangler deploy`'s provisioning and consumer registration (Wrangler 4.162 against palm-staging, through real celld). `store.Queue` (owner app, one `QueueConsumer` with Cloudflare's settings names); a producer binding claims its queue for the uploading Worker; a consumer must be the queue's Worker. Consumers become `queues.consumers` entries in the deployed config (`DeployRequest.QueueConsumers`, replacing the config's entry for the same queue); registering or changing one redeploys the current build (source `queues`), an unchanged PUT doesn't. Deleting a Worker drops its consumers, and its queues with its data. Also: Dashboard variables now reach celld (`Vars` wasn't passed to `Convert`), and a D1 `database_id` Homeflare doesn't know is registered for the uploading Worker under that id.
   - Done (23): Static sites without a Wrangler config. A Worker's git settings take a build output directory (`output_dir`, relative to the root directory). With no deploy command set, the builder deploys that folder as an assets-only Worker from a generated config (`name` = the Worker, today's compatibility date, `not_found_handling` `404-page` if the folder has a `404.html`, otherwise `single-page-application`, as Cloudflare Pages does) through `npx -y wrangler deploy --config`. A folder holding `.git` or `node_modules` (the repository itself as the site) gets an `.assetsignore` for them. A deploy command replaces this.
   - Done (24): Queues and Media Transformations pages (see Implementation notes); Queue and media bindings link to them.
   - Done (25): Workflows API. Cloudflare's `/accounts/{id}/workflows` (lookup with code 10200 when new, PUT registration, list, delete, versions), enough for `wrangler deploy`'s Workflow registration. `store.Workflow` records the owning Worker (a Workflow's instances are cells in its fleet); another Worker can't take one over, schedules and jurisdictions are refused, deleting a Worker drops its Workflows. The instance routes answer that celld drives instances through the binding only. The upload's `workflow` bindings were already celld `workflows` entries.
   - Done (26): Rate Limiting and Email Sending bindings (celld-homeflare patches). `ratelimit` uploads become `ratelimits` entries; celld counts per node. `send_email` uploads become `send_email` entries; with `HOMEFLARE_EMAIL=cloudflare` each runtime's drop-in gets `CELLD_EMAIL_URL` (`http://homeflare:8787/email/<app>`) and `CELLD_EMAIL_TOKEN` (HMAC of the app from the secret key), and the platform's relay (`internal/email`, `POST /email/{app}/send`) sends each message through Cloudflare's Email Sending API (`/accounts/{id}/email/sending/send`) with `CF_EMAIL_API_TOKEN` (or `CF_API_TOKEN`; needs Email Sending Write) for `CF_ACCOUNT_ID` (or the tunnel token's account), returning Cloudflare's answer unchanged. The relay counts sends and failures per app in memory.
   - Done (27): Containers for Workers. `HOMEFLARE_CONTAINERS=on`: `containers` pass to celld (image_build_context must be the Dockerfile's directory; rollout settings dropped with a warning; custom instance types refused). `celld deploy` in the platform builds images with `podman-remote` (built into the platform image) over the user's socket (`CELLD_DOCKER`, `CONTAINER_HOST`) and saves them to the fleet bucket; each runtime's drop-in mounts `HOMEFLARE_CONTAINERS_SOCKET` (default the user's `%t/podman/podman.sock`) as `DOCKER_HOST`. Wrangler would push images to Cloudflare's registry, so the `/containers` routes say to deploy with the builder's `homeflare-deploy` (a tarball upload to `/homeflare/v1/apps/{app}/deployments`, which now honours build tokens and records the commit) or `--containers-rollout=none`.
   - Done (28): Containers manager. `/homeflare/v1/containers` lists the user's Podman containers with their owner (made here, Homeflare, a Worker's celld container, a unit, other); containers made here are plain Podman containers (`homeflare.managed=true`, on the homeflare network, a restart policy instead of a unit; install.sh enables `podman-restart.service` for boot) that the Dashboard's Containers page creates, starts, stops, restarts and removes.
   - Done (29): Container registry and Wrangler's `/containers` API. With `HOMEFLARE_CONTAINERS=on`, `homeflare-registry` (CNCF Distribution `registry:3`, images on the `homeflare-registry` volume, relative URLs, no port) sits behind the platform (`internal/registry`), which Caddy serves at `registry.<domain>`: Basic auth with minted credentials (`hfr1.` HMAC tokens, push or pull, short-lived) or a Homeflare API token (Workers Scripts Read to pull, Write to push), the catalog with tags for `?tags=true`, and a year-long pull credential in `<data>/registry-auth.json` that `celld deploy` uses (`REGISTRY_AUTH_FILE`). `/containers` answers `/me` (limits large enough for Wrangler's checks), registry credentials, applications (list with `?name=`, get, create, change, delete) and rollouts. An application (`store.ContainerApp`) ties an image in the registry to a Worker's Durable Object class through its namespace id; creating or changing one redeploys the Worker with a `containers` entry (`DeployRequest.Containers`, replacing the config's for that class). Rollouts finish with that redeploy, so `active_rollout_id` is null. `registry` is a reserved app name. `homeflare-wrangler` mounts the user's Podman socket, sets `CLOUDFLARE_CONTAINER_REGISTRY`, takes `--env-file`, and the builder image's `docker` is `podman-remote` with Docker's build flags smoothed and `manifest inspect -v` answered from the registry. Diffinery deploys through its own `setup.sh` with a small patch (API and registry from the environment; Cloudflare-only steps skipped).
   - Done (30): D1 before its Worker. SQL, imports and exports for a database no Worker binds yet (Wrangler's `d1 migrations apply --remote` before the first `wrangler deploy`, as Diffinery's setup does) go to a holding Worker, `d1-hold-<12 hex of the uuid>`, deployed on first use with a 404 handler and only that binding (source `d1-holding`, recorded as `D1Database.Holder`). The first script upload that binds the database dumps the holder's data (schema, rows, `d1_migrations` included), imports it into the new Worker's fleet, and deletes the holding Worker with its data; a failure is a deployment warning, the data stays in the holder, and the next deploy retries. Deleting an unbound database deletes its holder.
   - Done (31): Non-JavaScript modules in script uploads. Each part's Content-Type is kept (`workers.Module.Type`); `application/octet-stream`, `text/plain` and `application/wasm` parts become Wrangler `rules` (Data, Text, CompiledWasm) by file extension in the generated config, which celld turns into esbuild loaders. Parts named like code or source maps get no rule whatever their type, since some clients send every part as octet-stream; one extension with two types, or a Data/Text module without an extension, is refused. celld's `binary` loader gives a Data module as a `Uint8Array` where Cloudflare gives an `ArrayBuffer`.
   - Done (32): Versions list bindings. The newest version (`GET .../versions/{id}`, the list, and the upload's response) carries the Worker's bindings, and a Durable Object binding to one of its own classes carries `namespace_id`, which Wrangler's containers step reads to tie each container to its class. Bindings are recorded per Worker, so older versions list none.
   - Done (33): Large container images (celld-homeflare). Diffinery's runner image timed out in `celld deploy`'s single PUT to RustFS (30 s), which failed every redeploy after containers were registered, secret changes included, while the secret stayed recorded. Uploads and node loads now go in 16 MiB parts; see Risks.
   - Done (34): `workers_dev`. Wrangler POSTs the config's `workers_dev` (false by default once a Worker has routes or custom domains) to `/workers/scripts/{name}/subdomain` on every deploy; Homeflare now records it (`App.NoDefaultDomain`) and, when off, the edge writes a 404 rule for `<app>.<domain>` ahead of the other rules, so only the custom domains serve the Worker (as on Cloudflare, where Diffinery's passkeys are bound to its custom domain). The subdomain GET and the Workers API report it; the Dashboard shows the default domain as off and the Workers list links the first custom domain.
   - Done (35): Container fence under rootless Podman. celld's fence ran `nft` in a `--network host` container with NET_ADMIN, which a rootless user can't use on the host's namespace, and the bridges `celld0`/`celld1` live in Podman's rootless-netns anyway; every container start failed. celld-homeflare reads `CELLD_FENCE_NETNS` and joins that namespace (`ns:<path>`) with a rule set adjusted for it: the node is another container there, so forwarded replies pass on `ct state`, and aardvark-dns on the bridge gateways (port 53) stays reachable. Each runtime's drop-in sets it from `HOMEFLARE_CONTAINERS_FENCE_NETNS` (default `%t/containers/networks/rootless-netns/rootless-netns`; `host` for celld's default).
   - Done (36): Container edge. A container calling one of this machine's Workers (Diffinery's import agent reporting to `git.homeflare.1j.nz`) resolves it to `HOMEFLARE_EDGE_IP`, which inside Podman's rootless-netns is a local address whose :443 netavark forwards to Caddy, and the fence refused it. On Cloudflare the call goes over the Internet, reaching Workers and nothing of the network. Caddy now has a Workers-only listener on :8444 (not published): `*.<domain>:8444` with `route_app` (the platform's own names answer 404) and generated `container-sites.caddy` (internal Workers' custom domains) and `container-rules.caddy` (404s, redirects and Worker rules; services answer 404). With `HOMEFLARE_CONTAINERS_EDGE=on` (default) and an IPv4 edge IP, each runtime's drop-in sets celld-homeflare's `CELLD_FENCE_DNAT=<edge>:443=homeflare:8444` and `CELLD_FENCE_ALLOW=homeflare:8444`: the fence rewrites containers' connections to the edge's :443 to the pod's :8444 (prerouting at -110, ahead of netavark's own forward, since a connection is translated once) and lets those through, ahead of its rejects. `homeflare` is resolved each time celld starts a container, and the fence is reloaded when its address changes.
   - Next: maybe a GitHub App; Wrangler path routes could become rules; queue history and workflows views when celld's telemetry names them.
3. Git deploys: done (milestone 2, part 12). Later: preview builds for other branches and pull requests, commit statuses.
4. First real apps: tessera, a qot.nz seasonal game.
5. palm (Queues, secrets, version metadata; video): thumbnails through the `media` binding and homeflare-media, renditions through homeflare-peertube-runner, uploads and playback on R2 (multipart, ranges). Later: palm's per-request size caps (90 MB renditions, 95 MB single uploads, set for Cloudflare) as settings, for a runner that reaches palm without the tunnel.
6. Wrangler compatibility: `deploy`, `secret`, `versions`, `tail`, D1 and R2 are done (milestone 2, parts 4 and 6).
7. Containers: on celld's engine (done, part 27; untested on a real node) and the Podman containers manager (done, part 28). Isolation from the user's own containers is still open (see Risks).

## Implementation notes
- Store: v1 is an atomically written JSON file behind the `store` package (fine for one installation); SQLite can replace it without changing callers.
- Naming: every unit, container and volume starts with `homeflare-`; the units live in `~/.config/containers/systemd/homeflare/`. App names are at most 45 characters so `homeflare-runtime-<app>` fits in one DNS label.
- The platform container mounts the user's systemd bus and Homeflare's Quadlet directory to manage `homeflare-runtime@<app>` units. Containers in a pod share its user namespace, so it runs as root in the default rootless mapping (the host user, as the bus sees it) and sends the host uid (`HOMEFLARE_HOST_UID=%U`) in its D-Bus EXTERNAL login.
- Reserved app names: `api`, `dash`, `registry`.
- Builds: every upload is stored under the platform's data dir (`builds/<app>/<build>.tar.gz`); deployments reference their build. Secret changes and rollbacks redeploy a stored build.
- Dashboard: served by the platform (`dash.<domain>` → platform, same origin as the API). It stays there rather than moving onto celld: the control panel shouldn't depend on the runtime it manages.
- D1/R2 on celld: a database's or bucket's data lives in the fleet of the Worker that binds it, so each belongs to one Worker. The registry records the owner; `d1/query` runs `celld d1 execute` against the owner's current build (retrying while its runtime starts). A database with no owner yet is held by a holding Worker until one binds it (Done (30)).
- celld gap seen with Tessera: WebCrypto `importKey("raw", ...)` for EC public keys isn't supported (JWK/SPKI are).
- Patched celld: `jason-s13r/celld-homeflare` (private) carries fixes and additions for celld gaps (its `HOMEFLARE.md` is the full list); upstream stopped at v0.6.3 with the workerd merge. Its `upstream` branch mirrors denoland/celld, `main` adds one commit per patch, and `HOMEFLARE.md` lists them. `HOMEFLARE_CELLD_SOURCE` (+ `_REF`, `_PROFILE`) makes `install.sh` build it locally with its own Dockerfile (no CI) into `localhost/homeflare-celld:<commit>-<profile>`, the runtime image's `CELLD_IMAGE`; empty keeps upstream's image. Patches so far: `node:net` `isIP`/`isIPv4`/`isIPv6` and `node:dns(/promises)` `lookup()` through a `__dns_lookup` op (Fedify's public-URL check, hit by palm's remote search); `Response.clone()` on a streaming body by teeing it (palm's media proxy caches a clone); `node:url` without the legacy parser (`domainToASCII`/`domainToUnicode` for Fedify's WebFinger); `node:process` as the global `process`. Later: the `media` and `version_metadata` bindings, `ratelimits` (per-node fixed windows) and `send_email` (posts to `CELLD_EMAIL_URL`).
- Media Transformations: the `media` binding is a celld-homeflare patch; it reads the input and posts it, with `{transform, output}` in the `x-media-transform` header, to `CELLD_MEDIA_URL/transform`. `homeflare-media` (`platform/cmd/homeflare-media`, `deploy/media`) validates Cloudflare's options and runs ffmpeg: frames (jpg/png), H.264 clips, spritesheets (a grid of `imageCount` frames), m4a audio; at most 60s of output; inputs up to `HOMEFLARE_MEDIA_MAX_INPUT_MB` (1024); errors `{code, message}` (9401 options, 9413 size, 9415 input, 9500 ffmpeg, 9502 unreachable, from the binding). `install.sh` sets `CELLD_MEDIA_URL` in `homeflare.env` when `HOMEFLARE_MEDIA=on`; the platform accepts a `media` key or upload binding only then.
- PeerTube runner: `deploy/peertube-runner` (`@peertube/peertube-runner` 0.7.0 + ffmpeg on node:22). The entrypoint starts the server, registers once (`register` exits 0 when refused, so it checks `config.toml` and exits for systemd to retry), and enables palm's two job types. Its URLs are the instance's public ones, so results still pass the tunnel's 100 MB cap.
- celld features: `celld --version` from celld-homeflare has a `homeflare:` line listing its patches (`HOMEFLARE_FEATURES`). The platform reads it once (`celld.Runtime.Features`) and sends `media` and the real `version_metadata` only to a celld that lists them.
- version_metadata: with the `version-metadata` feature, the converter passes `{binding, id, tag, timestamp}` (Homeflare's deployment ID, Wrangler's `workers/tag` annotation, the deploy time) and celld installs Cloudflare's frozen object; otherwise a string var holding the ID. Deployments keep `tag` and `message` (`workers/message`), returned as annotations by the versions and deployments APIs.
- Queues page: `GET /homeflare/v1/queues[?info=true]`, `/queues/{name}` (producers from deployed bindings, consumer, dead-letter sources, `celld queue info` through the queue's fleet: its owner, or for an unowned dead-letter queue its source's consumer), `/queues/{name}/messages` (peek, up to 100), `POST /queues/{name}/{pause|resume|purge|redrive}`.
- Media page: `GET /homeflare/v1/media` (on/off from `CELLD_MEDIA_URL`, reachability, celld's media feature, the Workers that bind it, and homeflare-media's `GET /stats`: settings, jobs/failures/bytes/time per mode, the last 50 jobs).
- Auth today: one or more users (password, PBKDF2-SHA256), Dashboard sessions act with full permissions; API tokens carry scoped permission groups.

## Risks
- Large container images: celld-homeflare streams `docker save` into a multipart upload and nodes load images from ranged downloads (16 MiB parts each way), so an image no longer passes through memory whole or has to fit one request's timeout. Upstream celld still does both. Large layer pushes to the registry go through the platform, whose write timeout is 10 minutes.
- Worker containers: celld reaches a container at its bridge address, so the engine must share the runtime's network namespace: in practice the same rootless user's Podman. A separate user's rootless Podman (the original isolation plan) has its own namespace, so the runtime couldn't reach its containers; per-container kernels (`CELLD_CONTAINER_RUNTIME=runsc` or `kata`) are the isolation available now. celld's fence installs nftables rules from a privileged container on the host's network, which rootless Podman refuses (`netlink: Operation not permitted`, seen with Diffinery); celld-homeflare's `CELLD_FENCE_NETNS` runs it in Podman's rootless-netns instead, where the bridges are (see Done (35)).
- celld → workerd merge may change or supersede celld interfaces.
- celld is beta (v0.6.x); Containers are experimental.
- One celld process per app per node: memory overhead grows with app count.

## Open questions
- Fleet bucket default (MinIO fork vs R2) and backup approach.
- Multi-node port/advertise scheme for per-app runtimes.
- Platform on every node vs a node agent.
- How much of the Cloudflare API surface Wrangler needs for milestone 6.
- How cron, Queues and Workflows executions show up in celld telemetry.
- Logo and light-theme palette.
