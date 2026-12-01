#!/usr/bin/env bash
# Shared helpers for Homeflare scripts. Source, don't run.

# shellcheck disable=SC2034  # used by the scripts that source this file
HOMEFLARE_CONFIG_DIR="${HOMEFLARE_CONFIG_DIR:-$HOME/.config/homeflare}"
HOMEFLARE_ENV_FILE="$HOMEFLARE_CONFIG_DIR/homeflare.env"
# Homeflare's units live in their own folder; Quadlet reads subfolders too.
QUADLET_BASE="${QUADLET_BASE:-$HOME/.config/containers/systemd}"
QUADLET_DIR="${QUADLET_DIR:-$QUADLET_BASE/homeflare}"
RUNTIME_IMAGE="localhost/homeflare-runtime:latest"
CADDY_IMAGE="localhost/homeflare-caddy:latest"
PLATFORM_IMAGE="localhost/homeflare-platform:latest"

die() { echo "error: $*" >&2; exit 1; }
info() { echo "==> $*"; }

# Read KEY from the env file without sourcing it (values may contain shell characters).
env_get() {
  local key="$1"
  [ -f "$HOMEFLARE_ENV_FILE" ] || return 0
  sed -n "s/^${key}=//p" "$HOMEFLARE_ENV_FILE" | tail -n 1
}

require_env_file() {
  [ -f "$HOMEFLARE_ENV_FILE" ] || die "missing $HOMEFLARE_ENV_FILE (run install.sh first)"
  local key
  for key in HOMEFLARE_DOMAIN HOMEFLARE_BUCKET AWS_ACCESS_KEY_ID AWS_SECRET_ACCESS_KEY; do
    [ -n "$(env_get "$key")" ] || die "$key is empty in $HOMEFLARE_ENV_FILE"
  done
}

# App names follow Worker naming: 1-63 lowercase letters, digits or inner hyphens.
valid_app_name() {
  [[ "$1" =~ ^[a-z0-9]([a-z0-9-]{0,43}[a-z0-9])?$ ]]  # fits homeflare-runtime-<app> in a DNS label
}
