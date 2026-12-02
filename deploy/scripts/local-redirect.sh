#!/usr/bin/env bash
# Make https://<name>.<HOMEFLARE_DOMAIN> work on the Homeflare machine itself.
#
# Other devices reach Caddy on 80/443 through the firewalld redirect (see
# README). The machine's own connections skip that redirect, so this adds an
# nftables rule for them: traffic to HOMEFLARE_EDGE_IP on 80/443 goes to
# Caddy's host ports instead. It's installed as a system service so it's
# applied at boot. firewalld leaves this separate table alone.
#
#   ./deploy/scripts/local-redirect.sh            # install or update (uses sudo)
#   ./deploy/scripts/local-redirect.sh --remove   # undo
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib.sh
. "$SCRIPT_DIR/lib.sh"

NFT_FILE=/etc/homeflare/local-redirect.nft
UNIT=homeflare-local-redirect.service
UNIT_FILE=/etc/systemd/system/$UNIT

if [ "${1:-}" = "--remove" ]; then
  sudo systemctl disable --now "$UNIT" 2>/dev/null || true
  sudo nft delete table ip homeflare 2>/dev/null || true
  sudo rm -f "$UNIT_FILE" "$NFT_FILE"
  sudo systemctl daemon-reload
  info "Removed the local redirect."
  exit 0
fi

require_env_file
edge_ip="$(env_get HOMEFLARE_EDGE_IP)"
[ -n "$edge_ip" ] || die "set HOMEFLARE_EDGE_IP (this machine's LAN address) in $HOMEFLARE_ENV_FILE"
[[ "$edge_ip" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$ ]] || die "HOMEFLARE_EDGE_IP must be an IPv4 address (got $edge_ip)"
http_port="$(env_get HOMEFLARE_HTTP_PORT)"; http_port="${http_port:-8880}"
https_port="$(env_get HOMEFLARE_HTTPS_PORT)"; https_port="${https_port:-8443}"
command -v nft >/dev/null || die "nft (nftables) is required"

tmp="$(mktemp)"
trap 'rm -f "$tmp"' EXIT
cat > "$tmp" <<EOF
# Managed by Homeflare's local-redirect.sh.
# The machine's own connections to $edge_ip:80/443 go to Caddy's host ports.
table ip homeflare
delete table ip homeflare
table ip homeflare {
	chain output {
		type nat hook output priority dstnat; policy accept;
		ip daddr $edge_ip tcp dport 80 redirect to :$http_port
		ip daddr $edge_ip tcp dport 443 redirect to :$https_port
		ip daddr $edge_ip udp dport 443 redirect to :$https_port
	}
}
EOF
sudo nft -c -f "$tmp"
sudo install -D -m 644 "$tmp" "$NFT_FILE"

sudo tee "$UNIT_FILE" >/dev/null <<EOF
[Unit]
Description=Homeflare: redirect this machine's own 80/443 traffic to Caddy
After=network-online.target firewalld.service
Wants=network-online.target

[Service]
Type=oneshot
RemainAfterExit=yes
ExecStart=/usr/sbin/nft -f $NFT_FILE
ExecStop=/usr/sbin/nft delete table ip homeflare

[Install]
WantedBy=multi-user.target
EOF
sudo systemctl daemon-reload
sudo systemctl enable "$UNIT" >/dev/null
sudo systemctl restart "$UNIT"
info "Local redirect active: $edge_ip:80 -> :$http_port, $edge_ip:443 -> :$https_port"
echo "    Check: curl -sI https://dash.$(env_get HOMEFLARE_DOMAIN) | head -1"
