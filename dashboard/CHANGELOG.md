# Changelog

## dashboard@0.3.0 (2026-12-06)

### Features

- the About page shows the Dashboard's version beside the platform's


## dashboard@0.2.0 (2026-12-05)

### Features

- About page with celld's version and source, and the changelogs
  celld's source and commit come from the runtime image's OCI labels; build_celld now sets them.

- show Homeflare's version in the Dashboard
  The release sets it from dispat; install.sh from git describe (platform@* tags).


## dashboard@0.1.0 (2026-12-05)

### Features

- link a Worker's working addresses

- honour workers_dev for a Worker's default domain

- Containers manager for plain Podman containers

- Queues and Media Transformations pages

- Git builds deploy static output without Wrangler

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

- storage pages for D1, R2 and Durable Objects

- Worker logs and wrangler tail

- warn on names Universal SSL won't cover
  Also publishes UDP 443 for HTTP/3.

- Worker variables via API, Dashboard and keep_vars

- wrangler deploy with assets, D1 and R2

- custom domains via Caddy and the Tunnel

- React + Kumo Dashboard for Workers and tokens

### Fixes

- Services picker gives pod members the pod's ports

- show the whole deploy command with the real domain
