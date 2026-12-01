# Homeflare

The Cloudflare-style PaaS for the lazy homelab. 😄

Self-hosted Cloudflare Workers, on your own machines.

Homeflare runs Wrangler projects with [celld](https://celld.dev) — Workers, Durable Objects, KV, Queues, D1, R2, Workflows, Cron Triggers and static assets — behind Caddy with real TLS, and (soon) a Cloudflare-compatible API and dashboard. See [SPEC.md](SPEC.md) for the full design.

> **Status: milestone 3.** Rootless Podman Quadlets, a Caddy edge, one celld runtime per app, the platform (Cloudflare-style API tokens, the account endpoints Wrangler checks, deploys, secrets, rollback, custom domains) and a Dashboard at `dash.<domain>`. `wrangler deploy` comes next.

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
- An **S3-compatible bucket with conditional writes**: Cloudflare R2, AWS S3, Tigris or MinIO. Backblaze B2, Hetzner, DigitalOcean Spaces and Garage don't work.
- A domain on **Cloudflare DNS** and an API token with Zone → DNS → Edit for it (used for certificates and custom domain records). Add Account → Cloudflare Tunnel → Edit for public custom domains.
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

Caddy listens on host ports 8880 (HTTP) and 8443 (HTTPS), since rootless Podman can't use ports below 1024. Change them with `HOMEFLARE_HTTP_PORT` / `HOMEFLARE_HTTPS_PORT` in `homeflare.env` if they're taken. Redirect 80 and 443 to them in the firewall, once (firewalld, as on Fedora and Bazzite):

```sh
sudo firewall-cmd --permanent --add-forward-port=port=80:proto=tcp:toport=8880
sudo firewall-cmd --permanent --add-forward-port=port=443:proto=tcp:toport=8443
sudo firewall-cmd --permanent --add-port=8880/tcp --add-port=8443/tcp
sudo firewall-cmd --reload
```

The redirect applies to traffic from other devices. For the Homeflare machine itself (including Workers calling other Homeflare URLs), run `./deploy/scripts/local-redirect.sh` once: it adds an nftables rule, as a system service, that sends the machine's own connections to `HOMEFLARE_EDGE_IP` on 80/443 to Caddy. `--remove` undoes it. Allowing rootless Podman to bind low ports (`net.ipv4.ip_unprivileged_port_start=80`) also works, but it lets any program on the machine take ports 80–1023.

To start Homeflare at boot without logging in: `loginctl enable-linger $USER`.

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

- **Workers**: every app with its runtime status, current version and URL.
- **Worker → Deployments**: history with the build each came from; roll back to any of them.
- **Worker → Domains**: the default domain plus custom domains; add one, switch it between internal and public, remove it.
- **Worker → Variables and Secrets**: add, replace and delete secrets (values are never shown again).
- **API Tokens**: create scoped tokens, see when they were last used, revoke them.

The Dashboard signs in with a session cookie and uses the same API as everything else.

![Workers list](docs/dashboard-workers.png)

## Deploy an app

Through the platform API (recommended) — upload the project as a tarball:

```sh
tar -czf - -C examples/hello-worker . | curl -X POST --data-binary @- \
  -H "Authorization: Bearer $HOMEFLARE_TOKEN" -H 'content-type: application/gzip' \
  https://api.homeflare.example.com/homeflare/v1/apps/hello/deployments
# add ?env=staging to deploy a Wrangler environment
```

The platform reads `wrangler.jsonc`, `wrangler.json` or `wrangler.toml`, adapts it for celld (takes `routes` for custom domains; strips `account_id`, `observability` and similar with warnings; rejects bindings that need Cloudflare's network such as Workers AI), deploys it, and starts `homeflare-runtime@hello` if needed. The app is then at `https://hello.homeflare.example.com`.

Every upload is kept as a build, so any deployment can be rolled back to (Dashboard, or `POST /homeflare/v1/apps/<app>/deployments/<id>/rollback`).

### Secrets

Secrets use Cloudflare's endpoints, so the shape matches `wrangler secret put`:

```sh
curl -X PUT -H "Authorization: Bearer $HOMEFLARE_TOKEN" -H 'content-type: application/json' \
  -d '{"name": "API_KEY", "text": "…", "type": "secret_text"}' \
  https://api.homeflare.example.com/client/v4/accounts/<account_id>/workers/scripts/hello/secrets
```

They're encrypted at rest with `HOMEFLARE_SECRET_KEY` (generated by `install.sh`; back it up). Changing a secret redeploys the app's current build so it takes effect, as on Cloudflare. Secrets set before the first deploy are applied when it happens.

### Differences from Cloudflare worth knowing
- celld vars are strings only: non-string `vars` are passed as JSON text.
- A `version_metadata` binding is a string holding the deployment ID.
- celld puts secrets into the deployment as plain values inside the fleet bucket (its trust boundary: bucket credentials already control everything).
- Routes map whole hostnames to an app. Path routes (`example.com/api/*`) and wildcard routes are reported as warnings and not served.

Without the platform, `./deploy/scripts/deploy-app.sh <project-dir>` deploys directly with celld (JSON configs with only celld-supported keys).

### Wrangler and other tools

The API answers the account and token endpoints Wrangler checks:

```sh
export CLOUDFLARE_API_BASE_URL=https://api.homeflare.example.com/client/v4
export CLOUDFLARE_API_TOKEN=<token>
curl -H "Authorization: Bearer $CLOUDFLARE_API_TOKEN" $CLOUDFLARE_API_BASE_URL/user/tokens/verify
```

`wrangler deploy` itself isn't supported yet (script upload is a later milestone).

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

## Day-to-day

```sh
podman pod ps                                          # the homeflare pod
systemctl --user status homeflare-platform homeflare-caddy
systemctl --user status 'homeflare-runtime@*'          # all app runtimes
journalctl --user -u homeflare-runtime@hello -f        # an app's logs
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
