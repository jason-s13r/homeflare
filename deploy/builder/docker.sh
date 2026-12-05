#!/usr/bin/env bash
# `docker` in Homeflare's builder image: podman-remote on the Podman socket
# at CONTAINER_HOST (the user's Podman, which homeflare-wrangler mounts), so
# Wrangler and project scripts build, push and pull with the host's Podman.
# It smooths the few places podman-remote answers differently from Docker:
#   - build: Docker's --load, --provenance, --sbom and --output are dropped
#     (Podman keeps what it builds), and a Dockerfile on stdin (-f -) is
#     written to a file first;
#   - manifest inspect -v REF: Docker's descriptor ({"Descriptor": {digest,
#     mediaType, size}}), read from the registry with the credentials
#     `docker login` stored.
set -euo pipefail

if [ "${1:-}" = buildx ] && [ "${2:-}" = build ]; then shift; fi

case "${1:-}" in
build)
	shift
	args=()
	while [ $# -gt 0 ]; do
		case "$1" in
		--load | --push=false | --provenance=* | --sbom=* | --output=*) ;;
		--provenance | --sbom | --output) shift ;;
		-f | --file)
			if [ "${2:-}" = - ]; then
				file="$(mktemp "${TMPDIR:-/tmp}/Dockerfile.XXXXXX")"
				cat >"$file"
				args+=(-f "$file")
			else
				args+=("$1" "$2")
			fi
			shift
			;;
		*) args+=("$1") ;;
		esac
		shift
	done
	exec podman-remote build "${args[@]}"
	;;
manifest)
	if [ "${2:-}" = inspect ]; then
		shift 2
		ref=""
		for a in "$@"; do case "$a" in -v | --verbose | --insecure) ;; *) ref="$a" ;; esac; done
		[ -n "$ref" ] || { echo "docker manifest inspect: no image" >&2; exit 1; }
		host="${ref%%/*}"
		rest="${ref#*/}"
		if [[ "$rest" == *@* ]]; then
			repo="${rest%@*}" reference="${rest#*@}"
		elif [[ "${rest##*/}" == *:* ]]; then
			repo="${rest%:*}" reference="${rest##*:}"
		else
			repo="$rest" reference=latest
		fi
		authfile="${REGISTRY_AUTH_FILE:-${XDG_RUNTIME_DIR:-/run/user/$(id -u)}/containers/auth.json}"
		auth=()
		if [ -f "$authfile" ]; then
			basic="$(jq -r --arg h "$host" '.auths[$h].auth // empty' "$authfile")"
			[ -z "$basic" ] || auth=(-H "Authorization: Basic $basic")
		fi
		headers="$(curl -fsS -I "${auth[@]}" \
			-H 'Accept: application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.v2+json, application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json' \
			"https://$host/v2/$repo/manifests/$reference" | tr -d '\r')" || { echo "no such manifest: $ref" >&2; exit 1; }
		header() { sed -n "s/^$1: *//Ip" <<<"$headers" | tail -n 1; }
		jq -n --arg ref "$ref" --arg type "$(header content-type)" --arg digest "$(header docker-content-digest)" --arg size "$(header content-length)" \
			'{Ref: $ref, Descriptor: {mediaType: $type, digest: $digest, size: ($size | tonumber? // 0)}}'
		exit 0
	fi
	;;
esac
exec podman-remote "$@"
