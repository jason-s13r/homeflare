#!/usr/bin/env bash
# Install Homeflare (network, Caddy, platform, runtime template) as rootless
# Podman Quadlets for the current user. Safe to re-run.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
DEPLOY_DIR="$(dirname "$SCRIPT_DIR")"
REPO_DIR="$(dirname "$DEPLOY_DIR")"
# shellcheck source=lib.sh
. "$SCRIPT_DIR/lib.sh"

command -v podman >/dev/null || die "podman is required"
podman_major="$(podman version --format '{{.Client.Version}}' | cut -d. -f1)"
[ "$podman_major" -ge 5 ] || die "Podman 5.0+ is required for Quadlet templates (found $podman_major.x)"

# 1. Config
mkdir -p "$HOMEFLARE_CONFIG_DIR"
if [ ! -f "$HOMEFLARE_ENV_FILE" ]; then
  install -m 600 "$DEPLOY_DIR/homeflare.env.example" "$HOMEFLARE_ENV_FILE"
  info "Created $HOMEFLARE_ENV_FILE"
  echo "    Fill it in, then run this script again."
  exit 0
fi
chmod 600 "$HOMEFLARE_ENV_FILE"
require_env_file

# Encryption key for Worker secrets: generated once, kept in the env file.
if [ -z "$(env_get HOMEFLARE_SECRET_KEY)" ]; then
  key="$(head -c 32 /dev/urandom | base64 | tr -d '\n')"
  sed -i '/^HOMEFLARE_SECRET_KEY=/d' "$HOMEFLARE_ENV_FILE"
  printf 'HOMEFLARE_SECRET_KEY=%s\n' "$key" >> "$HOMEFLARE_ENV_FILE"
  info "Generated HOMEFLARE_SECRET_KEY (back it up: without it, stored secrets can't be decrypted)"
fi

# The Caddyfile is managed by Homeflare; public.caddy is yours and is kept.
install -m 644 "$DEPLOY_DIR/caddy/Caddyfile" "$HOMEFLARE_CONFIG_DIR/Caddyfile"
[ -f "$HOMEFLARE_CONFIG_DIR/public.caddy" ] ||
  install -m 644 "$DEPLOY_DIR/caddy/public.caddy" "$HOMEFLARE_CONFIG_DIR/public.caddy"
# Custom domains: the platform writes these files. Caddy needs them to exist
# before the platform's first start.
mkdir -p "$HOMEFLARE_CONFIG_DIR/edge"
for f in sites.caddy public.caddy; do
  [ -f "$HOMEFLARE_CONFIG_DIR/edge/$f" ] || : > "$HOMEFLARE_CONFIG_DIR/edge/$f"
done

# 2. Images
info "Building $RUNTIME_IMAGE"
podman build -t "$RUNTIME_IMAGE" "$DEPLOY_DIR/runtime"
info "Building $CADDY_IMAGE"
podman build -t "$CADDY_IMAGE" "$DEPLOY_DIR/caddy"
info "Building $PLATFORM_IMAGE"
podman build -f "$REPO_DIR/platform/Containerfile" -t "$PLATFORM_IMAGE" "$REPO_DIR"

# 3. Quadlets
mkdir -p "$QUADLET_DIR"
install -m 644 "$DEPLOY_DIR/quadlet/homeflare.network" \
  "$DEPLOY_DIR/quadlet/platform.container" \
  "$DEPLOY_DIR/quadlet/runtime@.container" \
  "$QUADLET_DIR/"
http_port="$(env_get HOMEFLARE_HTTP_PORT)"; http_port="${http_port:-8880}"
https_port="$(env_get HOMEFLARE_HTTPS_PORT)"; https_port="${https_port:-8443}"
sed -e "s/^PublishPort=8880:80\$/PublishPort=${http_port}:80/" \
  -e "s/^PublishPort=8443:443\$/PublishPort=${https_port}:443/" \
  "$DEPLOY_DIR/quadlet/caddy.container" > "$QUADLET_DIR/caddy.container"
chmod 644 "$QUADLET_DIR/caddy.container"
if [ -n "$(env_get TUNNEL_TOKEN)" ]; then
  install -m 644 "$DEPLOY_DIR/quadlet/cloudflared.container" "$QUADLET_DIR/"
  with_tunnel=1
else
  rm -f "$QUADLET_DIR/cloudflared.container"
  with_tunnel=0
fi

# 4. Start
systemctl --user daemon-reload
systemctl --user restart platform.service caddy.service
[ "$with_tunnel" = 1 ] && systemctl --user restart cloudflared.service

# 5. Checks and hints
# Caddy is on high host ports; other devices reach it on 80/443 through a
# firewall redirect.
if command -v firewall-cmd >/dev/null &&
  ! firewall-cmd --query-forward-port=port=443:proto=tcp:toport="$https_port" >/dev/null 2>&1; then
  echo
  echo "hint: redirect ports 80/443 to Caddy ($http_port/$https_port) for other devices on your network:"
  echo "    sudo firewall-cmd --permanent --add-forward-port=port=80:proto=tcp:toport=$http_port"
  echo "    sudo firewall-cmd --permanent --add-forward-port=port=443:proto=tcp:toport=$https_port"
  echo "    sudo firewall-cmd --permanent --add-port=$http_port/tcp --add-port=$https_port/tcp"
  echo "    sudo firewall-cmd --reload"
  echo "    And for this machine's own connections: $SCRIPT_DIR/local-redirect.sh"
fi
if [ "$(loginctl show-user "$USER" -p Linger --value 2>/dev/null)" != "yes" ]; then
  echo
  echo "hint: run 'loginctl enable-linger $USER' so Homeflare starts at boot without a login."
fi

echo
info "Installed. Next:"
echo "    1. $SCRIPT_DIR/check-bucket.sh"
echo "    2. Open https://dash.$(env_get HOMEFLARE_DOMAIN) and create your user with the setup token from:"
echo "         journalctl --user -u platform | grep 'setup token'"
echo "    3. Deploy: see README (API upload, or $SCRIPT_DIR/deploy-app.sh <project-dir>)"
