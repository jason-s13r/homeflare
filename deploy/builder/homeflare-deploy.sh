#!/usr/bin/env bash
# Deploy the current Wrangler project through Homeflare's own deploy API
# instead of `wrangler deploy`: the platform runs `celld deploy` on it, which
# builds container images from the project's Dockerfiles. Use it as a
# Worker's deploy command for projects with containers (Wrangler would push
# them to Cloudflare's registry instead):
#   homeflare-deploy [--env NAME]
# Needs CLOUDFLARE_API_BASE_URL, CLOUDFLARE_API_TOKEN and HF_APP, which a
# Homeflare git build sets.
set -euo pipefail

env_name=""
while [ $# -gt 0 ]; do
	case "$1" in
	--env | -e) env_name="$2"; shift 2 ;;
	--env=*) env_name="${1#--env=}"; shift ;;
	*) echo "homeflare-deploy: unknown argument $1" >&2; exit 2 ;;
	esac
done
: "${CLOUDFLARE_API_BASE_URL:?set by Homeflare builds}" "${CLOUDFLARE_API_TOKEN:?set by Homeflare builds}" "${HF_APP:?set by Homeflare builds}"
base="${CLOUDFLARE_API_BASE_URL%/client/v4}"
url="$base/homeflare/v1/apps/$HF_APP/deployments"
[ -n "$env_name" ] && url="$url?env=$env_name"

echo "Uploading the project to Homeflare ($HF_APP${env_name:+, env $env_name})"
answer="$(mktemp)"
status="$(tar --exclude=.git -czf - . | curl -sS -o "$answer" -w '%{http_code}' -X POST \
	-H "Authorization: Bearer $CLOUDFLARE_API_TOKEN" -H "Content-Type: application/gzip" \
	--data-binary @- "$url")"
node -e '
	const a = JSON.parse(require("fs").readFileSync(process.argv[1], "utf8"));
	for (const m of a.messages ?? []) console.log("note:", m.message);
	for (const e of a.errors ?? []) console.error("error:", e.message);
	if (a.success) console.log("Deployed", a.result?.deployment?.id ?? "");
	process.exit(a.success ? 0 : 1);
' "$answer" || { echo "Homeflare answered $status" >&2; exit 1; }
