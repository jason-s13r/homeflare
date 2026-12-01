#!/usr/bin/env bash
# Verify the fleet bucket works for celld: reachable, credentials valid, and
# conditional writes supported (create, reject-create, update, reject-stale).
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib.sh
. "$SCRIPT_DIR/lib.sh"

require_env_file
bucket="$(env_get HOMEFLARE_BUCKET)"

info "Checking $bucket"
# celld diagnose writes and deletes a small object under probe/ to test conditional writes.
podman run --rm --env-file "$HOMEFLARE_ENV_FILE" "$RUNTIME_IMAGE" \
  diagnose --bucket "$bucket/apps/_check"
