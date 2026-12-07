# Changelog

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
