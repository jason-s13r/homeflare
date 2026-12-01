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

# The Caddyfile is managed by Homeflare; public.caddy is yours and is kept.
install -m 644 "$DEPLOY_DIR/caddy/Caddyfile" "$HOMEFLARE_CONFIG_DIR/Caddyfile"
[ -f "$HOMEFLARE_CONFIG_DIR/public.caddy" ] ||
  install -m 644 "$DEPLOY_DIR/caddy/public.caddy" "$HOMEFLARE_CONFIG_DIR/public.caddy"

# 2. Images
info "Building $RUNTIME_IMAGE"
podman build -t "$RUNTIME_IMAGE" "$DEPLOY_DIR/runtime"
info "Building $CADDY_IMAGE"
podman build -t "$CADDY_IMAGE" "$DEPLOY_DIR/caddy"
info "Building $PLATFORM_IMAGE"
podman build -t "$PLATFORM_IMAGE" "$REPO_DIR/platform"

# 3. Quadlets
mkdir -p "$QUADLET_DIR"
install -m 644 "$DEPLOY_DIR/quadlet/homeflare.network" \
  "$DEPLOY_DIR/quadlet/caddy.container" \
  "$DEPLOY_DIR/quadlet/platform.container" \
  "$DEPLOY_DIR/quadlet/runtime@.container" \
  "$QUADLET_DIR/"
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
port_start="$(sysctl -n net.ipv4.ip_unprivileged_port_start 2>/dev/null || echo 1024)"
if [ "$port_start" -gt 80 ]; then
  echo
  echo "warning: rootless Podman can't bind ports 80/443 (ip_unprivileged_port_start=$port_start)."
  echo "    Fix: echo 'net.ipv4.ip_unprivileged_port_start=80' | sudo tee /etc/sysctl.d/90-homeflare.conf && sudo sysctl --system"
  echo "    Then: systemctl --user restart caddy"
fi
if [ "$(loginctl show-user "$USER" -p Linger --value 2>/dev/null)" != "yes" ]; then
  echo
  echo "hint: run 'loginctl enable-linger $USER' so Homeflare starts at boot without a login."
fi

echo
info "Installed. Next:"
echo "    1. $SCRIPT_DIR/check-bucket.sh"
echo "    2. First-time setup: get the one-time setup token with"
echo "         journalctl --user -u platform | grep 'setup token'"
echo "       then create your user and first API token:"
echo "         curl -X POST https://api.$(env_get HOMEFLARE_DOMAIN)/homeflare/v1/setup \\"
echo "           -H 'content-type: application/json' -d '{\"setup_token\":\"<token>\",\"username\":\"<you>\"}'"
echo "    3. Deploy: see README (API upload, or $SCRIPT_DIR/deploy-app.sh <project-dir>)"
