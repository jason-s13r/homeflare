#!/usr/bin/env bash
# Deploy a Wrangler project as a Homeflare app and make sure its runtime is running.
#
#   deploy-app.sh <project-dir> [app-name]
#
# The app name defaults to "name" in wrangler.json/wrangler.jsonc. The app is
# served at https://<app-name>.<HOMEFLARE_DOMAIN>.
#
# Milestone 1 limits: wrangler.json/jsonc only, and the config must only use keys
# celld accepts (no "routes"). The platform will translate configs later.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib.sh
. "$SCRIPT_DIR/lib.sh"

[ $# -ge 1 ] || die "usage: $0 <project-dir> [app-name]"
project="$(cd "$1" && pwd)"
require_env_file
[ -f "$QUADLET_DIR/homeflare-runtime@.container" ] || die "runtime template not installed (run install.sh first)"

config=""
for f in wrangler.jsonc wrangler.json; do
  [ -f "$project/$f" ] && { config="$project/$f"; break; }
done
[ -n "$config" ] || die "no wrangler.jsonc or wrangler.json in $project (wrangler.toml isn't supported yet)"

app="${2:-}"
if [ -z "$app" ]; then
  # First "name" in the file; Wrangler configs put the Worker name at the top level.
  app="$(grep -oE '"name"[[:space:]]*:[[:space:]]*"[^"]+"' "$config" | head -n 1 | sed -E 's/.*"([^"]+)"$/\1/')"
fi
valid_app_name "$app" || die "invalid app name '$app' (1-45 lowercase letters, digits or inner hyphens)"

bucket="$(env_get HOMEFLARE_BUCKET)"
domain="$(env_get HOMEFLARE_DOMAIN)"

info "Deploying $project as '$app'"
podman run --rm --env-file "$HOMEFLARE_ENV_FILE" \
  -v "$project:/project:Z" -w /project \
  "$RUNTIME_IMAGE" deploy /project --bucket "$bucket/apps/$app"

# An instance symlink makes the runtime start at boot ([Install] in the template).
link="$QUADLET_DIR/homeflare-runtime@$app.container"
if [ ! -e "$link" ]; then
  ln -s "homeflare-runtime@.container" "$link"
  systemctl --user daemon-reload
fi

if systemctl --user is-active --quiet "homeflare-runtime@$app.service"; then
  # Running nodes pick up the new version at their next pointer poll; no restart needed.
  info "homeflare-runtime@$app is running; it will switch to the new version shortly"
else
  info "Starting homeflare-runtime@$app"
  systemctl --user start "homeflare-runtime@$app.service"
fi

echo
info "https://$app.$domain"
