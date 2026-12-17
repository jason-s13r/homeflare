# Changelog

## v0.11.0 (2026-12-17)

### Features

- start, stop, restart and update the images of your own containers, pods and user services

- split, compare and add custom charts, and save and share log filters

- add more time ranges and a custom from/to to every chart, log and issue view

- show Homeflare-wide usage on Home and drop the Usage page for each pool's own

- show each pool's Workers Free usage on its page, and name pools by their runtime on Usage

- put the diagram's expand toggle with its zoom controls, and name a Worker's pool in its box

- add a page for each pool, link Workers to their pool, and drop the Runtime tab for pool Workers

- list the homeflare pod under Pods with just its own containers

- add a public API hostname and a Webhooks page listing Workers built from git

- add finer permission groups and limit API tokens and MCP sign-ins to chosen pools and Workers

- accept MCP clients that sign in with a client ID metadata document (CIMD)

- add copy buttons and a domain and subdomain picker to the MCP page

### Fixes

- list a pod's published ports once in its diagram, not once per container

- sort Processes' pods and groups by their totals, and their containers within them

- keep the API, Dashboard, MCP and registry hostnames to their own paths

- serve the Dashboard's MCP page at dash/mcp instead of the MCP endpoint

- let the MCP sign-in page redirect back to the client after Allow

- keep S3 multipart parts in the pool's R2 store, so objects can exceed 5 GB


## v0.10.0 (2026-12-12)

### Features

- compare AI models side by side, and suggest Workers AI names to map them to

- add an S3 access dialog to R2 pages, with R2-only credentials and client setups

- serve R2's S3 API at <account or pool>.r2.<domain>, signed with API tokens

- serve an MCP server at mcp.<domain>, with OAuth sign-in and an optional public hostname

- run Images bindings on ffmpeg in homeflare-media

- run Browser Rendering bindings on headless Chromium in homeflare-browser

- run Workers AI bindings on Homeflare's model gateway, with any provider or Ollama

### Fixes

- give internal names under the domain no DNS records, relying on its wildcard

- remove a pool instance's volume with the instance


## v0.9.0 (2026-12-12)

### Features

- convert a celld Worker into its own workerd pool, with its data, from the Dashboard

- container changes redeploy a Worker once, and later versions open under their deployment

- celld Workers' D1, KV and R2 operations count toward Workers Free usage

- diagram links to bound D1 databases, Durable Object classes and KV namespaces

- browse Durable Object storage on celld Workers too

- nested diagrams in Cloudflare's Worker layout, each box opening in place

- Workers Free meters per pool and Homeflare-wide; Usage drops costs

- p90 and p95 durations, and Workers Free usage on resource pages

- Durable Object class pages with per-object invocations and a storage browser

- wrangler delete removes a Worker, keeping its data

- CLOUDFLARE_ACCOUNT_ID=celld_<worker> deploys a Worker into a celld pool of its own

- create D1, KV and R2 from their own pages, choosing the pool

- every account is a pool: workerd, or celld with one Worker named after it

- delete an empty pool and everything it holds

- create a pool from a new Worker, a move, or a Wrangler deploy to a new pool name

- copyable account IDs, and Wrangler setup with an account picker

- Secrets Store, read by pool Workers at run time

- pool Workers get Containers, with no workerd patch

- pool Workers get Media Transformations through homeflare-media

- pool Workers get Email Sending through the email relay

- pool Workers get Worker Loaders

- pool builds take Wrangler's define and module rules

- pool Workers get Workflows

- pool Workers get Queues

- pool Workers get cron triggers, rate limits and service bindings

- pool Workers get the Cache API, shared by the pool's instances

- migrate-celld.sh copies a Worker's celld data into its workerd pool

- R2 uploads keep x-amz-meta-* custom metadata

- import and export pool Workers' Durable Objects

- Pools and Usage pages, and moving Workers into pools from the Dashboard

- meter pool storage and report usage against Cloudflare's tiers

- cap each runtime's memory and tasks, relative to the machine

- KV editor, R2 browser and D1 console for pool storage

- run Workers in workerd pools that share D1, KV and R2

- sort logs by oldest or slowest, and filter by status, type, duration or any field

### Fixes

