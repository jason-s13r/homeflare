#!/usr/bin/env bash
# Copies an app's data from its celld fleet bucket into the workerd pool the
# app now runs in: its Durable Objects (each under the name idFromName made it
# with), its D1 databases and its R2 objects. The fleet bucket is only read,
# so the app can go back to celld with its data as it was.
#
#   migrate-celld.sh APP [--bucket s3://NAME[/PREFIX]] [--replace] [--dry-run]
#
# Move the app into a pool first (its runtime: pool or pool:<name>). Without
# --replace, anything that already holds data in the pool is left as it is and
# reported. Needs a celld with `celld cell export`: CELLD_BIN, a celld binary
# built on this machine, or else the pinned celld image.
set -euo pipefail
# shellcheck source=lib.sh
. "$(dirname "$0")/lib.sh"

app="" bucket="" args=()
while [ $# -gt 0 ]; do
  case "$1" in
    --bucket) bucket="${2:?--bucket needs a value}"; shift 2 ;;
    --replace|--dry-run) args+=("$1"); shift ;;
    -h|--help) sed -n '2,13p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
    -*) die "unknown option $1" ;;
    *) [ -z "$app" ] || die "one app at a time"; app="$1"; shift ;;
  esac
done
[ -n "$app" ] || die "usage: migrate-celld.sh APP [--bucket s3://NAME] [--replace] [--dry-run]"
require_env_file
command -v node >/dev/null || die "node (22 or later) is needed"
bucket="${bucket:-$(app_bucket "$app")}"
endpoint="$(env_get S3_ENDPOINT)"
dir="${XDG_CACHE_HOME:-$HOME/.cache}/homeflare/migrate/$app-$(date +%Y%m%d%H%M%S)"
mkdir -p "$dir/cells" "$dir/r2"
info "Reading $bucket into $dir"

celld() {
  if [ -n "${CELLD_BIN:-}" ]; then
    podman run --rm --network homeflare --env-file "$HOMEFLARE_ENV_FILE" \
      -v "$CELLD_BIN:/usr/local/bin/celld:ro,Z" -v "$dir/cells:/out:Z" \
      --entrypoint /usr/local/bin/celld docker.io/library/debian:trixie-slim "$@"
  else
    podman run --rm --network homeflare --env-file "$HOMEFLARE_ENV_FILE" \
      -v "$dir/cells:/out:Z" --entrypoint celld "$(celld_pin)" "$@"
  fi
}

cells="$(celld cell list --all --bucket "$bucket" ${endpoint:+--endpoint "$endpoint"})"
for cell in $cells; do
  celld cell export "$cell" --out "/out/$cell.sqlite" --bucket "$bucket" ${endpoint:+--endpoint "$endpoint"} >&2 ||
    die "export $cell (a celld without \`cell export\`? set CELLD_BIN)"
done

# R2 objects are plain objects under r2/<bucket>/ with their metadata.
rclone() {
  podman run --rm --network homeflare --env-file "$HOMEFLARE_ENV_FILE" -v "$dir/r2:/r2:Z" \
    -e RCLONE_CONFIG_FLEET_TYPE=s3 -e RCLONE_CONFIG_FLEET_PROVIDER=Other -e RCLONE_CONFIG_FLEET_ENV_AUTH=true \
    -e RCLONE_CONFIG_FLEET_ENDPOINT="$endpoint" -e RCLONE_CONFIG_FLEET_REGION="$(env_get AWS_REGION)" \
    -e RCLONE_CONFIG_FLEET_FORCE_PATH_STYLE=true \
    "$RCLONE_IMAGE" "$@"
}
fleet="fleet:${bucket#s3://}"
rclone lsjson -R --files-only -M "$fleet/r2" > "$dir/r2.json" 2>/dev/null || echo '[]' > "$dir/r2.json"
rclone copy "$fleet/r2" /r2 2>/dev/null || true

token="${CLOUDFLARE_API_TOKEN:-$(sed -n 's/^CLOUDFLARE_API_TOKEN=//p' "$HOMEFLARE_CONFIG_DIR/wrangler.env" 2>/dev/null | tail -n 1)}"
[ -n "$token" ] || die "no API token: set CLOUDFLARE_API_TOKEN or put it in $HOMEFLARE_CONFIG_DIR/wrangler.env"
HOMEFLARE_API="${HOMEFLARE_API:-https://api.$(env_get HOMEFLARE_DOMAIN)}" CLOUDFLARE_API_TOKEN="$token" \
  node "$(dirname "$0")/../../platform/internal/convert/migrate-celld.mjs" "$app" "$dir" "${args[@]}"
