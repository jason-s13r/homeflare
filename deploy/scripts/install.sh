#!/usr/bin/env bash
# Install Homeflare (network, Caddy, platform, runtime template) as rootless
# Podman Quadlets for the current user. Safe to re-run.
#
#   install.sh           the images of the newest Homeflare release this
#                        checkout has (its v tag), pulled from GHCR
#   install.sh --build   the images built from this checkout, for changes not
#                        released yet
set -euo pipefail

images_mode=release
for arg in "$@"; do
  case "$arg" in
    --build) images_mode=build ;;
    -h | --help) sed -n '2,8s/^# \{0,1\}//p' "$0"; exit 0 ;;
    *) echo "error: unknown argument $arg (see --help)" >&2; exit 2 ;;
  esac
done

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
DEPLOY_DIR="$(dirname "$SCRIPT_DIR")"
REPO_DIR="$(dirname "$DEPLOY_DIR")"
# shellcheck source=lib.sh
. "$SCRIPT_DIR/lib.sh"

command -v podman >/dev/null || die "podman is required"
podman_major="$(podman version --format '{{.Client.Version}}' | cut -d. -f1)"
[ "$podman_major" -ge 5 ] || die "Podman 5.0+ is required for Quadlet templates (found $podman_major.x)"

# What the services ran on before this install, so that only those it changes
# restart (see 4. Start): a unit with its drop-ins, and homeflare.env.
unit_sum() { { cat "$QUADLET_DIR/$1" "$QUADLET_DIR/$1.d"/*.conf 2>/dev/null || true; } | sha256sum; }
declare -A unit_before
for u in homeflare.pod homeflare.network homeflare-rustfs.container homeflare-platform.container homeflare-caddy.container homeflare-cloudflared.container; do
  unit_before[$u]="$(unit_sum "$u")"
done
env_before="$(sha256sum < "$HOMEFLARE_ENV_FILE" 2>/dev/null || true)"

# 1. Config
mkdir -p "$HOMEFLARE_CONFIG_DIR"
if [ ! -f "$HOMEFLARE_ENV_FILE" ]; then
  install -m 600 "$DEPLOY_DIR/homeflare.env.example" "$HOMEFLARE_ENV_FILE"
  info "Created $HOMEFLARE_ENV_FILE"
  echo "    Fill it in, then run this script again."
  exit 0
fi
chmod 600 "$HOMEFLARE_ENV_FILE"

# Fleet storage: RustFS in the pod (HOMEFLARE_STORAGE=rustfs), or the S3
# bucket in the env file.
storage="$(env_get HOMEFLARE_STORAGE)"
if [ "$storage" = rustfs ]; then
  if [ "$(env_get S3_ENDPOINT)" != "$RUSTFS_ENDPOINT" ] && [ -n "$(installed_apps)" ]; then
    die "apps already keep their data in $(env_get HOMEFLARE_BUCKET); run $SCRIPT_DIR/switch-to-rustfs.sh to move them into RustFS"
  fi
  if [ -z "$(env_get RUSTFS_SECRET_KEY)" ]; then
    env_set RUSTFS_ACCESS_KEY homeflare
    env_set RUSTFS_SECRET_KEY "$(head -c 30 /dev/urandom | base64 | tr -d '\n/+=')"
    info "Generated RustFS credentials (RUSTFS_ACCESS_KEY / RUSTFS_SECRET_KEY)"
  fi
  # celld, the platform and backups read the usual S3 settings.
  env_set S3_ENDPOINT "$RUSTFS_ENDPOINT"
  env_set AWS_REGION us-east-1
  env_set AWS_ACCESS_KEY_ID "$(env_get RUSTFS_ACCESS_KEY)"
  env_set AWS_SECRET_ACCESS_KEY "$(env_get RUSTFS_SECRET_KEY)"
  env_set HOMEFLARE_BUCKET "$RUSTFS_BUCKET"
fi
require_env_file

# Encryption key for Worker secrets: generated once, kept in the env file.
if [ -z "$(env_get HOMEFLARE_SECRET_KEY)" ]; then
  key="$(head -c 32 /dev/urandom | base64 | tr -d '\n')"
  sed -i '/^HOMEFLARE_SECRET_KEY=/d' "$HOMEFLARE_ENV_FILE"
  printf 'HOMEFLARE_SECRET_KEY=%s\n' "$key" >> "$HOMEFLARE_ENV_FILE"
  info "Generated HOMEFLARE_SECRET_KEY (back it up: without it, stored secrets can't be decrypted)"
fi

# The Caddyfile is managed by Homeflare; public.caddy is yours and is kept.
install -m 644 "$DEPLOY_DIR/caddy/Caddyfile" "$HOMEFLARE_CONFIG_DIR/Caddyfile"
[ -f "$HOMEFLARE_CONFIG_DIR/public.caddy" ] ||
  install -m 644 "$DEPLOY_DIR/caddy/public.caddy" "$HOMEFLARE_CONFIG_DIR/public.caddy"
# caddy.d/*.caddy is yours: extra sites and snippets, imported by the Caddyfile.
mkdir -p "$HOMEFLARE_CONFIG_DIR/caddy.d"
[ -e "$HOMEFLARE_CONFIG_DIR/caddy.d/README" ] || cat > "$HOMEFLARE_CONFIG_DIR/caddy.d/README" <<'README'
Files here ending in .caddy are imported by Homeflare's Caddyfile, at the
top level: add whole site blocks, one file per site if you like. They can
use the (client_ip) and (worker_logs) snippets. Homeflare never edits them.
Most things fit Services and Routes in the Dashboard instead.
After editing: systemctl --user reload homeflare-caddy
README
# Custom domains: the platform writes these files. Caddy needs them to exist
# before the platform's first start.
mkdir -p "$HOMEFLARE_CONFIG_DIR/edge"
for f in sites.caddy public.caddy rules.caddy container-sites.caddy container-rules.caddy; do
  [ -f "$HOMEFLARE_CONFIG_DIR/edge/$f" ] || : > "$HOMEFLARE_CONFIG_DIR/edge/$f"
done

# 2. Images
# Pulled from GHCR (the release's), or built from the checkout with --build. A
# custom celld (HOMEFLARE_CELLD_SOURCE or HOMEFLARE_CELLD_IMAGE) builds
# homeflare-runtime and homeflare-platform here either way, on that celld.
celld_source="$(env_get HOMEFLARE_CELLD_SOURCE)"
celld_image="$(env_get HOMEFLARE_CELLD_IMAGE)"
core_mode="$images_mode"
if [ "$images_mode" = release ]; then
  # The release tags: `git pull origin main` brings a release's commit but not
  # its tag, and without it the previous release's images would be pulled.
  git -C "$REPO_DIR" fetch -q origin 'refs/tags/v*:refs/tags/v*' 2>/dev/null ||
    warn "couldn't fetch the release tags from origin; using the ones this checkout has"
  tag="$(git -C "$REPO_DIR" describe --tags --abbrev=0 --match 'v[0-9]*' 2>/dev/null)" ||
    die "no v release tag in $REPO_DIR: git fetch --tags, or run install.sh --build"
  release="${tag#v}"
  past="$(git -C "$REPO_DIR" rev-list --count "$tag..HEAD")"
  info "Homeflare $release (images from $IMAGE_REGISTRY)"
  [ "$past" -gt 0 ] && warn "this checkout is $past commits past $tag; those aren't in the images (install.sh --build builds them)"
  if [ -n "$celld_source$celld_image" ]; then
    info "A custom celld: building homeflare-runtime and homeflare-platform here"
    core_mode=build
  fi
fi

# image <mode> <var> <name> <podman build args…>: pull homeflare-<name> of the
# release, or build it from the checkout as localhost/homeflare-<name>:latest,
# and set <var> to the image.
image() {
  local mode="$1" var="$2" name="$3"; shift 3
  local ref
  if [ "$mode" = release ]; then
    ref="$IMAGE_REGISTRY/homeflare-$name:$release"
    info "Pulling $ref"
    podman pull -q "$ref" >/dev/null || die "couldn't pull $ref (install.sh --build builds it here)"
  else
    ref="localhost/homeflare-$name:latest"
    info "Building $ref"
    podman build -t "$ref" "$@"
  fi
  printf -v "$var" '%s' "$ref"
}

if [ "$core_mode" = build ]; then
  # celld: one built from HOMEFLARE_CELLD_SOURCE, else HOMEFLARE_CELLD_IMAGE,
  # else the image pinned in deploy/runtime/Containerfile (pulled, or built
  # here from jason-s13r/celld at its commit when it isn't published).
  if [ -n "$celld_source" ]; then
    celld_ref="$(env_get HOMEFLARE_CELLD_REF)"
    celld_profile="$(env_get HOMEFLARE_CELLD_PROFILE)"
    celld_image="$(build_celld "$celld_source" "${celld_ref:-main}" "${celld_profile:-release}")"
  elif [ -z "$celld_image" ]; then
    celld_image="$(celld_pin)"
    ensure_celld "$celld_image" >/dev/null
  fi
  info "celld: $celld_image"
  # The version the Dashboard shows: Homeflare's release tag, as git
  # describes this checkout (0.1.0, or 0.1.0-3-gabc1234 past it), else
  # dev-<commit>.
  homeflare_version="$(git -C "$REPO_DIR" describe --tags --match 'v[0-9]*' 2>/dev/null)" &&
    homeflare_version="${homeflare_version#v}" ||
    homeflare_version="dev-$(git -C "$REPO_DIR" rev-parse --short HEAD 2>/dev/null || echo unknown)"
  info "Homeflare $homeflare_version (built here)"
else
  # The release's runtime carries its celld.
  celld_image="$(celld_pin)"
fi
# The platform's image builds FROM localhost/homeflare-runtime:latest.
image "$core_mode" RUNTIME_IMAGE runtime --build-arg "CELLD_IMAGE=$celld_image" "$DEPLOY_DIR/runtime"
changelog_args=()
if [ "$core_mode" = build ]; then
  # The About page's changelog, with what this checkout would release on top:
  # dispat preview's entry, headed by the version built. A file in the build
  # context, ignored by git and removed after the build: never committed.
  preview_file="$REPO_DIR/.changelog-preview.md"
  if ! command -v dispat >/dev/null; then
    warn "dispat isn't installed: the About page's changelog stops at the last release"
  elif notes="$(cd "$REPO_DIR" && dispat preview -p homeflare --quiet-parser 2>/dev/null)" && [ -n "$notes" ]; then
    {
      head -n 1 "$REPO_DIR/CHANGELOG.md"
      echo
      # "## v0.8.0 (stable)" -> "## v0.8.0 (unreleased, 0.7.0-6-gabc1234)"
      printf '%s\n' "$notes" | sed -E "1s/^(## [^ ]+).*/\1 (unreleased, ${homeflare_version:-this checkout})/"
      echo
      tail -n +2 "$REPO_DIR/CHANGELOG.md"
    } > "$preview_file"
    trap 'rm -f "$preview_file"' EXIT
    changelog_args=(--build-arg "CHANGELOG=.changelog-preview.md")
    info "Changelog: the last release plus dispat preview's unreleased entry"
  else
    warn "dispat preview had nothing or failed: the About page's changelog stops at the last release"
  fi
fi
image "$core_mode" PLATFORM_IMAGE platform -f "$REPO_DIR/platform/Containerfile" \
  --build-arg "HOMEFLARE_VERSION=${homeflare_version:-}" "${changelog_args[@]}" "$REPO_DIR"
rm -f "${preview_file:-}"
image "$images_mode" CADDY_IMAGE caddy "$DEPLOY_DIR/caddy"
in_use=("$RUNTIME_IMAGE" "$PLATFORM_IMAGE" "$CADDY_IMAGE")
if [ "$(env_get HOMEFLARE_BUILDS)" != off ]; then
  image "$images_mode" BUILDER_IMAGE builder "$DEPLOY_DIR/builder"
  in_use+=("$BUILDER_IMAGE")
fi
media="$(env_get HOMEFLARE_MEDIA)"
if [ "$media" = on ]; then
  image "$images_mode" MEDIA_IMAGE media -f "$REPO_DIR/deploy/media/Containerfile" "$REPO_DIR"
  in_use+=("$MEDIA_IMAGE")
fi
browser="$(env_get HOMEFLARE_BROWSER)"
if [ "$browser" = on ]; then
  image "$images_mode" BROWSER_IMAGE browser -f "$REPO_DIR/deploy/browser/Containerfile" "$REPO_DIR"
  in_use+=("$BROWSER_IMAGE")
fi
# Each build leaves the previous images and build stages untagged, a gigabyte
# or more each time. Those older than a day go (recent ones are the next
# build's cache), and so do the Homeflare and celld images this install no
# longer uses (one a container still runs stays, until the next install).
if [ "$(env_get HOMEFLARE_PRUNE_IMAGES)" != off ]; then
  info "Pruning old images (HOMEFLARE_PRUNE_IMAGES=off keeps them)"
  podman images --format '{{.Repository}}:{{.Tag}}' |
    grep -E '^(localhost|ghcr.io/jason-s13r)/homeflare-(celld|runtime|platform|caddy|builder|media):' |
    grep -vxF -e "$celld_image" "${in_use[@]/#/-e}" |
    xargs -r -n1 podman rmi >/dev/null 2>&1 || true
  podman image prune -f --filter until=24h >/dev/null || warn "podman image prune failed"
fi

# 3. Quadlets, in their own folder ($QUADLET_DIR)
mkdir -p "$QUADLET_DIR"

# Earlier installs put unprefixed units (caddy, platform, runtime@<app>...)
# straight in $QUADLET_BASE. Stop those and remove them; only files that
# mention Homeflare are touched, so other units with the same names are safe.
old_units=()
migrate_apps=()
for link in "$QUADLET_BASE"/runtime@?*.container; do
  [ -L "$link" ] && [ "$(readlink "$link")" = "runtime@.container" ] || continue
  app="$(basename "$link" .container)"; app="${app#runtime@}"
  old_units+=("runtime@$app.service")
  migrate_apps+=("$app")
done
old_files=()
for f in homeflare.network caddy.container platform.container cloudflared.container runtime@.container; do
  old="$QUADLET_BASE/$f"
  if [ -f "$old" ] && [ ! -L "$old" ] && grep -qi homeflare "$old"; then
    old_files+=("$old")
    case "$f" in runtime@.container) ;; *.container) old_units+=("${f%.container}.service") ;; esac
  fi
