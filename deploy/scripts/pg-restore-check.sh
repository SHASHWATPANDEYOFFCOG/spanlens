#!/usr/bin/env bash
# Proves a backup restores: loads a dump into a scratch database inside the
# running postgres container, counts a few tables, then drops the scratch
# database. The live database is not touched.
#   deploy/scripts/pg-restore-check.sh /var/backups/spanlens/spanlens-<time>.dump
set -euo pipefail

dump=${1:?usage: pg-restore-check.sh <dump file>}
cd "$(dirname "$0")/../.."
# Production by default; CI sets COMPOSE_FILES to the base file only.
COMPOSE_FILES=${COMPOSE_FILES:-"-f deploy/compose/docker-compose.yml -f deploy/compose/docker-compose.prod.yml"}
# shellcheck disable=SC2086 # COMPOSE_FILES is a list of flags
dc() { docker compose $COMPOSE_FILES --env-file .env "$@"; }
db=restore_check_$(date +%s)

dc exec -T postgres createdb -U spanlens "$db"
trap 'dc exec -T postgres dropdb -U spanlens --if-exists "$db"' EXIT
dc exec -T postgres pg_restore -U spanlens -d "$db" --no-owner --exit-on-error < "$dump"
for t in tenants users memberships api_keys alert_rules; do
  printf '%-12s %s\n' "$t" "$(dc exec -T postgres psql -U spanlens -d "$db" -tAc "SELECT count(*) FROM $t")"
done
echo "restore OK: $dump"
