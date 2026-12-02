#!/usr/bin/env bash
# Move an existing Homeflare from its S3 bucket (R2, AWS, ...) into RustFS in
# the pod, with a bucket per app. Safe to re-run until it finishes.
#
#   1. Starts homeflare-rustfs (generating its credentials).
#   2. Stops the platform and every app runtime (celld uploads what it hasn't
#      yet as it stops).
#   3. Copies each app's fleet from the old bucket into homeflare-<app>.
#   4. Points homeflare.env at RustFS (the old file is kept as
#      homeflare.env.before-rustfs) and runs install.sh, which starts
#      everything again.
#
# The old bucket isn't changed or deleted. Once the apps work, remove it
# yourself, or keep it as a copy.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
DEPLOY_DIR="$(dirname "$SCRIPT_DIR")"
# shellcheck source=lib.sh
. "$SCRIPT_DIR/lib.sh"

require_env_file
[ "$(env_get S3_ENDPOINT)" != "$RUSTFS_ENDPOINT" ] || die "already on RustFS ($RUSTFS_ENDPOINT)"

old_bucket="$(env_get HOMEFLARE_BUCKET)"
old_endpoint="$(env_get S3_ENDPOINT)"
old_region="$(env_get AWS_REGION)"
old_key="$(env_get AWS_ACCESS_KEY_ID)"
old_secret="$(env_get AWS_SECRET_ACCESS_KEY)"
mapfile -t apps < <(installed_apps)

backup="$HOMEFLARE_ENV_FILE.before-rustfs"
[ -f "$backup" ] || install -m 600 "$HOMEFLARE_ENV_FILE" "$backup"

# 1. RustFS
if [ -z "$(env_get RUSTFS_SECRET_KEY)" ]; then
  env_set RUSTFS_ACCESS_KEY homeflare
  env_set RUSTFS_SECRET_KEY "$(head -c 30 /dev/urandom | base64 | tr -d '\n/+=')"
  info "Generated RustFS credentials"
fi
install -m 644 "$DEPLOY_DIR/quadlet/homeflare-rustfs.container" "$QUADLET_DIR/"
systemctl --user daemon-reload
systemctl --user start homeflare-rustfs.service
sleep 5 # RustFS starts in seconds; rclone retries if it's still coming up

# 2. Stop
info "Stopping the platform and ${#apps[@]} app runtime(s)"
systemctl --user stop homeflare-platform.service
for app in "${apps[@]}"; do
  systemctl --user stop "homeflare-runtime@$app.service"
done

# 3. Copy
old_location() {
  case "$old_bucket" in
    *"{app}"*) echo "${old_bucket//\{app\}/$1}" ;;
    *) echo "${old_bucket%/}/apps/$1" ;;
  esac
}
case "$old_endpoint" in
  *r2.cloudflarestorage.com*) old_provider=Cloudflare ;;
  "") old_provider=AWS ;;
  *) old_provider=Other ;;
esac
# rclone with both stores configured: old: (the current bucket) and new: (RustFS).
rclone_both() {
  podman run --rm --network homeflare \
    -e RCLONE_CONFIG_OLD_TYPE=s3 -e RCLONE_CONFIG_OLD_PROVIDER="$old_provider" \
    -e RCLONE_CONFIG_OLD_ENDPOINT="$old_endpoint" -e RCLONE_CONFIG_OLD_REGION="${old_region:-us-east-1}" \
    -e RCLONE_CONFIG_OLD_ACCESS_KEY_ID="$old_key" -e RCLONE_CONFIG_OLD_SECRET_ACCESS_KEY="$old_secret" \
    -e RCLONE_CONFIG_NEW_TYPE=s3 -e RCLONE_CONFIG_NEW_PROVIDER=Other \
    -e RCLONE_CONFIG_NEW_ENDPOINT="$RUSTFS_ENDPOINT" -e RCLONE_CONFIG_NEW_REGION=us-east-1 -e RCLONE_CONFIG_NEW_FORCE_PATH_STYLE=true \
    -e RCLONE_CONFIG_NEW_ACCESS_KEY_ID="$(env_get RUSTFS_ACCESS_KEY)" -e RCLONE_CONFIG_NEW_SECRET_ACCESS_KEY="$(env_get RUSTFS_SECRET_KEY)" \
    "$RCLONE_IMAGE" "$@"
}
for app in "${apps[@]}"; do
  from="$(old_location "$app")"; from="${from#s3://}"
  to="homeflare-$app"
  info "Copying $app: $from -> RustFS $to"
  rclone_both mkdir "new:$to"
  rclone_both sync "old:$from" "new:$to" --checksum --transfers 8 --stats-one-line --stats 30s
done

# 4. Switch and start again
env_set HOMEFLARE_STORAGE rustfs
env_set S3_ENDPOINT "$RUSTFS_ENDPOINT"
env_set AWS_REGION us-east-1
env_set AWS_ACCESS_KEY_ID "$(env_get RUSTFS_ACCESS_KEY)"
env_set AWS_SECRET_ACCESS_KEY "$(env_get RUSTFS_SECRET_KEY)"
env_set HOMEFLARE_BUCKET "$RUSTFS_BUCKET"
for app in "${apps[@]}"; do
  write_runtime_dropin "$app"
done
"$SCRIPT_DIR/install.sh"
for app in "${apps[@]}"; do
  systemctl --user start "homeflare-runtime@$app.service"
done

echo
info "Done. Apps now keep their data in RustFS (homeflare-<app> buckets)."
echo "    The old bucket ($old_bucket) is unchanged; delete it once you're happy, or keep it as a copy."
echo "    The previous settings are in $backup."
