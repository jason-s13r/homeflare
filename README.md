# Homeflare

The Cloudflare-style PaaS for the lazy homelab. 😄

Homeflare runs Wrangler projects on your own machine: Workers, Durable Objects, KV, Queues, D1, R2, Workflows, Cron Triggers, Containers and static assets, behind Caddy with real TLS. `wrangler deploy` works against its Cloudflare-compatible API, and there's a Dashboard. The Dashboard also looks after the rest of the machine: your other containers, pods and services, with their logs, resource use and restarts.

![A Worker's metrics](docs/dashboard-metrics.png)

## How it works

```
browser ──▶ homeflare pod
             ├─ homeflare-caddy        *.<domain>, wildcard TLS
             │     ├─▶ homeflare-pool-<pool>-<n> workerd instances, many Workers each
             │     └─▶ platform                  api., dash. and mcp.<domain>
             ├─ homeflare-platform     API, Dashboard, MCP server, deploys, builds, logs
             ├─ homeflare-rustfs       S3 storage for pools (or a bucket of your own)
             └─ homeflare-cloudflared  optional: public domains through a Cloudflare Tunnel
```

Everything runs as rootless Podman Quadlets. Every Worker is served at `https://<app>.<domain>` and runs in a pool: stock [workerd](https://github.com/cloudflare/workerd) running many Workers that share the pool's D1, KV and R2. Each pool is an account in Cloudflare's API. Storage is S3: RustFS in the pod, or a bucket. A Worker can also run on [celld](docs/celld.md), one fleet per Worker.

## Install

Needs Linux with Podman 5+ and systemd, and a domain on Cloudflare DNS with `*.<domain>` pointing at the machine.

```sh
git clone https://github.com/jason-s13r/homeflare && cd homeflare
./deploy/scripts/install.sh               # first run writes ~/.config/homeflare/homeflare.env
$EDITOR ~/.config/homeflare/homeflare.env # each setting is explained in deploy/homeflare.env.example
./deploy/scripts/install.sh               # installs and starts everything
```

Then open `https://dash.<domain>` and sign up with the setup token from `journalctl --user -u homeflare-platform | grep 'setup token'`. [docs/install.md](docs/install.md) has the details: ports, starting at boot, day-to-day commands.

## Deploy a Worker

```sh
export CLOUDFLARE_API_BASE_URL=https://api.<domain>/client/v4
export CLOUDFLARE_API_TOKEN=<a token from API Tokens>
export CLOUDFLARE_ACCOUNT_ID=<an account ID from Pools>
npx wrangler deploy
```

Or connect a git repository in the Dashboard. [docs/usage.md](docs/usage.md) covers what works, what else Homeflare does, and how it differs from Cloudflare.

## Development

| Path | What |
|---|---|
| `platform/` | Go control plane: the Cloudflare-compatible API, deploys, builds, logs |
| `dashboard/` | React + [Kumo](https://github.com/cloudflare/kumo) Dashboard, built into the platform image |
| `deploy/` | Quadlet units, images and scripts |
| `examples/` | Test Workers |

```sh
(cd platform && go test ./...)
(cd dashboard && npm ci && npm run dev)  # proxies the API to HOMEFLARE_API (default http://127.0.0.1:8787)
./deploy/scripts/install.sh --build      # install images built from this checkout
```

Commits are conventional and drive releases: see [docs/releases.md](docs/releases.md).

## License

[Unlicense](LICENSE). celld is Apache-2.0, by Deno Land Inc.; workerd is Apache-2.0, by Cloudflare.
