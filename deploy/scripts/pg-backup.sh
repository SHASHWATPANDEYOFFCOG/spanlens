#!/usr/bin/env bash
# Nightly PostgreSQL backup for a Compose deployment. Run from cron as the
# deploy user, e.g.:
#   15 3 * * * /opt/spanlens/deploy/scripts/pg-backup.sh >> /var/log/spanlens-backup.log 2>&1
#
# Writes a custom-format dump (pg_restore can read it) and keeps the newest
# KEEP files. Copy BACKUP_DIR off the machine as well; a backup on the same
# disk does not survive losing the disk.
set -euo pipefail

cd "$(dirname "$0")/../.."
BACKUP_DIR=${BACKUP_DIR:-/var/backups/spanlens}
KEEP=${KEEP:-14}
# Production by default; CI sets COMPOSE_FILES to the base file only.
COMPOSE_FILES=${COMPOSE_FILES:-"-f deploy/compose/docker-compose.yml -f deploy/compose/docker-compose.prod.yml"}
# shellcheck disable=SC2086 # COMPOSE_FILES is a list of flags
dc() { docker compose $COMPOSE_FILES --env-file .env "$@"; }

mkdir -p "$BACKUP_DIR"
out="$BACKUP_DIR/spanlens-$(date -u +%Y%m%dT%H%M%SZ).dump"
dc exec -T postgres pg_dump -U spanlens -d spanlens --format=custom > "$out.partial"
mv "$out.partial" "$out"
echo "$(date -u +%FT%TZ) wrote $out ($(du -h "$out" | cut -f1))"

ls -1t "$BACKUP_DIR"/spanlens-*.dump | tail -n +"$((KEEP + 1))" | xargs -r rm --
