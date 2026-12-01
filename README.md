# Homeflare

The Cloudflare-style PaaS for the lazy homelab. 😄

Self-hosted Cloudflare Workers, on your own machines.

Homeflare runs Wrangler projects with [celld](https://celld.dev) — Workers, Durable Objects, KV, Queues, D1, R2, Workflows, Cron Triggers and static assets — behind Caddy with real TLS, and (soon) a Cloudflare-compatible API and dashboard. See [SPEC.md](SPEC.md) for the full design.

> **Status: milestone 1.** A hand-run stack: rootless Podman Quadlets, a Caddy edge and one celld runtime per app, deployed with a script. The platform API and dashboard come next.

## How it works

```
browser ──▶ caddy (*.homeflare.example.com, wildcard TLS)
               └─▶ runtime-<app>:8080   (one celld per app)
                        └─▶ fleet bucket: apps/<app>/…
```

- Each app is its own celld fleet, stored under `apps/<app>/` in one S3-compatible bucket.
- `https://<app>.<HOMEFLARE_DOMAIN>` routes to that app's runtime automatically.
- Optional: a Cloudflare Tunnel exposes chosen apps on public hostnames.

## Requirements

- Linux with **Podman 5+** and systemd (e.g. Bazzite, Fedora).
- An **S3-compatible bucket with conditional writes**: Cloudflare R2, AWS S3, Tigris or MinIO. Backblaze B2, Hetzner, DigitalOcean Spaces and Garage don't work.
- A domain on **Cloudflare DNS** and an API token with Zone → DNS → Edit for it (used for wildcard certificates).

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

## Deploy an app

```sh
./deploy/scripts/deploy-app.sh examples/hello-worker
# ==> https://hello.homeflare.example.com
```

The app name comes from `name` in `wrangler.jsonc` (or pass it as the second argument). Re-running the script deploys a new version; the running runtime switches to it without a restart.

Milestone 1 limits:
- `wrangler.json` / `wrangler.jsonc` only (no `wrangler.toml`).
- Only keys celld accepts — remove `routes`, `observability` and similar. See celld's [Wrangler configuration](https://github.com/denoland/celld/blob/main/docs/cloudflare-compat.md#wrangler-configuration).
- Secrets go in `vars` for now.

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
| `examples/` | Test Workers |

## License

[Unlicense](LICENSE). celld is Apache-2.0, by Deno Land Inc.