- a dead-letter queue lists its source queue as producer, and its Worker's diagram shows it

- don't rejoin a runtime network while it's being removed

- an account lists and deletes only its own queues

- a celld Worker made again under a deleted one's name gets its network

- install.sh restarts only the services it changed, so Workers keep serving

- deleting a celld Worker with its data also removes its local volume

- the api host serves only the API and redirects anything else to dash

- own hostnames beat the default domain's off rule; env file accounts win in homeflare-wrangler

- read D1 bindings' database_id as newer Wrangler writes it

- draw idle cells in the fleet grid with a visible fill and border

- count every stored cell in the fleet grid, green only for those in memory

- stop stacking the deployment stats and Process buttons on narrow screens

- drop the hints beside the sidebar's group labels


## v0.8.0 (2026-12-10)

### Features

- a Disk usage page shows the machine's and RustFS's disks, images, volumes and buckets

- an App metrics tab charts a process's Prometheus endpoint, opt-in per process

- a Bindings page lists every Worker's bindings by type

- services and pods get an Issues tab; a pod's merges its Workers' and services' issues

- Home shows what needs attention, your pods, and this machine's CPU, memory and busiest process

- Pods groups by Quadlet application, with each app's volumes, networks and stopped units

- each Worker runtime gets its own network, so runtimes can't reach celld or its secrets

- process pages show any Quadlet file, read through Podman's quadlet API

- every Metrics tab charts requests, CPU, memory, network and disk over one range

- the account menu gains a Homeflare system page, and the Pods page lists only your own

- each pod or network group gets Overview, Metrics, Logs, Output and summed Resources tabs

- pods and containers sharing a network group like a Worker, with a page and diagram

- global logs and analytics cover services and this machine's processes, not just Workers

- services and processes get an Overview diagram of the container, unit, pod and mounts

- the Worker's start, restart and stop buttons sit in one row

- KV and Workflows pages, and rate limit, email and service bindings show what they point at

- logs gain a time range, an events histogram to zoom by dragging, group-by counts and field filters

- the Deployments tab opens with the active deployment's traffic, error rate and duration

- an Issues tab groups a Worker's exceptions, 5xx responses and scanner probes, to resolve or ignore

- sidebar grouped by what runs it, and an account menu at the top right

- the phone's top bar names Homeflare beside the breadcrumbs, and diagram boxes start open

- a new Homeflare mark, a roof over a flame, in place of the menu-like bars

- breadcrumbs sit in a slim top bar, and the diagram starts at 4:3 with a More button

- the Worker diagram stacks the celld fleet and its storage under the Worker

- the celld fleet box draws its cells as a 5 by 20 grid, each square 1% of them

- the Worker diagram pans and zooms on one layout, with its celld fleet and storage

- a Worker's Overview draws it as a diagram: domains, crons and queues into it, its bindings out

- install.sh --build puts dispat preview's unreleased entry in the About page's changelog

- start, stop and restart a Worker from its Runtime tab; Settings keeps archive and delete

- a Worker regroups into 7 tabs, and its code editor moves to its own /edit page

- each Worker and Service tab is its own URL, and old ?tab= links redirect

- analytics list the top paths and exceptions, each linked to its logs

- prune expired sessions and build tokens hourly; hide expired node leases
  The Tokens page removes expired API tokens in one go. celld keeps expired node leases as tombstones and retires them itself, so the Runtime tab hides them behind a toggle.

### Fixes

- Disk usage folds untagged images into one row, shows more rows and fits phones

- memory in use excludes the page cache, disk use mirrors df, and Busiest is per core

- joining a runtime's network that another join just joined isn't an error

- a pod's containers are indented under it in the processes list

- pod rows drop the 'pod' prefix, and pod and process tables fit a phone

- podless containers named after a pod join its group, so homeflare-dns shows with Homeflare

- the diagram pane keeps one height, and stops refitting once you touch it

- wide tables scroll sideways on phones, and a page's tab stays in its URL


## v0.7.0 (2026-12-07)

### Features

- release Homeflare as one versioned project, with its images attached to each GitHub release
  The platform and the Dashboard ship as one version, vX.Y.Z; the About page shows one version and one changelog.


