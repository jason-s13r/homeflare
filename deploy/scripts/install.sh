#!/usr/bin/env bash
# Install Homeflare (network, Caddy, platform, runtime template) as rootless
# Podman Quadlets for the current user. Safe to re-run.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
DEPLOY_DIR="$(dirname "$SCRIPT_DIR")"
REPO_DIR="$(dirname "$DEPLOY_DIR")"
# shellcheck source=lib.sh
. "$SCRIPT_DIR/lib.sh"

command -v podman >/dev/null || die "podman is required"
podman_major="$(podman version --format '{{.Client.Version}}' | cut -d. -f1)"
[ "$podman_major" -ge 5 ] || die "Podman 5.0+ is required for Quadlet templates (found $podman_major.x)"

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
# celld: one built from HOMEFLARE_CELLD_SOURCE, else HOMEFLARE_CELLD_IMAGE,
# else the image pinned in deploy/runtime/Containerfile (pulled, or built here
# from jason-s13r/celld at its commit when it isn't published).
celld_source="$(env_get HOMEFLARE_CELLD_SOURCE)"
celld_image="$(env_get HOMEFLARE_CELLD_IMAGE)"
if [ -n "$celld_source" ]; then
  celld_ref="$(env_get HOMEFLARE_CELLD_REF)"
  celld_profile="$(env_get HOMEFLARE_CELLD_PROFILE)"
  celld_image="$(build_celld "$celld_source" "${celld_ref:-main}" "${celld_profile:-release}")"
elif [ -z "$celld_image" ]; then
  celld_image="$(celld_pin)"
  ensure_celld "$celld_image" >/dev/null
fi
info "celld: $celld_image"
runtime_args=(--build-arg "CELLD_IMAGE=$celld_image")
info "Building $RUNTIME_IMAGE"
podman build "${runtime_args[@]}" -t "$RUNTIME_IMAGE" "$DEPLOY_DIR/runtime"
info "Building $CADDY_IMAGE"
podman build -t "$CADDY_IMAGE" "$DEPLOY_DIR/caddy"
info "Building $PLATFORM_IMAGE"
# The version the Dashboard shows: the platform's release tag, as git describes
# this checkout (0.1.0, or 0.1.0-3-gabc1234 past it), else dev-<commit>.
homeflare_version="$(git -C "$REPO_DIR" describe --tags --match 'platform@*' 2>/dev/null)" &&
  homeflare_version="${homeflare_version#platform@}" ||
  homeflare_version="dev-$(git -C "$REPO_DIR" rev-parse --short HEAD 2>/dev/null || echo unknown)"
info "Homeflare $homeflare_version"
podman build -f "$REPO_DIR/platform/Containerfile" --build-arg "HOMEFLARE_VERSION=$homeflare_version" -t "$PLATFORM_IMAGE" "$REPO_DIR"
if [ "$(env_get HOMEFLARE_BUILDS)" != off ]; then
  info "Building $BUILDER_IMAGE (git builds)"
  podman build -t "$BUILDER_IMAGE" "$DEPLOY_DIR/builder"
fi
runner_url="$(env_get HOMEFLARE_PEERTUBE_RUNNER_URL)"
if [ -n "$runner_url" ]; then
  info "Building $RUNNER_IMAGE (PeerTube runner)"
  podman build -t "$RUNNER_IMAGE" "$DEPLOY_DIR/peertube-runner"
fi
media="$(env_get HOMEFLARE_MEDIA)"
if [ "$media" = on ]; then
  info "Building $MEDIA_IMAGE (Media Transformations)"
  podman build -f "$REPO_DIR/deploy/media/Containerfile" -t "$MEDIA_IMAGE" "$REPO_DIR"
fi
# Each build leaves the previous images and build stages untagged, a gigabyte
# or more each time. Those older than a day go (recent ones are the next
# build's cache), and so do the celld images this install no longer uses.
if [ "$(env_get HOMEFLARE_PRUNE_IMAGES)" != off ]; then
  info "Pruning old images (HOMEFLARE_PRUNE_IMAGES=off keeps them)"
  podman images --format '{{.Repository}}:{{.Tag}}' |
    grep -E '^(localhost/homeflare-celld|ghcr.io/jason-s13r/celld):' | grep -vxF "$celld_image" |
    xargs -r podman rmi >/dev/null 2>&1 || true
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
# Container registry for Workers' containers (HOMEFLARE_CONTAINERS=on).
containers="$(env_get HOMEFLARE_CONTAINERS)"
if [ "$containers" = on ]; then
  install -m 644 "$DEPLOY_DIR/quadlet/homeflare-registry.container" "$QUADLET_DIR/"
else
  rm -f "$QUADLET_DIR/homeflare-registry.container" # its volume, homeflare-registry, is kept
fi
# PeerTube runner (HOMEFLARE_PEERTUBE_RUNNER_URL).
if [ -n "$runner_url" ]; then
  install -m 644 "$DEPLOY_DIR/quadlet/homeflare-peertube-runner.container" "$QUADLET_DIR/"
else
  rm -f "$QUADLET_DIR/homeflare-peertube-runner.container" # its volume keeps the registration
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
# Each runtime reads its fleet bucket from a drop-in. The platform writes
# them too; this covers instances from before drop-ins existed.
for app in $(installed_apps); do
  [ -f "$QUADLET_DIR/homeflare-runtime@$app.container.d/10-homeflare.conf" ] || write_runtime_dropin "$app"
done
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
systemctl --user stop homeflare-platform.service homeflare-caddy.service homeflare-cloudflared.service homeflare-rustfs.service 2>/dev/null || true
systemctl --user restart homeflare-pod.service
[ "$storage" = rustfs ] && systemctl --user start homeflare-rustfs.service
systemctl --user start homeflare-platform.service homeflare-caddy.service
[ "$with_tunnel" = 1 ] && systemctl --user start homeflare-cloudflared.service
if [ "$media" = on ]; then
  systemctl --user restart homeflare-media.service
else
  systemctl --user stop homeflare-media.service 2>/dev/null || true
fi
if [ -n "$runner_url" ]; then
  systemctl --user restart homeflare-peertube-runner.service
else
  systemctl --user stop homeflare-peertube-runner.service 2>/dev/null || true
fi
if [ "$containers" = on ]; then
  systemctl --user restart homeflare-registry.service
else
  systemctl --user stop homeflare-registry.service 2>/dev/null || true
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
