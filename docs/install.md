# Installing and running Homeflare

## Requirements

- Linux with Podman 5+ and systemd (Fedora, Bazzite, …).
- A domain on Cloudflare DNS, and an API token with Zone → DNS → Edit (certificates and DNS records). Add Account → Cloudflare Tunnel → Edit for public domains.
- `*.<domain>` resolving to this machine: a DNS-only wildcard record to its LAN address is enough. With `CF_API_TOKEN` and `HOMEFLARE_EDGE_IP` set, Homeflare adds `*.r2.<domain>` (R2's S3 API) itself; without them, add it too.
- Storage: RustFS in the pod, or an S3 bucket with conditional writes (R2, AWS S3, Tigris, MinIO).

## Install

```sh
git clone https://github.com/jason-s13r/homeflare && cd homeflare
./deploy/scripts/install.sh               # first run writes ~/.config/homeflare/homeflare.env
$EDITOR ~/.config/homeflare/homeflare.env # settings, each explained in deploy/homeflare.env.example
./deploy/scripts/install.sh               # pulls the release images (--build builds them), installs the units, starts everything
loginctl enable-linger $USER              # start at boot without logging in
```

The units go in `~/.config/containers/systemd/homeflare/`. `install.sh` is safe to re-run, and restarts only the services it changed.

## Ports

Rootless Podman can't bind ports below 1024, so Caddy listens on 8880 and 8443. Forward 80 and 443 to them (`install.sh` prints the exact commands):

```sh
sudo firewall-cmd --permanent --add-forward-port=port=80:proto=tcp:toport=8880
sudo firewall-cmd --permanent --add-forward-port=port=443:proto=tcp:toport=8443
sudo firewall-cmd --permanent --add-forward-port=port=443:proto=udp:toport=8443
sudo firewall-cmd --permanent --add-port=8880/tcp --add-port=8443/tcp --add-port=8443/udp
sudo firewall-cmd --reload
./deploy/scripts/local-redirect.sh        # the same for the machine's own connections
```

## First sign-in

Open `https://dash.<domain>` and sign up with the setup token from `journalctl --user -u homeflare-platform | grep 'setup token'`. Setup also gives you an admin API token, shown once.

Secrets are encrypted with `HOMEFLARE_SECRET_KEY` in `homeflare.env`: back it up.

## Day-to-day

```sh
systemctl --user status homeflare-platform homeflare-caddy 'homeflare-pool-*'
journalctl --user -u homeflare-pool-default-1 -f  # a pool instance (Worker logs: the Logs tab)
./deploy/scripts/install.sh                       # after a pull, or a homeflare.env change
```

Optional services, each switched on in `homeflare.env`:

- `HOMEFLARE_DNS=on`: a resolver for your LAN and tailnet that answers for Homeflare's names.
- `HOMEFLARE_MEDIA=on`: ffmpeg for the `media` and `images` bindings.
- `HOMEFLARE_BROWSER=on`: headless Chromium for the `browser` binding (Browser Rendering).
- `HOMEFLARE_CONTAINERS=on`: Durable Object containers on rootless Podman.
- `HOMEFLARE_BACKUP_BUCKET`: a daily rclone mirror of every bucket and the platform's state.

celld Workers have their own units: see [celld.md](celld.md).
