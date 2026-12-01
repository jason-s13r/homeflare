# Homeflare

The Cloudflare-style PaaS for the lazy homelab. 😄

Self-hosted Cloudflare Workers, on your own machines.

Homeflare runs Wrangler projects with [celld](https://celld.dev) — Workers, Durable Objects, KV, Queues, D1, R2, Workflows, Cron Triggers and static assets — behind Caddy with real TLS, and (soon) a Cloudflare-compatible API and dashboard. See [SPEC.md](SPEC.md) for the full design.

> **Status: milestone 2 in progress.** Rootless Podman Quadlets, a Caddy edge, one celld runtime per app, and the first slice of the platform: setup, Cloudflare-style API tokens, the account endpoints Wrangler checks, and deploys through the API. The dashboard comes next.

## How it works

```
browser ──▶ caddy (*.homeflare.example.com, wildcard TLS)
               ├─▶ runtime-<app>:8080   (one celld per app)
               │        └─▶ fleet bucket: apps/<app>/…
               └─▶ platform:8787        (api.homeflare.example.com)
                        └─▶ celld deploy + starts runtime@<app> via systemd
```

- Each app is its own celld fleet, stored under `apps/<app>/` in one S3-compatible bucket.
- `https://<app>.<HOMEFLARE_DOMAIN>` routes to that app's runtime automatically.
- Optional: a Cloudflare Tunnel exposes chosen apps on public hostnames.

## Requirements

- Linux with **Podman 5+** and systemd (e.g. Bazzite, Fedora).
- An **S3-compatible bucket with conditional writes**: Cloudflare R2, AWS S3, Tigris or MinIO. Backblaze B2, Hetzner, DigitalOcean Spaces and Garage don't work.
- A domain on **Cloudflare DNS** and an API token with Zone → DNS → Edit for it (used for wildcard certificates).
- DNS for `*.<HOMEFLARE_DOMAIN>` (covers `api.` too) pointing at the Caddy machine.

## Install

```sh
git clone https://github.com/jason-s13r/homeflare
cd homeflare
./deploy/scripts/install.sh            # first run creates ~/.config/homeflare/homeflare.env
$EDITOR ~/.config/homeflare/homeflare.env
./deploy/scripts/install.sh            # builds images, installs Quadlets, starts Caddy
./deploy/scripts/check-bucket.sh       # verifies the bucket supports what celld needs
```

Rootless Podman can't bind ports 80/443 by default. Allow it once:

```sh
echo 'net.ipv4.ip_unprivileged_port_start=80' | sudo tee /etc/sysctl.d/90-homeflare.conf
sudo sysctl --system
systemctl --user restart caddy
```

To start Homeflare at boot without logging in: `loginctl enable-linger $USER`.

### DNS for the default domain

Point `*.<HOMEFLARE_DOMAIN>` at the machine running Caddy. The simplest option is a grey-cloud (DNS only) wildcard A record in Cloudflare pointing to its LAN IP: every device on your network resolves it with no local DNS server, and it stays unreachable from outside. If it doesn't resolve at home, allow-list the domain in your router's DNS-rebinding protection.

## First-time setup

The platform prints a one-time setup token until the first user exists:

```sh
journalctl --user -u platform | grep 'setup token'
curl -X POST https://api.homeflare.example.com/homeflare/v1/setup \
  -H 'content-type: application/json' \
  -d '{"setup_token": "<token>", "username": "you"}'
```

The response includes an admin API token (shown once). Use it as a bearer token; create narrower tokens with the Cloudflare-style `POST /client/v4/user/tokens`.

## Deploy an app

Through the platform API (recommended) — upload the project as a tarball:

```sh
tar -czf - -C examples/hello-worker . | curl -X POST --data-binary @- \
  -H "Authorization: Bearer $HOMEFLARE_TOKEN" -H 'content-type: application/gzip' \
  https://api.homeflare.example.com/homeflare/v1/apps/hello/deployments
# add ?env=staging to deploy a Wrangler environment
```

The platform reads `wrangler.jsonc`, `wrangler.json` or `wrangler.toml`, adapts it for celld (strips `routes`, `account_id`, `observability` and similar with warnings; rejects bindings that need Cloudflare's network such as Workers AI), deploys it, and starts `runtime@hello` if needed. The app is then at `https://hello.homeflare.example.com`.

Differences from Cloudflare worth knowing:
- celld vars are strings only: non-string `vars` are passed as JSON text.
- A `version_metadata` binding is a string holding the deployment ID.
- `routes` / custom domains are reported back but not served yet (edge management comes later).
- Secrets aren't supported yet.

Without the platform, `./deploy/scripts/deploy-app.sh <project-dir>` deploys directly with celld (JSON configs with only celld-supported keys).

### Wrangler and other tools

The API answers the account and token endpoints Wrangler checks:

```sh
export CLOUDFLARE_API_BASE_URL=https://api.homeflare.example.com/client/v4
export CLOUDFLARE_API_TOKEN=<token>
curl -H "Authorization: Bearer $CLOUDFLARE_API_TOKEN" $CLOUDFLARE_API_BASE_URL/user/tokens/verify
```

`wrangler deploy` itself isn't supported yet (script upload is a later milestone).

## Expose an app publicly (optional)

1. Create a Cloudflare Tunnel and put its token in `TUNNEL_TOKEN`, then re-run `install.sh`.
2. In the tunnel's settings, add a public hostname (e.g. `worker-0001.example.com`) with service `http://caddy:8000`.
3. Map the hostname to an app in `~/.config/homeflare/public.caddy`:
   ```
   map {host} {public_app} {
       worker-0001.example.com  hello
       default ""
   }
   ```
4. `systemctl --user restart caddy`

Only hostnames listed there are served through the tunnel.

## Day-to-day

```sh
systemctl --user status 'runtime@*'          # all app runtimes
journalctl --user -u runtime@hello -f        # an app's logs
systemctl --user restart runtime@hello
podman run --rm --env-file ~/.config/homeflare/homeflare.env \
  localhost/homeflare-runtime:latest kv list sessions --bucket s3://homeflare-fleet/apps/hello
```

## Layout

| Path | What |
|---|---|
| `deploy/quadlet/` | Podman Quadlet units: network, Caddy, `runtime@` template, cloudflared |
| `deploy/caddy/` | Caddy image (with Cloudflare DNS) and routing config |
| `deploy/runtime/` | celld + esbuild image |
| `deploy/scripts/` | install, check-bucket, deploy-app |
| `platform/` | Go control plane: Cloudflare-compatible API, deploys, runtime management |
| `examples/` | Test Workers |

## License

[Unlicense](LICENSE). celld is Apache-2.0, by Deno Land Inc.