done
if [ ${#old_units[@]} -gt 0 ] || [ ${#old_files[@]} -gt 0 ]; then
  info "Moving Homeflare's units into $QUADLET_DIR"
  [ ${#old_units[@]} -gt 0 ] && systemctl --user stop "${old_units[@]}" 2>/dev/null || true
  for app in "${migrate_apps[@]}"; do
    rm -f "$QUADLET_BASE/runtime@$app.container"
    ln -sfn homeflare-runtime@.container "$QUADLET_DIR/homeflare-runtime@$app.container"
  done
  rm -f "${old_files[@]}"
fi

install -m 644 "$DEPLOY_DIR/quadlet/homeflare.network" \
  "$DEPLOY_DIR/quadlet/homeflare-caddy.container" \
  "$DEPLOY_DIR/quadlet/homeflare-platform.container" \
  "$DEPLOY_DIR/quadlet/homeflare-runtime@.container" \
  "$QUADLET_DIR/"
# The standalone workerd runtime is gone (workerd runs in pools).
rm -f "$QUADLET_DIR/homeflare-workerd@.container"
http_port="$(env_get HOMEFLARE_HTTP_PORT)"; http_port="${http_port:-8880}"
https_port="$(env_get HOMEFLARE_HTTPS_PORT)"; https_port="${https_port:-8443}"
# Ports below 1024 need rootless Podman to be allowed to bind them.
low_port=$(( http_port < https_port ? http_port : https_port ))
if [ "$low_port" -lt 1024 ]; then
  start="$(sysctl -n net.ipv4.ip_unprivileged_port_start 2>/dev/null || echo 1024)"
  [ "$start" -le "$low_port" ] || die "Caddy is set to port $low_port, but rootless Podman can't bind ports below $start. Allow it once:
    echo 'net.ipv4.ip_unprivileged_port_start=$low_port' | sudo tee /etc/sysctl.d/90-homeflare-ports.conf
    sudo sysctl --system
(any program on this machine can then use ports $low_port and up), or set HOMEFLARE_HTTP_PORT/HOMEFLARE_HTTPS_PORT back to 8880/8443."
fi
sed -e "s/^PublishPort=8880:80\$/PublishPort=${http_port}:80/" \
  -e "s/^PublishPort=8443:443\$/PublishPort=${https_port}:443/" \
  -e "s|^PublishPort=8443:443/udp\$|PublishPort=${https_port}:443/udp|" \
  "$DEPLOY_DIR/quadlet/homeflare.pod" > "$QUADLET_DIR/homeflare.pod"
chmod 644 "$QUADLET_DIR/homeflare.pod"
if [ -n "$(env_get TUNNEL_TOKEN)" ]; then
  install -m 644 "$DEPLOY_DIR/quadlet/homeflare-cloudflared.container" "$QUADLET_DIR/"
  with_tunnel=1
else
  rm -f "$QUADLET_DIR/homeflare-cloudflared.container"
  with_tunnel=0
fi
# celld's node lease. Each runtime renews it in the fleet bucket and halts if a
# renewal doesn't land in time (a quarter of the TTL per attempt), which on one
# busy machine (CI containers, RustFS slow under load) restarts every Worker.
# celld's 10s default suits a fleet of machines handing work over quickly; one
# machine has no one to hand over to, so Homeflare gives the lease 30s. Change
# it in homeflare.env; this only fills it in when it's missing.
if [ -z "$(env_get CELLD_TTL_MS)" ]; then
  env_set CELLD_TTL_MS 30000
fi

# Media Transformations (HOMEFLARE_MEDIA=on): runtimes find the service
# through CELLD_MEDIA_URL, which also tells the platform to accept `media`
# bindings.
media_changed=0
if [ "$media" = on ]; then
  install -m 644 "$DEPLOY_DIR/quadlet/homeflare-media.container" "$QUADLET_DIR/"
  if [ "$(env_get CELLD_MEDIA_URL)" != "$MEDIA_URL" ]; then
    env_set CELLD_MEDIA_URL "$MEDIA_URL"
    media_changed=1
  fi
  case "$celld_image" in
    *denoland/celld*) warn "HOMEFLARE_MEDIA=on, but upstream celld ($celld_image) has no media binding: leave HOMEFLARE_CELLD_IMAGE unset for jason-s13r/celld" ;;
  esac
else
  rm -f "$QUADLET_DIR/homeflare-media.container"
  if [ -n "$(env_get CELLD_MEDIA_URL)" ]; then
    sed -i '/^CELLD_MEDIA_URL=/d' "$HOMEFLARE_ENV_FILE"
    media_changed=1
  fi
fi
# Browser Rendering (HOMEFLARE_BROWSER=on): HOMEFLARE_BROWSER_URL tells the
# platform to accept `browser` bindings and where pools reach the service.
if [ "$browser" = on ]; then
  install -m 644 "$DEPLOY_DIR/quadlet/homeflare-browser.container" "$QUADLET_DIR/"
  [ "$(env_get HOMEFLARE_BROWSER_URL)" = "$BROWSER_URL" ] || env_set HOMEFLARE_BROWSER_URL "$BROWSER_URL"
else
  rm -f "$QUADLET_DIR/homeflare-browser.container"
  sed -i '/^HOMEFLARE_BROWSER_URL=/d' "$HOMEFLARE_ENV_FILE"
fi
# Container registry for Workers' containers (HOMEFLARE_CONTAINERS=on).
containers="$(env_get HOMEFLARE_CONTAINERS)"
if [ "$containers" = on ]; then
  install -m 644 "$DEPLOY_DIR/quadlet/homeflare-registry.container" "$QUADLET_DIR/"
else
  rm -f "$QUADLET_DIR/homeflare-registry.container" # its volume, homeflare-registry, is kept
fi
if [ "$storage" = rustfs ]; then
  # HOMEFLARE_RUSTFS_VOLUME: where RustFS keeps its data. A Podman volume
  # name (default homeflare-rustfs-data), or an absolute path to a host
  # directory. U gives it to RustFS's user; a directory also gets Z, its
  # SELinux label for the container (a volume is labelled already).
  rustfs_volume="$(env_get HOMEFLARE_RUSTFS_VOLUME)"; rustfs_volume="${rustfs_volume:-homeflare-rustfs-data}"
  case "$rustfs_volume" in
    /*[[:space:]\|:]*) die "HOMEFLARE_RUSTFS_VOLUME can't hold spaces, | or : in a path: $rustfs_volume" ;;
    /*) mkdir -p "$rustfs_volume"; rustfs_mount="${rustfs_volume}:/data:Z,U" ;;
    *[!A-Za-z0-9_.-]*|[!A-Za-z0-9]*) die "HOMEFLARE_RUSTFS_VOLUME is neither a volume name nor an absolute path: $rustfs_volume" ;;
    *) rustfs_mount="${rustfs_volume}:/data:U" ;;
  esac
  sed "s|^Volume=homeflare-rustfs-data:/data:U\$|Volume=${rustfs_mount}|" \
    "$DEPLOY_DIR/quadlet/homeflare-rustfs.container" > "$QUADLET_DIR/homeflare-rustfs.container"
  chmod 644 "$QUADLET_DIR/homeflare-rustfs.container"
else
  rm -f "$QUADLET_DIR/homeflare-rustfs.container" # its data (HOMEFLARE_RUSTFS_VOLUME) is kept
fi
# Each runtime reads its fleet bucket and network from a drop-in. The
# platform writes them too (and restarts runtimes onto their own networks
# when it starts); this covers instances from before drop-ins existed.
for app in $(installed_apps); do
  [ -f "$QUADLET_DIR/homeflare-runtime@$app.container.d/10-homeflare.conf" ] || write_runtime_dropin "$app"
done
write_runtime_env
# Real client addresses: rootless Podman's default port forwarder
# (rootlessport) replaces them with the pod's own address. pasta keeps them.
# This is a setting for all of this user's rootless containers, so it's
# opt-in: HOMEFLARE_PORT_FORWARDER=pasta.
forwarder_conf="${XDG_CONFIG_HOME:-$HOME/.config}/containers/containers.conf.d/homeflare-port-forwarder.conf"
if [ "$(env_get HOMEFLARE_PORT_FORWARDER)" = pasta ]; then
  if [ ! -f "$forwarder_conf" ]; then
    mkdir -p "$(dirname "$forwarder_conf")"
    printf '# Written by Homeflare (HOMEFLARE_PORT_FORWARDER=pasta): keep client IPs on\n# rootless bridge networks.\n[network]\nrootless_port_forwarder = "pasta"\n' > "$forwarder_conf"
    forwarder_changed=1
  fi
elif [ -f "$forwarder_conf" ]; then
  rm -f "$forwarder_conf"
  forwarder_changed=1
fi
# Homeflare's resolver (CoreDNS), when HOMEFLARE_DNS=on.
mkdir -p "$HOMEFLARE_CONFIG_DIR/dns/corefile.d"
if [ "$(env_get HOMEFLARE_DNS)" = on ]; then
  if [ -z "$(env_get HOMEFLARE_TAILSCALE_IP)" ] && command -v tailscale >/dev/null; then
    ts_ip="$(tailscale ip -4 2>/dev/null | head -n1 || true)"
    if [ -n "$ts_ip" ]; then
      env_set HOMEFLARE_TAILSCALE_IP "$ts_ip"
      info "Tailscale address for tailnet DNS: $ts_ip (HOMEFLARE_TAILSCALE_IP)"
    fi
  fi
  [ -n "$(env_get HOMEFLARE_EDGE_IP)" ] || warn "HOMEFLARE_EDGE_IP is empty: the resolver has no LAN address to answer with"
  # Until the platform writes the real config, CoreDNS restarts on a
  # missing Corefile; a placeholder keeps it up.
  if [ ! -f "$HOMEFLARE_CONFIG_DIR/dns/Corefile" ]; then
    port="$(env_get HOMEFLARE_DNS_LAN_PORT)"
    printf '# Replaced by the platform when it starts.\n.:%s {\n\tforward . 1.1.1.1 1.0.0.1\n}\n' "${port:-5300}" > "$HOMEFLARE_CONFIG_DIR/dns/Corefile"
  fi
  install -m 644 "$DEPLOY_DIR/quadlet/homeflare-dns.container" "$QUADLET_DIR/"
  with_dns=1
else
  rm -f "$QUADLET_DIR/homeflare-dns.container"
  with_dns=0
fi
# Offsite backups, when HOMEFLARE_BACKUP_BUCKET is set.
user_units="${XDG_CONFIG_HOME:-$HOME/.config}/systemd/user"
if [ -n "$(env_get HOMEFLARE_BACKUP_BUCKET)" ]; then
  install -m 644 "$DEPLOY_DIR/quadlet/homeflare-backup.container" "$QUADLET_DIR/"
  install -m 755 "$SCRIPT_DIR/backup.sh" "$HOMEFLARE_CONFIG_DIR/backup.sh"
  mkdir -p "$user_units"
  install -m 644 "$DEPLOY_DIR/quadlet/homeflare-backup.timer" "$user_units/"
  with_backup=1
else
  rm -f "$QUADLET_DIR/homeflare-backup.container" "$user_units/homeflare-backup.timer"
  with_backup=0
fi

# The quadlets name localhost/homeflare-*:latest: point them at the images
# this install uses, and tell the platform which (git builds, the About page).
sed -i -e "s#^Image=localhost/homeflare-runtime:latest\$#Image=$RUNTIME_IMAGE#" \
  -e "s#^Image=localhost/homeflare-platform:latest\$#Image=$PLATFORM_IMAGE#" \
  -e "s#^Image=localhost/homeflare-caddy:latest\$#Image=$CADDY_IMAGE#" \
  -e "s#^Image=localhost/homeflare-media:latest\$#Image=$MEDIA_IMAGE#" \
  "$QUADLET_DIR/homeflare-runtime@.container" \
  "$QUADLET_DIR/homeflare-platform.container" "$QUADLET_DIR/homeflare-caddy.container"
[ -f "$QUADLET_DIR/homeflare-media.container" ] &&
  sed -i "s#^Image=localhost/homeflare-media:latest\$#Image=$MEDIA_IMAGE#" "$QUADLET_DIR/homeflare-media.container"
[ -f "$QUADLET_DIR/homeflare-browser.container" ] &&
  sed -i "s#^Image=localhost/homeflare-browser:latest\$#Image=$BROWSER_IMAGE#" "$QUADLET_DIR/homeflare-browser.container"
mkdir -p "$QUADLET_DIR/homeflare-platform.container.d"
cat > "$QUADLET_DIR/homeflare-platform.container.d/10-images.conf" <<EOF
# Written by install.sh: the images this install uses.
[Container]
Environment=HOMEFLARE_RUNTIME_IMAGE=$RUNTIME_IMAGE
Environment=HOMEFLARE_BUILDER_IMAGE=$BUILDER_IMAGE
EOF

# Wrangler against this Homeflare (in the builder image, on the homeflare network).
mkdir -p "$HOME/.local/bin"
install -m 755 "$SCRIPT_DIR/homeflare-wrangler" "$HOME/.local/bin/homeflare-wrangler"

# 4. Start
# The platform lists your containers (for Services) through Podman's API socket.
systemctl --user enable --now podman.socket
# Containers made in the Dashboard's container manager have a restart policy
# instead of a unit; podman-restart.service starts them again at boot.
systemctl --user enable podman-restart.service 2>/dev/null || warn "podman-restart.service isn't available: containers made in the Dashboard won't start at boot"
systemctl --user daemon-reload
# Restart only what this install changed. Restarting RustFS halts every
# Worker until storage answers again (their leases live in it), and Caddy and
# cloudflared carry all of Homeflare's traffic, so an install that only brings
# a new platform restarts the platform alone.
changed() { # service unit: whether the service must (re)start
  local svc="$1" unit="$2" img want ran
  systemctl --user is-active --quiet "$svc.service" || return 0
  [ "$(unit_sum "$unit")" = "${unit_before[$unit]}" ] || return 0
  [ "$(sha256sum < "$HOMEFLARE_ENV_FILE")" = "$env_before" ] || return 0
  img="$(sed -n 's/^Image=//p' "$QUADLET_DIR/$unit" | tail -n 1)"
  want="$(podman image inspect --format '{{.Id}}' "$img" 2>/dev/null || true)"
  ran="$(podman inspect --format '{{.Image}}' "$svc" 2>/dev/null || true)"
  [ -n "$want" ] && [ "$want" != "$ran" ] && return 0
  return 1
}
services=()
[ "$storage" = rustfs ] && services+=(homeflare-rustfs)
services+=(homeflare-platform homeflare-caddy)
[ "$with_tunnel" = 1 ] && services+=(homeflare-cloudflared)
if ! systemctl --user is-active --quiet homeflare-pod.service ||
  [ "$(unit_sum homeflare.pod)" != "${unit_before[homeflare.pod]}" ] ||
  [ "$(unit_sum homeflare.network)" != "${unit_before[homeflare.network]}" ]; then
  info "Restarting the homeflare pod"
  systemctl --user stop homeflare-platform.service homeflare-caddy.service homeflare-cloudflared.service homeflare-rustfs.service 2>/dev/null || true
  systemctl --user restart homeflare-pod.service
  for svc in "${services[@]}"; do systemctl --user start "$svc.service"; done
else
  [ "$storage" = rustfs ] || systemctl --user stop homeflare-rustfs.service 2>/dev/null || true
  [ "$with_tunnel" = 1 ] || systemctl --user stop homeflare-cloudflared.service 2>/dev/null || true
  for svc in "${services[@]}"; do
    if changed "$svc" "$svc.container"; then
      info "Restarting $svc"
      systemctl --user restart "$svc.service"
    fi
  done
fi
if [ "$media" = on ]; then
  systemctl --user restart homeflare-media.service
else
  systemctl --user stop homeflare-media.service 2>/dev/null || true
fi
if [ "$browser" = on ]; then
  systemctl --user restart homeflare-browser.service
else
  systemctl --user stop homeflare-browser.service 2>/dev/null || true
fi
if [ "$containers" = on ]; then
  systemctl --user restart homeflare-registry.service
else
  systemctl --user stop homeflare-registry.service 2>/dev/null || true
fi
# Runtimes keep the image they started on; say when that's not this one.
runtime_id="$(podman image inspect --format '{{.Id}}' "$RUNTIME_IMAGE" 2>/dev/null || true)"
stale=0
for c in $(podman ps --filter name='^homeflare-runtime-' --format '{{.Names}}'); do
  [ "$(podman inspect --format '{{.Image}}' "$c")" = "$runtime_id" ] || stale=1
done
if [ "$stale" = 1 ]; then
  info "Runtimes start on $RUNTIME_IMAGE when restarted:"
  echo "    systemctl --user restart 'homeflare-runtime@*'"
fi
if [ "$media_changed" = 1 ] && [ -n "$(installed_apps)" ]; then
  info "CELLD_MEDIA_URL changed; runtimes pick it up when restarted:"
  echo "    systemctl --user restart 'homeflare-runtime@*'"
fi
if [ "$with_dns" = 1 ]; then
  if systemctl --user is-active --quiet coredns.service; then
    warn "Your own coredns.service is running and probably holds the resolver's ports. Homeflare's replaces it:"
    echo "    systemctl --user disable --now coredns.service    # and remove its .container file"
    echo "    systemctl --user restart homeflare-dns.service"
  fi
  systemctl --user restart homeflare-dns.service
else
  systemctl --user stop homeflare-dns.service 2>/dev/null || true
fi
if [ "$with_backup" = 1 ]; then
  systemctl --user enable --now homeflare-backup.timer
else
  systemctl --user disable --now homeflare-backup.timer 2>/dev/null || true
fi
for app in "${migrate_apps[@]}"; do
  systemctl --user start "homeflare-runtime@$app.service"
  echo "    The old runtime-$app volume is no longer used (celld's state is in the bucket): podman volume rm runtime-$app"
done

# 5. Checks and hints
# Caddy is on high host ports; other devices reach it on 80/443 through a
# firewall redirect. On 80/443 itself, the firewall just has to let them in.
if [ "$http_port" = 80 ] && [ "$https_port" = 443 ]; then
  if command -v firewall-cmd >/dev/null &&
    { ! firewall-cmd --query-service=https >/dev/null 2>&1 || ! firewall-cmd --query-port=443/udp >/dev/null 2>&1; }; then
    echo
    echo "hint: let other devices reach Caddy on 80/443 (and HTTP/3):"
    echo "    sudo firewall-cmd --permanent --add-service=http --add-service=https"
    echo "    sudo firewall-cmd --permanent --add-port=443/udp"
    echo "    sudo firewall-cmd --reload"
  fi
  if firewall-cmd --query-forward-port=port=443:proto=tcp:toport=8443 >/dev/null 2>&1; then
    echo
    echo "hint: the old redirect to 8880/8443 is no longer needed:"
    echo "    sudo firewall-cmd --permanent --remove-forward-port=port=80:proto=tcp:toport=8880"
    echo "    sudo firewall-cmd --permanent --remove-forward-port=port=443:proto=tcp:toport=8443"
    echo "    sudo firewall-cmd --permanent --remove-forward-port=port=443:proto=udp:toport=8443"
    echo "    sudo firewall-cmd --reload"
    echo "    $SCRIPT_DIR/local-redirect.sh --remove"
  fi
elif command -v firewall-cmd >/dev/null &&
  { ! firewall-cmd --query-forward-port=port=443:proto=tcp:toport="$https_port" >/dev/null 2>&1 ||
    ! firewall-cmd --query-forward-port=port=443:proto=udp:toport="$https_port" >/dev/null 2>&1; }; then
  echo
  echo "hint: redirect ports 80/443 to Caddy ($http_port/$https_port) for other devices on your network:"
  echo "    sudo firewall-cmd --permanent --add-forward-port=port=80:proto=tcp:toport=$http_port"
  echo "    sudo firewall-cmd --permanent --add-forward-port=port=443:proto=tcp:toport=$https_port"
  echo "    sudo firewall-cmd --permanent --add-forward-port=port=443:proto=udp:toport=$https_port"
  echo "    sudo firewall-cmd --permanent --add-port=$http_port/tcp --add-port=$https_port/tcp --add-port=$https_port/udp"
  echo "    sudo firewall-cmd --reload"
  echo "    And for this machine's own connections: $SCRIPT_DIR/local-redirect.sh"
fi
if [ "$with_dns" = 1 ] && command -v firewall-cmd >/dev/null; then
  lan_ip="$(env_get HOMEFLARE_EDGE_IP)"; ts_ip="$(env_get HOMEFLARE_TAILSCALE_IP)"
  lan_port="$(env_get HOMEFLARE_DNS_LAN_PORT)"; lan_port="${lan_port:-5300}"
  ts_port="$(env_get HOMEFLARE_DNS_TAILNET_PORT)"; ts_port="${ts_port:-5301}"
  if [ -n "$lan_ip" ] && ! firewall-cmd --list-rich-rules 2>/dev/null | grep -q "to-port=\"\?$lan_port"; then
    echo
    echo "hint: forward DNS (53) to the resolver: on the LAN address to $lan_port${ts_ip:+, on the Tailscale address to $ts_port}:"
    echo "    LANZ=\$(firewall-cmd --get-zone-of-interface=<your LAN interface> || firewall-cmd --get-default-zone)"
    [ -n "$ts_ip" ] && echo "    TSZ=\$(firewall-cmd --get-zone-of-interface=tailscale0 || firewall-cmd --get-default-zone)"
    echo "    for p in udp tcp; do"
    echo "      sudo firewall-cmd --permanent --zone=\"\$LANZ\" --add-rich-rule=\"rule family=ipv4 destination address=$lan_ip forward-port port=53 protocol=\$p to-port=$lan_port\""
    echo "      sudo firewall-cmd --permanent --zone=\"\$LANZ\" --add-port=$lan_port/\$p"
    if [ -n "$ts_ip" ]; then
      echo "      sudo firewall-cmd --permanent --zone=\"\$TSZ\" --add-rich-rule=\"rule family=ipv4 destination address=$ts_ip forward-port port=53 protocol=\$p to-port=$ts_port\""
      echo "      sudo firewall-cmd --permanent --zone=\"\$TSZ\" --add-port=$ts_port/\$p"
    fi
    echo "    done"
    echo "    sudo firewall-cmd --reload"
  fi
fi
if [ "${forwarder_changed:-0}" = 1 ]; then
  echo
  echo "hint: the port forwarder changed. It takes effect once every rootless container on a"
  echo "    bridge network has stopped (Podman then recreates its network namespace): stop them"
  echo "    all, or reboot. Then check that the Logs tab shows real client addresses."
fi
if [ "$(loginctl show-user "$USER" -p Linger --value 2>/dev/null)" != "yes" ]; then
  echo
  echo "hint: run 'loginctl enable-linger $USER' so Homeflare starts at boot without a login."
fi

echo
info "Installed. Next:"
echo "    1. $SCRIPT_DIR/check-bucket.sh"
echo "    2. Open https://dash.$(env_get HOMEFLARE_DOMAIN) and create your user with the setup token from:"
echo "         journalctl --user -u homeflare-platform | grep 'setup token'"
echo "    3. Deploy: see README (API upload, or $SCRIPT_DIR/deploy-app.sh <project-dir>)"
