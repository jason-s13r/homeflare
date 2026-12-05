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
BUILDER_IMAGE="localhost/homeflare-builder:latest"
MEDIA_IMAGE="localhost/homeflare-media:latest"
RUNNER_IMAGE="localhost/homeflare-peertube-runner:latest"
MEDIA_URL="http://homeflare-media:8080"

die() { echo "error: $*" >&2; exit 1; }
info() { echo "==> $*"; }
warn() { echo "warning: $*" >&2; }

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

# Set KEY=value in the env file, replacing any earlier lines for KEY.
env_set() {
  local key="$1" value="$2"
  sed -i "/^${key}=/d" "$HOMEFLARE_ENV_FILE"
  printf '%s=%s\n' "$key" "$value" >> "$HOMEFLARE_ENV_FILE"
}

# The fleet location for an app: HOMEFLARE_BUCKET with {app} replaced (a
# bucket per app), or <HOMEFLARE_BUCKET>/apps/<app> (one shared bucket).
app_bucket() {
  local bucket
  bucket="$(env_get HOMEFLARE_BUCKET)"
  case "$bucket" in
    *"{app}"*) echo "${bucket//\{app\}/$1}" ;;
    *) echo "${bucket%/}/apps/$1" ;;
  esac
}

# The runtime drop-in that tells homeflare-runtime@<app> its fleet bucket.
# The platform rewrites it with more settings; this is enough to start.
write_runtime_dropin() {
  local app="$1" dir="$QUADLET_DIR/homeflare-runtime@$1.container.d"
  mkdir -p "$dir"
  printf '[Service]\nEnvironment=HOMEFLARE_APP_BUCKET=%s\n' "$(app_bucket "$app")" > "$dir/10-homeflare.conf"
  chmod 600 "$dir/10-homeflare.conf"
}

# Apps with a runtime instance on this machine.
installed_apps() {
  local link app
  for link in "$QUADLET_DIR"/homeflare-runtime@?*.container; do
    [ -L "$link" ] || continue
    app="$(basename "$link" .container)"
    echo "${app#homeflare-runtime@}"
  done
}

RUSTFS_ENDPOINT="http://homeflare:9000"
RUSTFS_BUCKET="s3://homeflare-{app}"

RCLONE_IMAGE="docker.io/rclone/rclone:1.76"

# Create a fleet bucket (for a bucket per app) unless it exists. Runs rclone
# on the homeflare network, so it reaches RustFS at homeflare:9000.
ensure_bucket() {
  local name="${1#s3://}"
  name="${name%%/*}"
  podman run --rm --network homeflare --env-file "$HOMEFLARE_ENV_FILE" \
    -e RCLONE_CONFIG_FLEET_TYPE=s3 -e RCLONE_CONFIG_FLEET_PROVIDER=Other -e RCLONE_CONFIG_FLEET_ENV_AUTH=true \
    -e RCLONE_CONFIG_FLEET_ENDPOINT="$(env_get S3_ENDPOINT)" -e RCLONE_CONFIG_FLEET_REGION="$(env_get AWS_REGION)" \
    -e RCLONE_CONFIG_FLEET_FORCE_PATH_STYLE=true \
    "$RCLONE_IMAGE" mkdir "fleet:$name"
}

bucket_per_app() {
  case "$(env_get HOMEFLARE_BUCKET)" in *"{app}"*) return 0 ;; *) return 1 ;; esac
}

# Build celld from a git source (HOMEFLARE_CELLD_SOURCE, at
# HOMEFLARE_CELLD_REF) with the repository's own Dockerfile, and print the
# image's name. The checkout uses this machine's git credentials, so a private
# repository works over SSH. An image already built for the commit is reused.
# Runs in a subshell with errexit, since a command substitution drops it.
build_celld() (
  set -euo pipefail
  local source="$1" ref src commit image profile
  ref="$(env_get HOMEFLARE_CELLD_REF)"; ref="${ref:-main}"
  profile="$(env_get HOMEFLARE_CELLD_PROFILE)"; profile="${profile:-release}"
  src="${XDG_CACHE_HOME:-$HOME/.cache}/homeflare/celld-src"
  if [ -d "$src/.git" ] && [ "$(git -C "$src" remote get-url origin)" = "$source" ]; then
    git -C "$src" fetch --quiet origin "$ref" >&2
  else
    rm -rf "$src"
    mkdir -p "$(dirname "$src")"
    git clone --quiet "$source" "$src" >&2
    git -C "$src" fetch --quiet origin "$ref" >&2
  fi
  git -C "$src" checkout --quiet --detach FETCH_HEAD >&2
  commit="$(git -C "$src" rev-parse --short=12 HEAD)"
  image="localhost/homeflare-celld:$commit-$profile"
  # Where it came from, for the Dashboard's About page.
  local labels=(--label "org.opencontainers.image.source=$source"
    --label "org.opencontainers.image.revision=$(git -C "$src" rev-parse HEAD)")
  if podman image exists "$image"; then
    info "Using $image" >&2
    if [ -z "$(podman image inspect --format '{{index .Labels "org.opencontainers.image.source"}}' "$image")" ]; then
      echo "FROM $image" | podman build -q "${labels[@]}" -t "$image" -f - >/dev/null
    fi
  else
    info "Building celld $commit ($profile profile; a release build takes a while)" >&2
    podman build -t "$image" "${labels[@]}" \
      --build-arg "CELLD_COMMIT=$(git -C "$src" rev-parse HEAD)" \
      --build-arg "CELLD_PROFILE=$profile" \
      "$src" >&2
  fi
  printf '%s\n' "$image"
)
