#!/usr/bin/env bash
# Build Homeflare's images and push them to a registry, tagged with a release
# version (and :latest for a stable one). The release workflow runs this as
# the platform package's publish stage; it works by hand too:
#
#   deploy/scripts/publish-images.sh 0.1.0 ghcr.io/jason-s13r
#
# Builds the images the way install.sh does. The runtime (and so the platform)
# sits on the celld pinned in deploy/runtime/Containerfile; CELLD_IMAGE names
# another (e.g. ghcr.io/jason-s13r/celld:main).
#
# Env: CELLD_IMAGE (optional), CHANNEL (stable by default; anything else gets
# no :latest), DRY_RUN=1 prints the podman commands instead of running them.
set -euo pipefail

version="${1:?usage: publish-images.sh <version> <registry prefix>}"
prefix="${2:?usage: publish-images.sh <version> <registry prefix>}"
prefix="${prefix%/}"
repo="$(cd "$(dirname "$0")/../.." && pwd)"
channel="${CHANNEL:-stable}"

run() { if [ "${DRY_RUN:-}" = 1 ]; then echo "+ $*"; else "$@"; fi; }

# publish <name> <podman build args…>: build homeflare-<name>, push its tags.
publish() {
  local name="$1"; shift
  local image="$prefix/homeflare-$name"
  local tags=(-t "$image:$version")
  [ "$channel" = stable ] && tags+=(-t "$image:latest")
  # Also as localhost/…:latest, which the platform's Containerfile builds FROM.
  echo "==> homeflare-$name $version"
  run podman build "${tags[@]}" -t "localhost/homeflare-$name:latest" "$@"
  run podman push "$image:$version"
  if [ "$channel" = stable ]; then run podman push "$image:latest"; fi
}

publish caddy "$repo/deploy/caddy"
publish builder "$repo/deploy/builder"
publish peertube-runner "$repo/deploy/peertube-runner"
publish media -f "$repo/deploy/media/Containerfile" "$repo"

runtime_args=()
[ -n "${CELLD_IMAGE:-}" ] && runtime_args+=(--build-arg "CELLD_IMAGE=$CELLD_IMAGE")
publish runtime "${runtime_args[@]}" "$repo/deploy/runtime"
publish platform -f "$repo/platform/Containerfile" --build-arg "HOMEFLARE_VERSION=$version" "$repo"
