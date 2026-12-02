#!/bin/sh
# Runs inside the homeflare-backup container (rclone image). Mirrors every
# fleet bucket and the platform's state to HOMEFLARE_BACKUP_BUCKET.
#
#   HOMEFLARE_BACKUP_BUCKET=s3://name[/prefix]   where the copies go
#   HOMEFLARE_BACKUP_ENDPOINT                    e.g. https://<account>.r2.cloudflarestorage.com
#   HOMEFLARE_BACKUP_ACCESS_KEY_ID / _SECRET_ACCESS_KEY
#   HOMEFLARE_BACKUP_REGION                      default auto
#
# The source is the fleet store from homeflare.env (S3_ENDPOINT and the
# AWS_* credentials). A copy is taken while apps run, so it's a mirror for
# disaster recovery, not a point-in-time snapshot.
set -eu

dest="${HOMEFLARE_BACKUP_BUCKET:?HOMEFLARE_BACKUP_BUCKET is not set}"
dest="${dest#s3://}"

export RCLONE_CONFIG_SRC_TYPE=s3
export RCLONE_CONFIG_SRC_PROVIDER=Other
export RCLONE_CONFIG_SRC_ENDPOINT="${S3_ENDPOINT:-}"
export RCLONE_CONFIG_SRC_ACCESS_KEY_ID="${AWS_ACCESS_KEY_ID:?}"
export RCLONE_CONFIG_SRC_SECRET_ACCESS_KEY="${AWS_SECRET_ACCESS_KEY:?}"
export RCLONE_CONFIG_SRC_REGION="${AWS_REGION:-us-east-1}"
export RCLONE_CONFIG_SRC_FORCE_PATH_STYLE=true

export RCLONE_CONFIG_DST_TYPE=s3
case "${HOMEFLARE_BACKUP_ENDPOINT:-}" in
  *r2.cloudflarestorage.com*) export RCLONE_CONFIG_DST_PROVIDER=Cloudflare ;;
  "") export RCLONE_CONFIG_DST_PROVIDER=AWS ;;
  *) export RCLONE_CONFIG_DST_PROVIDER=Other ;;
esac
export RCLONE_CONFIG_DST_ENDPOINT="${HOMEFLARE_BACKUP_ENDPOINT:-}"
export RCLONE_CONFIG_DST_ACCESS_KEY_ID="${HOMEFLARE_BACKUP_ACCESS_KEY_ID:?}"
export RCLONE_CONFIG_DST_SECRET_ACCESS_KEY="${HOMEFLARE_BACKUP_SECRET_ACCESS_KEY:?}"
export RCLONE_CONFIG_DST_REGION="${HOMEFLARE_BACKUP_REGION:-auto}"
# R2 and most stores reject the ACL header rclone sends by default.
export RCLONE_CONFIG_DST_NO_CHECK_BUCKET=true

flags="--fast-list --checksum --transfers 8 --stats-one-line --stats 1m"

# Fleet buckets: with {app} in HOMEFLARE_BUCKET, every bucket that matches
# its prefix; with a shared bucket, that one bucket.
fleet="${HOMEFLARE_BUCKET:?}"
fleet="${fleet#s3://}"
case "$fleet" in
  *"{app}"*)
    prefix="${fleet%%\{app\}*}"
    for b in $(rclone lsf src: --dirs-only | sed 's|/$||'); do
      case "$b" in "$prefix"*)
        echo "==> fleet bucket $b"
        # shellcheck disable=SC2086
        rclone sync "src:$b" "dst:$dest/fleets/$b" $flags
      esac
    done
    ;;
  *)
    b="${fleet%%/*}"
    echo "==> fleet bucket $b"
    # shellcheck disable=SC2086
    rclone sync "src:$b" "dst:$dest/fleets/$b" $flags
    ;;
esac

echo "==> platform state"
# shellcheck disable=SC2086
rclone sync /platform "dst:$dest/platform" $flags --exclude "d1-transfers/**"
echo "==> done"
