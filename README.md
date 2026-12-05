# Homeflare

The Cloudflare-style PaaS for the lazy homelab. 😄

Self-hosted Cloudflare Workers, on your own machines.

Homeflare runs Wrangler projects with [celld](https://celld.dev) — Workers, Durable Objects, KV, Queues, D1, R2, Workflows, Cron Triggers and static assets — behind Caddy with real TLS, with a Cloudflare-compatible API that `wrangler deploy` works against, and a dashboard. See [SPEC.md](SPEC.md) for the full design.

> **Status: milestone 4.** Rootless Podman Quadlets, a Caddy edge, one celld runtime per app, and the platform: `wrangler deploy` (with D1, R2, Durable Objects and static assets), Cloudflare-style API tokens, secrets, rollback, custom domains, and a Dashboard at `dash.<domain>`.

## How it works

```
browser ──▶ homeflare pod
             ├─ homeflare-caddy (*.homeflare.example.com, wildcard TLS)
             │     ├─▶ homeflare-runtime-<app>:8080   (one celld per app, outside the pod)
             │     │        └─▶ fleet bucket: apps/<app>/…
             │     └─▶ localhost:8787 (api. and dash.homeflare.example.com)
             ├─ homeflare-platform :8787
             │     └─▶ celld deploy + starts homeflare-runtime@<app> via systemd
             └─ homeflare-cloudflared (optional)
```

Homeflare's own services share the `homeflare` pod. Each app's runtime is its own container beside the pod, on the same `homeflare` network, so apps keep running when the pod restarts. All the units live in `~/.config/containers/systemd/homeflare/`.

- Each app is its own celld fleet, stored under `apps/<app>/` in one S3-compatible bucket.
- `https://<app>.<HOMEFLARE_DOMAIN>` routes to that app's runtime automatically.
- Custom domains are internal (served on your network) or public (served through a Cloudflare Tunnel). The platform writes Caddy's config, the Cloudflare DNS record and the tunnel's routes for them.

## Requirements

- Linux with **Podman 5+** and systemd (e.g. Bazzite, Fedora).
- Storage for app data: **RustFS in the pod** (no cloud account needed), or an **S3-compatible bucket with conditional writes**: Cloudflare R2, AWS S3, Tigris or MinIO. Backblaze B2, Hetzner, DigitalOcean Spaces and Garage don't work.
- A domain on **Cloudflare DNS** and an API token with Zone → DNS → Edit for it (used for certificates and custom domain records). Add Account → Cloudflare Tunnel → Edit for public custom domains.
- DNS for `*.<HOMEFLARE_DOMAIN>` (covers `api.` too) pointing at the Caddy machine.

## Install

```sh
git clone https://github.com/jason-s13r/homeflare
cd homeflare
./deploy/scripts/install.sh            # first run creates ~/.config/homeflare/homeflare.env
$EDITOR ~/.config/homeflare/homeflare.env
./deploy/scripts/install.sh            # builds images, installs Quadlets, starts Caddy
./deploy/scripts/check-bucket.sh       # verifies the storage supports what celld needs
```

Caddy listens on host ports 8880 (HTTP) and 8443 (HTTPS), since rootless Podman can't use ports below 1024. Change them with `HOMEFLARE_HTTP_PORT` / `HOMEFLARE_HTTPS_PORT` in `homeflare.env` if they're taken. Redirect 80 and 443 to them in the firewall, once (firewalld, as on Fedora and Bazzite):

```sh
sudo firewall-cmd --permanent --add-forward-port=port=80:proto=tcp:toport=8880
sudo firewall-cmd --permanent --add-forward-port=port=443:proto=tcp:toport=8443
sudo firewall-cmd --permanent --add-forward-port=port=443:proto=udp:toport=8443   # HTTP/3
sudo firewall-cmd --permanent --add-port=8880/tcp --add-port=8443/tcp --add-port=8443/udp
sudo firewall-cmd --reload
```

The redirect applies to traffic from other devices. For the Homeflare machine itself (including Workers calling other Homeflare URLs), run `./deploy/scripts/local-redirect.sh` once: it adds an nftables rule, as a system service, that sends the machine's own connections to `HOMEFLARE_EDGE_IP` on 80/443 to Caddy. `--remove` undoes it. Or put Caddy on 80 and 443 directly: allow rootless Podman to bind them (`echo 'net.ipv4.ip_unprivileged_port_start=80' | sudo tee /etc/sysctl.d/90-homeflare-ports.conf && sudo sysctl --system`), set `HOMEFLARE_HTTP_PORT=80` and `HOMEFLARE_HTTPS_PORT=443`, and run `install.sh` again. That needs no redirect or `local-redirect.sh`, but it lets any program on the machine take ports 80–1023. `install.sh` prints the firewall changes for either setup.

To start Homeflare at boot without logging in: `loginctl enable-linger $USER`.

### celld

Runtimes use [jason-s13r/celld](https://github.com/jason-s13r/celld): upstream's v0.6.3 plus the patches Homeflare needs (its `HOMEFLARE.md` lists them), as the image `ghcr.io/jason-s13r/celld:<commit>` pinned in `deploy/runtime/Containerfile`. `HOMEFLARE_CELLD_IMAGE` in `homeflare.env` picks another image, e.g. `ghcr.io/jason-s13r/celld:main`. To build a celld carrying fixes of your own instead, point `HOMEFLARE_CELLD_SOURCE` in `homeflare.env` at its git repository (with `HOMEFLARE_CELLD_REF` for a branch, tag or commit). `install.sh` clones it with this machine's git credentials, so a private repository works over SSH, and builds it with the repository's Dockerfile, which runs celld's tests first. A release build takes a while; `HOMEFLARE_CELLD_PROFILE=lab` builds much faster. The image is reused until the commit changes. Running runtimes pick up a new image when restarted: `systemctl --user restart 'homeflare-runtime@*'`.

### Media Transformations

`HOMEFLARE_MEDIA=on` runs `homeflare-media`, an ffmpeg service on the `homeflare` network, for Workers with a `media` binding: `env.MEDIA.input(stream).transform({ width, height, fit }).output({ mode, time, duration, format, imageCount, audio })` makes video frames (jpg, png), clips (H.264 MP4), spritesheets and audio (m4a), as Cloudflare's Media Transformations does. The binding itself comes from a celld with it: the default, [jason-s13r/celld](#celld); upstream celld refuses the `media` key. `install.sh` points runtimes at the service with `CELLD_MEDIA_URL`, which also tells the platform to accept the binding (otherwise deploys with it fail). Restart runtimes after turning it on or off.

Inputs go up to 1 GB (`HOMEFLARE_MEDIA_MAX_INPUT_MB`), past Cloudflare's 100 MB, and outputs cover at most 60 seconds, as on Cloudflare. Errors come back as `MediaError` with Homeflare's own codes: 9401 bad options, 9413 input too large, 9415 input ffmpeg can't use, 9500 failure, 9502 service unreachable.

### PeerTube runner

For a PeerTube-compatible Worker such as palm, `HOMEFLARE_PEERTUBE_RUNNER_URL` runs PeerTube's own remote runner (`@peertube/peertube-runner` with ffmpeg) as `homeflare-peertube-runner`. It makes the renditions the instance hands out (HLS, and an H.264 MP4 for files that don't play everywhere), so video transcoding happens on this machine rather than through Cloudflare Stream. On first start it registers with the instance using `HOMEFLARE_PEERTUBE_RUNNER_TOKEN` (palm's `PEERTUBE_RUNNER_TOKEN` secret) and keeps the registration in its volume, `homeflare-peertube-runner`; if the instance refuses it, the container exits and systemd tries again. It only calls out to the instance's URL, so nothing is published. `HOMEFLARE_PEERTUBE_RUNNER_JOBS` picks the job types (palm's two by default).

### Visitors' IP addresses

Workers get the visitor's address in `CF-Connecting-IP` and `X-Real-IP`, as on Cloudflare, and the Logs tab shows it.
- **Tunnel traffic:** Caddy takes the address Cloudflare sends from cloudflared and trusts it from there only, so other clients can't set their own.
- **Direct traffic (LAN, Tailscale):** rootless Podman's default port forwarder replaces the address with the pod's own. Set `HOMEFLARE_PORT_FORWARDER=pasta` and re-run `install.sh` to switch it to pasta, which keeps it. This uses Podman's `rootless_port_forwarder` option, which is new and marked experimental. It applies to all of your rootless containers, and takes effect once they've all stopped (or after a reboot).

### DNS for the default domain

Point `*.<HOMEFLARE_DOMAIN>` at the machine running Caddy. The simplest option is a grey-cloud (DNS only) wildcard A record in Cloudflare pointing to its LAN IP: every device on your network resolves it with no local DNS server, and it stays unreachable from outside. If it doesn't resolve at home, allow-list the domain in your router's DNS-rebinding protection.

## First-time setup

Open `https://dash.homeflare.example.com`. Until the first user exists it asks for the one-time setup token the platform prints:

```sh
journalctl --user -u homeflare-platform | grep 'setup token'
```

Setup creates your user (username + password for the Dashboard) and an admin API token, shown once, for scripts and Wrangler. More tokens, with narrower permissions and optional expiry, are under **API Tokens** in the Dashboard (or `POST /client/v4/user/tokens`).

## Dashboard

`https://dash.<HOMEFLARE_DOMAIN>`, built with Cloudflare's [Kumo](https://github.com/cloudflare/kumo) design system:

- **Account home**: search, your Workers, services and recently opened pages, then analytics across every Worker (requests, error rate, p99 duration, cron runs and alarms, build minutes, each against the period before), Worker health, the busiest Workers, and recent deployments and builds.
- **Logs** and **Analytics**: the Logs and Metrics views across every Worker, with a Worker filter and a per-Worker breakdown.
- **Builds**: git builds across every Worker.
- **Processes**: the machine's CPU and memory, and every container and systemd user service on it with what it's using now, which Worker or service it runs, and pages with its history and output (below).
- **Workers**: every app with its runtime status, current version and URL.
- **Create**: a new Worker from a git repository, Hello World, a static HTML page, or an uploaded folder of static files (a built single-page app, say).
- **Worker → Overview**: the last 24 hours at a glance, the active deployment, domains and bindings.
- **Worker → Editor**: the current build's files in a code editor. Deploy (or Ctrl+S) makes a new build from your changes. A Worker deployed with Wrangler shows the bundle Wrangler uploaded, and its next `wrangler deploy` replaces any edits.
- **Worker → Metrics**: requests by status code, error rate, duration (median and p99), exceptions and cron runs over the last hour, day or week.
- **Worker → Runtime**: the Worker's celld fleet: where it stores its data, the systemd unit, each node (memory, CPU, cells, WebSockets) and `celld diagnose`'s checks, then its container's CPU, memory, network and disk use, and celld's own output.
- **Worker → Deployments**: history with the build each came from (and the commit, for git deploys); roll back to any of them.
- **Worker → Builds**: the connected repository and its build settings, a webhook to set up, and each build's status and log (live while it runs).
- **Worker → Logs**: requests, cron runs and alarms with their console output, exceptions and trace; search, filter by outcome and level, or follow live.
- **Worker → Domains**: the default domain plus custom domains; add one, switch it between internal and public, remove it.
- **Worker → Settings**: restart, stop (stays stopped across reboots and deploys until started), archive (removes the runtime unit and takes the domains offline but keeps data, deployments and settings; unarchive brings it all back), and delete, optionally with the Worker's data.
- **Worker → Variables and Secrets**: plain text and JSON variables; secrets (values are never shown again). Changes redeploy the current build.
- **Services**: hostnames for things that aren't Workers, like an app on this machine (`host.containers.internal:8024`), a NAS on the LAN, or RustFS's S3 port. Same TLS and DNS as Worker domains, internal or public through the tunnel.
- **Domains**: Homeflare's own domain, the domains its resolver answers on your network, and the ones in your Cloudflare account; each with its DNS records, Homeflare's (from Workers and services) next to your own.
- **DNS**: the resolver itself: its LAN and tailnet servers, a lookup tool, upstream resolvers and query logging.
- **Routes**: redirects and path routes for any hostname Homeflare serves, in order: send `/old/*` somewhere else, or `example.com/api/*` to another Worker or address.
- **D1 SQL databases**: each database's tables and rows, and a console to run SQL.
- **R2 object storage**: browse a bucket by folder, upload, download and delete objects.
- **Durable Objects**: each Worker's classes and their stored instances.
- **Queues**: every queue with its producers, consumer and backlog. A queue's page has the backlog, its size and oldest message, the consumer's settings, the Workers that send to it (and the queues that send it dead letters), and the messages at its head (read without consuming them, bodies shown as text or JSON); pause and resume delivery, redrive a dead-letter queue, or purge. celld answers through the queue's Worker, so that Worker has to be running. A Worker's Queue bindings link here.
- **Media Transformations**: whether homeflare-media is on and answering and whether celld has the media binding, the Workers that bind it, the service's limits, jobs by output (count, failures, average time, bytes in and out since it started) and its last 50 jobs with any errors. A Worker's media binding links here.
- **S3 storage**: every bucket on the S3 server (RustFS, usually). Create standalone `r2-<name>` buckets for things that aren't Workers, browse, upload, download and delete their objects (Worker fleet buckets are read-only here), and make access keys limited to chosen buckets, read-only or not, with an optional expiry (RustFS only).
- **Fleet storage**: the storage settings (RustFS or a bucket, the layout, the backup target) and a read-only browser over each Worker's fleet files.
- **Git accounts**: GitHub, Forgejo/Gitea and GitLab accounts to pick repositories from when connecting a Worker to git.
- **API Tokens**: create scoped tokens, see when they were last used, revoke them.

It works on phones too: the sidebar becomes a drawer behind the menu button. The Dashboard signs in with a session cookie and uses the same API as everything else.

![Workers list](docs/dashboard-workers.png)

![A Worker's metrics](docs/dashboard-metrics.png)

![A D1 database's tables](docs/dashboard-d1.png)

![A queue's backlog, consumer and messages](docs/dashboard-queue.png)

![Media Transformations](docs/dashboard-media.png)

## Deploy an app

### With Wrangler

Point Wrangler at Homeflare and deploy as you would to Cloudflare. A small shell function keeps the token out of your shell config and leaves plain `wrangler` talking to Cloudflare:

```sh
# ~/.bashrc
hf() {
  CLOUDFLARE_API_BASE_URL=https://api.homeflare.example.com/client/v4 \
  CLOUDFLARE_API_TOKEN="$(cat ~/.config/homeflare/wrangler-token)" \
  CLOUDFLARE_ACCOUNT_ID=<homeflare account id> \
  "$@"
}
```

```sh
hf wrangler deploy
hf wrangler d1 migrations apply my-db --remote
hf pnpm run deploy        # scripts that call wrangler get the same variables
```

The account ID is Homeflare's own: `GET /client/v4/accounts` (or the Dashboard's API Tokens page) shows it.

What works:
- `wrangler deploy`: the bundle, bindings, Durable Object migrations, static assets (with `run_worker_first`, `not_found_handling` and `html_handling`), `keep_vars`, cron triggers, `routes` (custom domains and whole-hostname routes become Homeflare custom domains), and automatic creation of D1 databases, R2 buckets and KV namespaces. The default domain is printed in place of a workers.dev URL.
- `wrangler versions upload|list|view|deploy` (one version at 100%), `wrangler deployments list`, `wrangler rollback`.
- `wrangler secret put|list|delete`.
- `wrangler tail`, with `--status`, `--method`, `--search`, `--header`, `--ip`, `--sampling-rate` and `--format json`.
- `wrangler d1 create|list|info|delete`, `d1 execute --remote --command|--file`, `d1 export --remote`, `d1 migrations apply|list --remote`. D1's HTTP API takes `params` (inlined as SQL literals), `batch` and `/raw`.
- `wrangler kv namespace create|list|rename|delete`, `kv key put|get|list|delete --remote`, `kv bulk put|get|delete --remote`.
- `wrangler r2 bucket create|list|info|delete`, `wrangler r2 object get|put|delete --remote`.

After a deploy or secret change, the app's runtime switches to the new version on its next poll of the bucket, within about half a minute.

Bindings: Durable Objects, D1, R2, KV, Queues (producers and Worker consumers), Workflows, vars, secrets, static assets and version metadata. Anything else (Workers AI, service bindings, Hyperdrive, …) is rejected by name.

Wrangler deploys are stored as builds like any other upload, so they show up in the Dashboard and can be rolled back.

### From git

Connect a repository from Create → Import a repository, or a Worker's Builds tab. Pick it from a connected git account, or paste any https clone URL; the production branch is chosen from the repository's branches (its default branch to start with). Pushes to that branch then build and deploy the Worker, much like Cloudflare's Workers Builds:

1. The repository is cloned at the pushed commit (shallow) and, from the root directory you set, dependencies are installed with whatever the lockfile says: npm, pnpm, yarn or bun.
2. The build command runs, if there is one.
3. The deploy command runs: `npx wrangler deploy` unless you set another. It deploys to this Homeflare with a token that only exists for the build, and the deployment records the commit.

A static site needs no Wrangler config: set the build output directory (e.g. `dist`, or `.` for the folder itself) and leave the deploy command empty, and the folder is deployed as static assets. Paths with no file get `404.html` if the folder has one, otherwise `index.html`.

The Wrangler config's `name` has to match the Worker's name; a build for one Worker can't deploy another. Build variables are environment variables for the build and deploy commands (the Worker's own variables and secrets are set as usual). `WORKERS_CI`, `WORKERS_CI_BRANCH` and `WORKERS_CI_COMMIT_SHA` are set as on Cloudflare.

Homeflare finds new commits two ways:
- **Polling** (on by default): every 2 minutes it reads the branch's head over https. This needs nothing on the git host and works for repositories Homeflare can reach but which can't reach Homeflare.
- **A push webhook**: the Builds tab shows a URL and secret for GitHub, Forgejo, Gitea or GitLab. A git host on your network can send it to `api.<HOMEFLARE_DOMAIN>`. For github.com and other hosts on the internet, switch on **Receive webhooks from the internet** under the webhook details and pick a hostname (one level below your zone, like `homeflare-hooks.example.com`, so Universal SSL covers it). Homeflare publishes it through the Cloudflare Tunnel with a DNS record, and Caddy passes only `POST /homeflare/v1/apps/<app>/git/webhook` on to the platform; everything else there is a 404, so the API and Dashboard stay private. Switching it off removes the record and the route. It needs `TUNNEL_TOKEN` and `CF_API_TOKEN`.

With a git account, **Create push webhook** in the Builds tab sets the webhook up on the git host for you (the token needs permission to manage webhooks: Webhooks: Read and write on GitHub, `write:repository` on Forgejo/Gitea, `api` on GitLab). It's updated when the webhook address changes and removed when you disconnect the repository or delete the Worker.

**Git accounts** (in the sidebar, or Connect account right in the form) list your repositories, private ones included, so you can search and pick rather than paste URLs. Builds clone with the account's token. Each takes an access token:
- GitHub: a fine-grained token for the repositories you want (or all), with Contents: Read-only.
- Forgejo or Gitea: your server's address and a token with `read:repository` and `read:user`.
- GitLab (gitlab.com or your own): a token with `read_api` and `read_repository`.

A private repository outside your accounts can still use a token of its own in the repository settings (`user:token` if the host wants a specific username).

Each build runs in its own `homeflare-builder` container (Node 24, git, corepack, and a compiler for native modules), started by the platform as a transient `homeflare-build-<id>` unit on the `homeflare` network. Package caches are kept in the `homeflare-build-cache` volume. Settings in `homeflare.env`: `HOMEFLARE_BUILD_POLL` (or `off`), `HOMEFLARE_BUILD_TIMEOUT` (default 20m), `HOMEFLARE_BUILD_MEMORY`, and `HOMEFLARE_BUILDS=off`.

### By uploading the project

Upload the project as a tarball, and the platform deploys it with its own Wrangler config:

```sh
tar -czf - -C examples/hello-worker . | curl -X POST --data-binary @- \
  -H "Authorization: Bearer $HOMEFLARE_TOKEN" -H 'content-type: application/gzip' \
  https://api.homeflare.example.com/homeflare/v1/apps/hello/deployments
# add ?env=staging to deploy a Wrangler environment
```

The platform reads `wrangler.jsonc`, `wrangler.json` or `wrangler.toml`, adapts it for celld (takes `routes` for custom domains; strips `account_id`, `observability` and similar with warnings; rejects bindings that need Cloudflare's network such as Workers AI), deploys it, and starts `homeflare-runtime@hello` if needed. The app is then at `https://hello.homeflare.example.com`. The project has to bundle on its own: a monorepo package that imports workspace packages is easier to deploy with Wrangler.

Every deployment keeps its build, so any of them can be rolled back to (Dashboard, `wrangler rollback`, or `POST /homeflare/v1/apps/<app>/deployments/<id>/rollback`).

### Variables

Set them under **Worker → Variables and Secrets** (plain text or JSON), or through the API:

```sh
curl -X PUT -H "Authorization: Bearer $HOMEFLARE_TOKEN" -H 'content-type: application/json' \
  -d '{"type": "plain_text", "value": "off"}' \
  https://api.homeflare.example.com/homeflare/v1/apps/tessera/vars/TIP_URL
```

Variables belong to the app and apply to every deployment, like secrets, so changing one redeploys the current build. Variables in the project's own config are the defaults, and the app's override them. A `wrangler deploy` replaces the app's variables with the config's `vars`, unless the config sets `keep_vars: true`, in which case the Dashboard's ones stay.

### Secrets

`wrangler secret put` works, and so does Cloudflare's endpoint directly:

```sh
curl -X PUT -H "Authorization: Bearer $HOMEFLARE_TOKEN" -H 'content-type: application/json' \
  -d '{"name": "API_KEY", "text": "…", "type": "secret_text"}' \
  https://api.homeflare.example.com/client/v4/accounts/<account_id>/workers/scripts/hello/secrets
```

They're encrypted at rest with `HOMEFLARE_SECRET_KEY` (generated by `install.sh`; back it up). Changing a secret redeploys the app's current build so it takes effect, as on Cloudflare. Secrets set before the first deploy are applied when it happens.

### Differences from Cloudflare worth knowing
- **D1 and R2 data lives with one Worker.** celld keeps a Worker's D1 databases and R2 objects in that Worker's fleet, so a database or bucket belongs to the first Worker that binds it, and another Worker can't bind it too. `d1 execute --remote` and `d1 migrations apply --remote` run through that Worker's runtime, so it has to be deployed first (right after a first deploy, Homeflare waits up to 90 seconds for the runtime to start).
- D1 query results list columns alphabetically (celld returns rows that way), not in `SELECT` order.
- Routes from a config are added as custom domains, internal until you make them public, and they aren't removed when they leave the config: remove those in the Dashboard. Zones in route patterns are only names; Homeflare finds the DNS zone when it creates the record.
- `d1 export` writes the schema and rows as SQL from queries (celld has no dump), so it reads every row through the Worker's runtime.
- A KV namespace, like a D1 database or R2 bucket, lives with the Worker that binds it; reading and writing its keys needs that Worker deployed and running.
- A queue lives with one Worker too: the one that produces to it and consumes it (palm's pattern). `wrangler deploy` creates the queue and registers the consumer through Homeflare's Queues API; registering or changing a consumer redeploys the Worker so celld runs it. celld allows one consumer per queue and has no pull consumers.
- A D1 `database_id` Homeflare hasn't seen (one from your Cloudflare account, in a config that deploys to both) is registered for the Worker under that id, so the same `wrangler.jsonc` deploys to Homeflare and Cloudflare.
- celld vars are strings only: non-string `vars` are passed as JSON text.
- A `version_metadata` binding is Cloudflare's `{ id, tag, timestamp }` with a celld that has it (jason-s13r/celld, the default): the id is Homeflare's version ID, as `wrangler versions list` shows it, the tag is the one given to `wrangler deploy --tag` or `wrangler versions upload --tag`, and the timestamp is when the version deployed. With upstream celld it's a string holding the version ID.
- celld puts secrets into the deployment as plain values inside the fleet bucket (its trust boundary: bucket credentials already control everything).
- Routes map whole hostnames to an app. Path routes (`example.com/api/*`) and wildcard routes are reported as warnings and not served.
- Upstream celld has no `node:net`, `node:dns`, `node:url` or `node:process` (Fedify needs them), and can't clone a streaming Response; jason-s13r/celld, the default, adds them (see [celld](#celld)). Homeflare reads what its celld adds from `celld --version`.
- celld's WebCrypto can't import raw EC public keys (`importKey("raw", …)` for ECDSA/ECDH P-256); import them as JWK or SPKI instead.

Without the platform, `./deploy/scripts/deploy-app.sh <project-dir>` deploys directly with celld (JSON configs with only celld-supported keys).

## Storage

Each app's runtime is a celld fleet that keeps everything (Durable Objects, D1, KV, R2 objects, deployments) in S3. Two ways to provide it:

**RustFS in the pod.** Set `HOMEFLARE_STORAGE=rustfs` in `homeflare.env` and run `install.sh`. It adds a `homeflare-rustfs` container ([RustFS](https://github.com/rustfs/rustfs) 1.0.4) to the pod, generates its credentials and points everything at it. Each app gets its own bucket, `homeflare-<app>`, created on its first deploy, so apps don't share a bucket or a key prefix. Data lives in the `homeflare-rustfs-data` volume. RustFS isn't published on the host: the platform and runtimes reach it on the homeflare network. Re-running `install.sh` restarts the pod, RustFS included, so apps pause for those few seconds.

Already running on R2 or another bucket? `./deploy/scripts/switch-to-rustfs.sh` moves you over:
- It starts RustFS, stops the apps and copies each app's fleet into its own RustFS bucket.
- It points `homeflare.env` at RustFS (keeping the old file as `homeflare.env.before-rustfs`) and starts everything again.
- It leaves the old bucket untouched.

**A cloud bucket.** Set `HOMEFLARE_BUCKET` and the `AWS_*` / `S3_ENDPOINT` settings. One shared bucket keeps each app under `apps/<app>/`. Put `{app}` in the name (`s3://homeflare-{app}`) for a bucket per app; the platform creates them, so the credentials need permission to create buckets.

**Offsite backups.** Set `HOMEFLARE_BACKUP_BUCKET` (with `HOMEFLARE_BACKUP_ENDPOINT` and its keys; see `homeflare.env.example`).
- `install.sh` then adds a daily `homeflare-backup.timer`.
- Each run uses rclone to mirror every fleet bucket and the platform's state (accounts, tokens, builds, logs) into that bucket.
- `systemctl --user start homeflare-backup` runs it now.
- The copy is taken while apps run, so it's for disaster recovery rather than a point-in-time snapshot.
- To restore an app, stop its runtime, copy its bucket back, and start it.

## Logs and `wrangler tail`

Every request, cron run and Durable Object alarm becomes an event with its console output (`console.log`, `.warn`, `.error`, `.debug`) and any exception. The Logs tab lists them and follows them live; `hf wrangler tail my-worker` streams the same events.

![Logs tab](docs/dashboard-logs.png)

How it's put together: Caddy gives each request a trace id (its `tracing` directive) and streams its access log to the platform, and each runtime sends its traces and console output to the platform over OTLP, so the two join on the trace id. Events appear about a second after the request. They're kept on the platform's volume for 7 days (`HOMEFLARE_LOG_RETENTION`, e.g. `30d`).

Each event keeps its trace: Caddy's request and celld's spans under it (Durable Object calls, storage, outbound fetches), drawn as a waterfall when you open the event.

The platform gives each runtime its telemetry settings in a Quadlet drop-in (`homeflare-runtime@<app>.container.d/10-homeflare.conf`, with that app's token), and restarts a runtime once when they change. Runtimes reach the platform by the pod's name; `HOMEFLARE_TELEMETRY_URL` overrides that, and `off` turns it off.

## DNS on your network

With `HOMEFLARE_DNS=on`, Homeflare runs CoreDNS (`homeflare-dns`, on the host's network) as the resolver for your LAN and your tailnet:

- Homeflare's domain and everything under it, internal custom domains and services resolve to this machine: its LAN address (`HOMEFLARE_EDGE_IP`) for queries on the LAN, its Tailscale address (`HOMEFLARE_TAILSCALE_IP`, filled in by `install.sh` from `tailscale ip -4`) for queries on the tailnet. Without Tailscale there's just the LAN.
- Domains you add on the Domains page get the records you give them: an address, this machine (`@`), or TXT, on all networks or one. A domain can exist only here (like `home.arpa`: names without a record don't exist), or override a few names of a real domain (names without a record are looked up publicly).
- Everything else goes to the upstream resolvers (Cloudflare's by default) and is cached.

Rootless Podman can't use port 53, so CoreDNS listens on 5300 (LAN) and 5301 (tailnet) and the firewall forwards 53 on each address to them; `install.sh` prints the `firewall-cmd` commands. Then point the router's DHCP DNS server at the LAN address (keeping the router's own address handed out as well, so names still resolve while this machine is off), and in Tailscale's admin console add the Tailscale address as a nameserver restricted to your domains.

The platform writes `~/.config/homeflare/dns/` (the `Corefile` and `homeflare.d/`, one file per network) and reloads CoreDNS when it changes; a config CoreDNS rejects leaves the previous one serving. Your own server blocks go in `dns/corefile.d/*.conf`, followed by `systemctl --user reload homeflare-dns`.

With `CF_API_TOKEN` allowed **Zone → Zone → Read**, the Domains page lists your Cloudflare domains too, and adding a custom domain to a Worker starts from that list.

![A domain's DNS records](docs/dashboard-dns-records.png)

## Processes: containers, user services and the machine

Homeflare also watches what else runs on the machine, whether or not it's behind a hostname:

- **Resources**: every 10 seconds the platform reads each running container's CPU, memory, network and disk counters from Podman's API, each systemd user service's from systemd (its cgroup: `CPUUsageNSec`, `MemoryCurrent`, `IOReadBytes`…; network only with `IPAccounting=yes`), and the machine's CPU and memory from `/proc`. The last hour stays in memory at that resolution; minute averages and peaks are kept on the platform's volume as long as logs (`HOMEFLARE_LOG_RETENTION`).
- **Output**: a container's stdout and stderr through Podman's API, and a user service's journal. The platform runs in a container, so for a journal it asks your systemd to run `journalctl --user` as a short-lived unit that writes to a file in `%t/homeflare` (mounted into the platform). Both can be followed live.

A service page gets Resources and Output tabs when Homeflare knows what runs it: the container or user service you picked when adding it, or, for addresses typed by hand, the container with that name, pod or published port. A Worker's Runtime tab shows its `homeflare-runtime-<app>` container the same way.

![A container's resources](docs/dashboard-process.png)

## Custom domains

Give an app more hostnames from the Dashboard (**Worker → Domains**), the API, or the Wrangler config's `routes`:

```jsonc
"routes": [{ "pattern": "tessera.example.com", "custom_domain": true }]
```

Hostnames from `routes` are added on deploy as internal domains; switch one to public in the Dashboard and later deploys keep that choice. Each domain is one of:

- **Internal**: Caddy serves it on your network with a Let's Encrypt certificate. Homeflare creates a DNS-only A record pointing at `HOMEFLARE_EDGE_IP` (set it to the Caddy machine's LAN address).
- **Public**: served on the internet through a Cloudflare Tunnel. Homeflare creates a proxied CNAME to the tunnel and adds the hostname to the tunnel's routes.

Homeflare only touches DNS records it created (they carry the comment "Managed by Homeflare"); an existing record for the hostname is reported as a conflict. Without `CF_API_TOKEN`, Homeflare configures Caddy and leaves DNS to you.

```sh
curl -X PUT -H "Authorization: Bearer $HOMEFLARE_TOKEN" -H 'content-type: application/json' \
  -d '{"app": "tessera", "exposure": "public"}' \
  https://api.homeflare.example.com/homeflare/v1/domains/tessera.example.com
```

Cloudflare's `/accounts/<id>/workers/domains` endpoints work too.

![Domains tab](docs/dashboard-domains.png)

### Public domains: the tunnel

1. Create a Cloudflare Tunnel (Zero Trust → Networks → Tunnels) and put its token in `TUNNEL_TOKEN`, then re-run `install.sh`.
2. Give `CF_API_TOKEN` Account → Cloudflare Tunnel → Edit.

Homeflare then owns the tunnel's public hostnames and replaces any added in the Cloudflare dashboard. For a hostname you'd rather manage by hand, add it to the tunnel yourself with service `http://localhost:8000` and map it to an app in `~/.config/homeflare/public.caddy`.

### Services

A service gives something that isn't a Worker a Homeflare hostname: `jellyfin.homeflare.example.com` → `host.containers.internal:8096`. Caddy serves it with the same certificate and DNS handling as Worker custom domains, on your network (internal) or through the Cloudflare Tunnel (public; only for apps with their own login). Addresses are `host:port`, or `https://host:port` for something that serves https itself (with an option to skip checking a self-signed certificate). Caddy runs in a container, so something on the same machine is `host.containers.internal:PORT`; containers on the `homeflare` network can use their container names. The S3 storage page offers an `s3.<domain>` service pointing at RustFS, for other machines on your network.

Adding a service starts from **Pick from this machine**: your rootless Podman containers (through Podman's API socket, which `install.sh` enables as `podman.socket`) with the addresses Caddy can reach them at (`host.containers.internal:<published port>`, or `<name>:<port>` for containers on the `homeflare` network), and your own systemd user services from `~/.config/systemd/user` (type their port). Picking one fills in the address, a hostname and a description. Homeflare's own containers aren't listed. Containers in a pod show the pod's published ports and networks (the pod's infra container holds them), and on the `homeflare` network a pod is reached by its name.

Each service has its own page with Metrics (requests by status, 5xx rate, median and 99th percentile duration) and Logs (every request, live or searched), from Caddy's access log, the same way as for Workers. Headers that look like credentials (`Authorization`, `Cookie`, anything with token, key, secret, session or password in its name) are stored as `REDACTED`, for services and Workers alike.

![A service's metrics](docs/dashboard-service.png)

### Routes

Rules in front of any hostname Homeflare serves (Worker domains, custom domains, services), checked in order before the hostname's own Worker or service:
- **Redirect** a path (`/old/*`) to a URL with 301, 302, 307 or 308, optionally adding the request's path and query.
- **Send to a Worker**: `example.com/api/*` to another Worker.
- **Send to an address**, as for services.

Paths use Caddy's patterns: `*` matches anything, as in `/blog/*` or `/*.pdf`. Rules can be switched off without deleting them, and they go when their hostname does.

### Your own Caddy config

`~/.config/homeflare/caddy.d/*.caddy` is imported by Homeflare's Caddyfile at the top level and never edited by Homeflare: whole site blocks, one file per site if you like, for anything Services and Routes don't cover (headers, basic auth, matchers). They can use the `(client_ip)` and `(worker_logs)` snippets. After editing, `systemctl --user reload homeflare-caddy`.

## Day-to-day

```sh
podman pod ps                                          # the homeflare pod
systemctl --user status homeflare-platform homeflare-caddy
systemctl --user status 'homeflare-runtime@*'          # all app runtimes
journalctl --user -u homeflare-runtime@hello -f        # an app's celld logs (Worker logs: the Logs tab)
systemctl --user restart homeflare-runtime@hello
podman run --rm --env-file ~/.config/homeflare/homeflare.env \
  localhost/homeflare-runtime:latest kv list sessions --bucket s3://homeflare-fleet/apps/hello
```

## Layout

| Path | What |
|---|---|
| `deploy/quadlet/` | Podman Quadlet units: network, `homeflare` pod (Caddy, platform, cloudflared), `homeflare-runtime@` template |
| `deploy/caddy/` | Caddy image (with Cloudflare DNS) and routing config; custom domains go in `~/.config/homeflare/edge/` |
| `deploy/runtime/` | celld + esbuild image |
| `deploy/scripts/` | install, check-bucket, deploy-app |
| `platform/` | Go control plane: Cloudflare-compatible API, deploys, secrets, runtime management |
| `dashboard/` | React + Kumo Dashboard, built into the platform image |
| `examples/` | Test Workers |

## License

[Unlicense](LICENSE). celld is Apache-2.0, by Deno Land Inc.
