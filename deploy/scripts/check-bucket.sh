#!/usr/bin/env bash
# Verify the fleet bucket works for celld: reachable, credentials valid, and
# conditional writes supported (create, reject-create, update, reject-stale).
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib.sh
. "$SCRIPT_DIR/lib.sh"

require_env_file
# With a bucket per app, check one: an app's (check-bucket.sh <app>) or a
# probe bucket, homeflare-check style, which is left in place.
bucket="$(app_bucket "${1:-check}")"
if bucket_per_app; then
  info "Making sure the bucket $bucket exists"
  ensure_bucket "$bucket"
fi

info "Checking $bucket"
# celld diagnose writes and deletes a small object under probe/ to test conditional writes.
podman run --rm --network homeflare --env-file "$HOMEFLARE_ENV_FILE" "$RUNTIME_IMAGE" \
  diagnose --bucket "$bucket"