Homeflare's releases. Up to v0.6.1 the platform and the Dashboard were released
as separate packages (platform@ and dashboard@ tags); their entries are merged
under the platform's version, which was Homeflare's.


## v0.6.1 (2026-12-06)

### Fixes

- install.sh fetches the release tags before choosing the images


## v0.6.0 (2026-12-06)

### Features

- install.sh --build builds the images instead of HOMEFLARE_IMAGES=build

- install.sh pulls the release's images from GHCR; HOMEFLARE_IMAGES=build builds them


## v0.5.0 (2026-12-06)

### Features

- the About page shows the Dashboard's version beside the platform's


## v0.4.0 (2026-12-06)

### Features

- git builds are one-off Podman containers, not transient systemd units

- install.sh prunes old images and the celld images it no longer uses

- the Release builds and publishes the pinned celld when GHCR lacks it

### Fixes

- publish celld as homeflare-celld, a package of this repository

- the Release doesn't publish the PeerTube runner, palm's alone

- pin celld as jason-s13r/celld:<commit>, the fork's own package

- run celld 7edf3d00c5e8, which removes containers once they exit


## v0.3.0 (2026-12-05)

### Features

- run privileged container classes on another user's Podman

### Fixes

- run celld ee3f48e1f928, the image GitHub built

- run celld 46ee9a6fbca8, which keeps the privileged engine's network namespace

- run celld 08fe855ae984, where CI containers no longer shed every cell
  Containers get their own memory budget, CELLD_CONTAINER_MEMORY_MB.


## v0.2.0 (2026-12-05)

### Features

- About page with celld's version and source, and the changelogs
  celld's source and commit come from the runtime image's OCI labels; build_celld now sets them.

- show Homeflare's version in the Dashboard
  The release sets it from dispat; install.sh from git describe (platform@* tags).


## v0.1.0 (2026-12-05)

### Features

- Workers' containers reach Workers on this machine

- honour workers_dev for a Worker's default domain

- hold a D1 database in its own Worker until a Worker binds it
  Lets migrations run before the first deploy, as on Cloudflare.

- container registry and Wrangler's /containers API

- Containers manager for plain Podman containers

- Containers for Workers on celld's container engine

- Rate Limiting and Email Sending bindings

- Workflows API for wrangler deploy

- real version_metadata, queue and media APIs

- Media Transformations and the media binding

- Git builds deploy static output without Wrangler

- accept assets-only Worker uploads from wrangler deploy

- Queues API, Dashboard vars reach celld, foreign D1 ids

- Homeflare runs the LAN and tailnet DNS resolver

- Processes for containers, services and the machine

- logs and metrics for Services

- pick services from local containers and user units

- account home with Logs, Analytics and Builds

- Services, Routes and caddy.d

- S3 storage manager

- create push webhooks through git accounts

- Worker restart, stop/start, archive and delete

- git accounts, repository picker and branch dropdown

- public webhook hostname, toggled in the Dashboard

- Git deploys built on push or poll

- create a Worker and edit it in the Dashboard

- Runtime tab and Fleet storage page

- Overview and Metrics tabs, phone layout

- real client IPs for Workers
  Trust tunnel headers, set CF-Connecting-IP, opt-in pasta forwarder.

- a bucket per app, RustFS in the pod, offsite backups

- routes on deploy, D1 params/imports/exports, KV API

- storage pages for D1, R2 and Durable Objects

- Worker logs and wrangler tail

- warn on names Universal SSL won't cover
  Also publishes UDP 443 for HTTP/3.

- Worker variables via API, Dashboard and keep_vars

- wrangler deploy with assets, D1 and R2

- /accounts/{id}/tokens/verify for account-owned tokens

- custom domains via Caddy and the Tunnel

- React + Kumo Dashboard for Workers and tokens

- Worker secrets, stored builds with rollback, Dashboard login

- Cloudflare-style API tokens, account endpoints and API deploys

- link a Worker's working addresses

- Queues and Media Transformations pages

### Fixes

- let the runtime reach its own containers through the fence

- run celld's fence in Podman's rootless netns

- list the newest version's bindings with DO namespace ids

- keep script upload module types as Wrangler rules

- Services picker gives pod members the pod's ports

- show the whole deploy command with the real domain
