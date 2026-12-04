#!/bin/sh
# Start the runner and register it with the instance once. The registration
# is kept in /data (config.toml), so a restart only starts the server.
#
#   HOMEFLARE_PEERTUBE_RUNNER_URL    the instance, e.g. https://palm.example
#   HOMEFLARE_PEERTUBE_RUNNER_TOKEN  its registration token (palm's
#                                    PEERTUBE_RUNNER_TOKEN secret)
#   HOMEFLARE_PEERTUBE_RUNNER_NAME   this runner's name (default homeflare)
#   HOMEFLARE_PEERTUBE_RUNNER_JOBS   job types, space-separated (default: the
#                                    two palm asks for)
set -eu
url="${HOMEFLARE_PEERTUBE_RUNNER_URL:?set HOMEFLARE_PEERTUBE_RUNNER_URL}"
url="${url%/}"
name="${HOMEFLARE_PEERTUBE_RUNNER_NAME:-homeflare}"
jobs="${HOMEFLARE_PEERTUBE_RUNNER_JOBS:-vod-hls-transcoding vod-web-video-transcoding}"
config="$XDG_CONFIG_HOME/peertube-runner-nodejs/default/config.toml"

set --
for job in $jobs; do set -- "$@" --enable-job "$job"; done
peertube-runner server "$@" &
server=$!
trap 'kill -TERM "$server" 2>/dev/null' TERM INT

# The server answers on its IPC socket once it's up.
i=0
until peertube-runner list-registered >/dev/null 2>&1; do
  i=$((i + 1))
  if [ "$i" -gt 60 ] || ! kill -0 "$server" 2>/dev/null; then
    echo "the runner server didn't start" >&2
    exit 1
  fi
  sleep 1
done

if grep -qF "\"$url\"" "$config" 2>/dev/null; then
  echo "registered with $url"
else
  : "${HOMEFLARE_PEERTUBE_RUNNER_TOKEN:?set HOMEFLARE_PEERTUBE_RUNNER_TOKEN to register with $url}"
  peertube-runner register --url "$url" \
    --registration-token "$HOMEFLARE_PEERTUBE_RUNNER_TOKEN" \
    --runner-name "$name" --runner-description "Homeflare" || true
  # register exits 0 even when the instance refuses it; the config says.
  if ! grep -qF "\"$url\"" "$config" 2>/dev/null; then
    echo "couldn't register with $url; retrying after a restart" >&2
    kill -TERM "$server" 2>/dev/null || true
    wait "$server" 2>/dev/null || true
    exit 1
  fi
  echo "registered with $url"
fi

wait "$server"
