# Homeflare

The Cloudflare-style PaaS for the lazy homelab. 😄

Homeflare runs Wrangler projects on your own machine with [celld](https://celld.dev): Workers, Durable Objects, KV, Queues, D1, R2, Workflows, Cron Triggers and static assets, behind Caddy with real TLS. `wrangler deploy` works against its Cloudflare-compatible API, and there's a Dashboard.

![Workers list](docs/dashboard-workers.png)

## How it works

```
browser ──▶ homeflare pod
             ├─ homeflare-caddy        *.<domain>, wildcard TLS
             │     ├─▶ homeflare-runtime-<app>   one celld per Worker, beside the pod
             │     └─▶ platform                  api.<domain>, dash.<domain>
             ├─ homeflare-platform     API, Dashboard, deploys, builds, logs
             └─ homeflare-cloudflared  optional: public domains through a Cloudflare Tunnel
```

Everything runs as rootless Podman Quadlets in `~/.config/containers/systemd/homeflare/`. Each Worker is its own celld fleet, stored in S3 (RustFS in the pod, or a bucket), and is served at `https://<app>.<domain>`. [SPEC.md](SPEC.md) has the full design.

## Requirements

- Linux with Podman 5+ and systemd (Fedora, Bazzite, …).
- A domain on Cloudflare DNS, and an API token with Zone → DNS → Edit (certificates and DNS records). Add Account → Cloudflare Tunnel → Edit for public domains.
- `*.<domain>` resolving to this machine: a DNS-only wildcard record to its LAN address is enough.
- Storage: RustFS in the pod, or an S3 bucket with conditional writes (R2, AWS S3, Tigris, MinIO).

## Install

```sh
git clone https://github.com/jason-s13r/homeflare && cd homeflare
./deploy/scripts/install.sh               # first run writes ~/.config/homeflare/homeflare.env
$EDITOR ~/.config/homeflare/homeflare.env # settings, each explained in deploy/homeflare.env.example
./deploy/scripts/install.sh               # pulls the release images (--build builds them), installs the units, starts everything
loginctl enable-linger $USER              # start at boot without logging in
```

Rootless Podman can't bind ports below 1024, so Caddy listens on 8880 and 8443. Forward 80 and 443 to them (`install.sh` prints the exact commands):

```sh
sudo firewall-cmd --permanent --add-forward-port=port=80:proto=tcp:toport=8880
sudo firewall-cmd --permanent --add-forward-port=port=443:proto=tcp:toport=8443
sudo firewall-cmd --permanent --add-forward-port=port=443:proto=udp:toport=8443
sudo firewall-cmd --permanent --add-port=8880/tcp --add-port=8443/tcp --add-port=8443/udp
sudo firewall-cmd --reload
./deploy/scripts/local-redirect.sh        # the same for the machine's own connections
```

Then open `https://dash.<domain>` and sign up with the setup token from `journalctl --user -u homeflare-platform | grep 'setup token'`. Setup also gives you an admin API token, shown once.

## Deploy a Worker

**With Wrangler**, as you would to Cloudflare. A shell function keeps plain `wrangler` talking to Cloudflare:

```sh
hf() {
  CLOUDFLARE_API_BASE_URL=https://api.<domain>/client/v4 \
  CLOUDFLARE_API_TOKEN="$(cat ~/.config/homeflare/wrangler-token)" \
  CLOUDFLARE_ACCOUNT_ID=<Homeflare's account id, on the API Tokens page> \
  "$@"
}

hf wrangler deploy
hf wrangler d1 migrations apply my-db --remote
hf wrangler tail my-worker
```

`deploy`, `versions`, `rollback`, `secret`, `tail`, `d1`, `kv` and `r2` work. Bindings: Durable Objects, D1, R2, KV, Queues, Workflows, Rate Limiting, Email Sending, Media Transformations, version metadata, vars, secrets and static assets; others are refused by name.

**From git**: connect a repository in the Dashboard (Create → Import a repository). Pushes build and deploy like Cloudflare's Workers Builds, found by polling or a webhook. A static site needs no Wrangler config.

**By upload**: `POST` a tarball of the project to `/homeflare/v1/apps/<app>/deployments`.

Every deployment keeps its build, so any can be rolled back to. Variables and secrets are set in the Dashboard or with Wrangler; secrets are encrypted with `HOMEFLARE_SECRET_KEY` (back it up).

## What else it does

- **Dashboard**: Workers with their metrics, logs, deployments, builds, domains, settings and an editor; D1, R2, Durable Objects, Queues and S3 browsers; account-wide logs and analytics; API tokens.
- **Logs**: every request, cron run and alarm with its console output and trace, live in the Dashboard or `wrangler tail`. Kept 7 days.
- **Custom domains**: internal (on your network) or public (through the Cloudflare Tunnel). Homeflare writes Caddy's config, the DNS record and the tunnel route.
- **Services and routes**: Homeflare hostnames for things that aren't Workers (`jellyfin.<domain>` → a port on this machine), and redirects or path routes in front of any hostname.
- **Processes**: CPU, memory and output of every container and user service on the machine.
- **DNS** (`HOMEFLARE_DNS=on`): a resolver for your LAN and tailnet that answers for Homeflare's names.
- **Media** (`HOMEFLARE_MEDIA=on`): ffmpeg for the `media` binding.
- **Backups** (`HOMEFLARE_BACKUP_BUCKET`): a daily rclone mirror of every fleet and the platform's state.

![A Worker's metrics](docs/dashboard-metrics.png)

## Differences from Cloudflare

- A D1 database, R2 bucket, KV namespace or queue belongs to the one Worker that binds it, and reaching its data (`d1 execute --remote`, `kv key get`, …) needs that Worker running.
- Path and wildcard routes aren't served; routes map whole hostnames. Routes from a config become custom domains and stay when they leave it.
- D1 results list columns alphabetically. `vars` are strings (others become JSON text).
- A queue has one consumer, and no pull consumers.
- WebCrypto can't import raw EC public keys; use JWK or SPKI.
- celld is [jason-s13r/celld](https://github.com/jason-s13r/celld), upstream's v0.6.3 plus the patches Homeflare needs (its `HOMEFLARE.md` lists them). `HOMEFLARE_CELLD_IMAGE` or `HOMEFLARE_CELLD_SOURCE` picks another.

## Day-to-day

```sh
systemctl --user status homeflare-platform homeflare-caddy 'homeflare-runtime@*'
journalctl --user -u homeflare-runtime@hello -f   # an app's celld (Worker logs: the Logs tab)
systemctl --user restart homeflare-runtime@hello
./deploy/scripts/install.sh                       # after a pull, or a homeflare.env change
```

## Layout

| Path | What |
|---|---|
| `platform/` | Go control plane: the Cloudflare-compatible API, deploys, builds, logs |
| `dashboard/` | React + [Kumo](https://github.com/cloudflare/kumo) Dashboard, built into the platform image |
| `deploy/` | Quadlet units, images (Caddy, runtime, builder, media) and scripts |
| `examples/` | Test Workers |

## Releases

Homeflare is versioned as one project: the platform and the Dashboard ship together and have no versions of their own. Each release is a `vX.Y.Z` tag with an entry in [CHANGELOG.md](CHANGELOG.md), its images on GHCR (`ghcr.io/jason-s13r/homeflare-*:X.Y.Z`), and a [GitHub release](https://github.com/jason-s13r/homeflare/releases) with the same images attached as OCI archives (`podman load -i homeflare-platform-X.Y.Z.tar.gz`). Releases run from Actions → Release, driven by conventional commits; [dispat.yaml](dispat.yaml) has the conventions.

## License

[Unlicense](LICENSE). celld is Apache-2.0, by Deno Land Inc.
