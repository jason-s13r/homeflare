#!/usr/bin/env bash
# Build Homeflare's images and push them to a registry, tagged with a release
# version (and :latest for a stable one). The release workflow runs this as
# Homeflare's publish stage; it works by hand too:
#
#   deploy/scripts/publish-images.sh 0.1.0 ghcr.io/jason-s13r
#
# Builds the images the way install.sh does. The runtime (and so the platform)
# sits on the celld pinned in deploy/runtime/Containerfile; CELLD_IMAGE names
# another, used as it is. A pinned image the registry lacks is built from
# jason-s13r/celld at its commit and pushed.
#
# Env: CELLD_IMAGE (optional), CHANNEL (stable by default; anything else gets
# no :latest), DRY_RUN=1 prints the podman commands instead of running them,
# IMAGES_NOTE names a file that gets a Markdown list of the pushed images and
# their digests (the release workflow adds it to the GitHub release),
# ASSETS_DIR names a folder that gets each image as a gzipped OCI archive,
# homeflare-<name>-<version>.tar.gz, plus SHA256SUMS (the release attaches
# them; `podman load -i` reads one).
set -euo pipefail

version="${1:?usage: publish-images.sh <version> <registry prefix>}"
prefix="${2:?usage: publish-images.sh <version> <registry prefix>}"
prefix="${prefix%/}"
repo="$(cd "$(dirname "$0")/../.." && pwd)"
channel="${CHANNEL:-stable}"

run() { if [ "${DRY_RUN:-}" = 1 ]; then echo "+ $*"; else "$@"; fi; }

note="${IMAGES_NOTE:-}"
assets="${ASSETS_DIR:-}"
if [ -n "$note" ]; then printf '## Images\n\n' >"$note"; fi
# noted <image:tag> [digest file]: one line of the images list.
noted() {
  [ -n "$note" ] || return 0
  local digest=""
  if [ -s "${2:-}" ]; then digest=" (\`$(cat "$2")\`)"; fi
  printf -- '- `%s`%s\n' "$1" "$digest" >>"$note"
}

# publish <name> <podman build args…>: build homeflare-<name>, push its tags.
publish() {
  local name="$1"; shift
  local image="$prefix/homeflare-$name"
  local tags=(-t "$image:$version")
  [ "$channel" = stable ] && tags+=(-t "$image:latest")
  # Also as localhost/…:latest, which the platform's Containerfile builds FROM.
  echo "==> homeflare-$name $version"
  run podman build "${tags[@]}" -t "localhost/homeflare-$name:latest" "$@"
  local digest
  digest="$(mktemp)"
  run podman push --digestfile "$digest" "$image:$version"
  if [ "$channel" = stable ]; then run podman push "$image:latest"; fi
  noted "$image:$version" "$digest"
  rm -f "$digest"
  saved "$name" "$image:$version"
}

# saved <name> <image:tag>: the image as an OCI archive in ASSETS_DIR.
saved() {
  [ -n "$assets" ] || return 0
  local file="$assets/homeflare-$1-$version.tar"
  run podman save --format oci-archive -o "$file" "$2"
  run gzip -f "$file"
}

publish caddy "$repo/deploy/caddy"
publish builder "$repo/deploy/builder"
publish media -f "$repo/deploy/media/Containerfile" "$repo"
publish browser -f "$repo/deploy/browser/Containerfile" "$repo"

# celld: the image pinned in deploy/runtime/Containerfile. The first release
# that needs it builds it from jason-s13r/celld at its commit and pushes it
# (when the pin is in this registry); later releases pull it.
# shellcheck source=lib.sh
. "$repo/deploy/scripts/lib.sh"
celld="${CELLD_IMAGE:-$(celld_pin)}"
echo "==> celld $celld"
if [ -n "${CELLD_IMAGE:-}" ]; then
  : # used as it is: the runtime's build pulls it
elif [ "${DRY_RUN:-}" = 1 ]; then
  echo "+ ensure_celld $celld (pull, else build it and push it)"
else
  got="$(ensure_celld "$celld")"
  if [ "$got" = built ] && [[ "$celld" == "$prefix/"* ]]; then
    # GHCR links a package to the repository its OCI source names: this one
    # (the homeflare-celld package is Homeflare's). celld's own source and
    # commit stay in homeflare.celld.*, which the About page reads.
    echo "FROM $celld" | podman build -q -t "$celld" -f - \
      --label "org.opencontainers.image.source=https://github.com/jason-s13r/homeflare" >/dev/null
    podman push "$celld"
  fi
fi
noted "$celld"
publish runtime --build-arg "CELLD_IMAGE=$celld" "$repo/deploy/runtime"
publish platform -f "$repo/platform/Containerfile" --build-arg "HOMEFLARE_VERSION=$version" "$repo"

if [ -n "$assets" ] && [ "${DRY_RUN:-}" != 1 ]; then
  (cd "$assets" && sha256sum homeflare-*.tar.gz >SHA256SUMS)
fi
