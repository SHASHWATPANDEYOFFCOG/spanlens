# Deploying Spanlens

A single Linux VM running Docker Compose behind Caddy. About 4 vCPU and 8 GB of
RAM is enough for the stack plus the demo shop; the memory limits in
`deploy/compose/docker-compose.yml` add up to roughly 7 GB.

## 1. DNS

Point four hostnames at the VM's public IP (A/AAAA records), for example:

```
app.example.com      web app
api.example.com      query and control API
ingest.example.com   OTLP over HTTPS (HTTP and gRPC on 443)
grafana.example.com  monitoring, behind basic auth
```

## 2. VM

Ubuntu 24.04 LTS or Debian 13. As root:

```sh
adduser --disabled-password --gecos "" deploy
usermod -aG sudo deploy
mkdir -p /home/deploy/.ssh && cp ~/.ssh/authorized_keys /home/deploy/.ssh/
chown -R deploy:deploy /home/deploy/.ssh && chmod 700 /home/deploy/.ssh

# SSH: keys only, no root login.
sed -i 's/^#\?PasswordAuthentication .*/PasswordAuthentication no/; s/^#\?PermitRootLogin .*/PermitRootLogin no/' /etc/ssh/sshd_config
systemctl restart ssh

# Firewall: SSH, HTTP (certificate challenges and redirect), HTTPS (TCP and QUIC).
apt-get update && apt-get install -y ufw unattended-upgrades
ufw default deny incoming && ufw default allow outgoing
ufw allow 22/tcp && ufw allow 80/tcp && ufw allow 443/tcp && ufw allow 443/udp
ufw --force enable
```

Docker publishes ports by editing iptables directly, which bypasses ufw. The
production override publishes only Caddy (80 and 443), so nothing else is
reachable from outside; keep it that way when changing the Compose files.

Install Docker Engine and the Compose plugin from Docker's apt repository
(https://docs.docker.com/engine/install/), then `usermod -aG docker deploy`.
Compose 2.24.4 or newer is required.

## 3. Code and configuration

As `deploy`:

```sh
sudo mkdir -p /opt/spanlens && sudo chown deploy: /opt/spanlens
git clone https://github.com/<owner>/spanlens.git /opt/spanlens
cd /opt/spanlens
cp .env.example .env && chmod 600 .env
```

Fill in `.env`. Keep the real values in a password manager or secrets store
and treat `.env` on the VM as a copy:

| Variable | Value |
| --- | --- |
| `POSTGRES_PASSWORD`, `CLICKHOUSE_PASSWORD`, `GRAFANA_ADMIN_PASSWORD` | `openssl rand -hex 24` each |
| `JWT_SIGNING_KEY` | `openssl rand -base64 48` |
| `MASTER_ENCRYPTION_KEY` | `openssl rand -base64 32` (losing it makes stored webhook secrets unreadable) |
| `APP_DOMAIN`, `API_DOMAIN`, `INGEST_DOMAIN`, `GRAFANA_DOMAIN` | The hostnames from step 1 |
| `ACME_EMAIL` | Where certificate expiry notices go |
| `GRAFANA_BASIC_AUTH_HASH` | `docker run --rm caddy:2.11.9 caddy hash-password --plaintext '<password>'` |
| `SPANLENS_VERSION` | The release tag to run, e.g. `v1.0.0` |

The production override sets `SECURE_COOKIES=true`, `ALLOWED_ORIGINS` and
`APP_URL` from `APP_DOMAIN`.

The web image has the public API and ingest URLs built in. Before tagging a
release, set the repository variables `PUBLIC_API_URL`
(`https://api.example.com`) and `PUBLIC_INGEST_URL`
(`https://ingest.example.com`) in GitHub.

If the repository is private, its images on GHCR are too. Log the VM in once
with a token that has only `read:packages`:

```sh
echo "<token>" | docker login ghcr.io -u <github user> --password-stdin
```

## 4. First start

```sh
dc() { docker compose -f deploy/compose/docker-compose.yml -f deploy/compose/docker-compose.prod.yml --env-file .env "$@"; }
dc pull
dc run --rm migrate-postgres
dc run --rm migrate-clickhouse
dc up -d
dc ps
```

Check that it is up:

```sh
curl -fsS https://api.example.com/readyz
dc exec -T caddy wget -qO- http://ingest:8081/readyz
```

Open `https://app.example.com` and sign up; every sign-up creates a workspace
owned by that account. Create an ingest key under Settings > API keys, and point an
OpenTelemetry SDK at it:

```sh
OTEL_EXPORTER_OTLP_ENDPOINT=https://ingest.example.com
OTEL_EXPORTER_OTLP_HEADERS="Authorization=Bearer sl_ingest_..."
```

## 5. Demo traffic

The demo shop (three services and a k6 traffic generator) keeps the deployed
app populated with live data. Create a workspace for it, set its retention to
3 days under Settings > Retention to bound disk use, create an ingest key,
put it in `.env` as `SPANLENS_INGEST_KEY`, then:

```sh
dc --profile demo up -d --build demo-collector demo-inventory demo-checkout demo-frontend-api demo-traffic
```

Data from the demo shop is generated traffic, not real usage.

## 6. Releases

Pushing a tag `vX.Y.Z` runs `.github/workflows/release.yml`: it builds,
scans and pushes the images with that tag, then, if the repository variable
`DEPLOY_ENABLED` is `true`, connects to the VM over SSH, checks out the tag,
runs both migrations as one-off containers, restarts the stack and waits for
`/readyz`. It needs these secrets in the `production` environment:
`DEPLOY_HOST`, `DEPLOY_USER`, `DEPLOY_SSH_KEY` (a key used only for deploys)
and `DEPLOY_HOST_FINGERPRINT` (`ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub`
on the VM).

To deploy by hand, do step 4 with the new `SPANLENS_VERSION`.

Migrations run before the new version starts. If one fails, the old version
keeps running. Keep migrations additive (new tables, new nullable or defaulted
columns) so the previous release still works against the new schema; then a
rollback is just `SPANLENS_VERSION=<previous>` and `dc up -d`.

## 7. Backups

PostgreSQL holds accounts, keys, settings and alert rules, so it is backed up
nightly:

```sh
crontab -e
15 3 * * * /opt/spanlens/deploy/scripts/pg-backup.sh >> /var/log/spanlens-backup.log 2>&1
```

Dumps go to `/var/backups/spanlens` (the newest 14 are kept). Copy them off the
VM too, for example with `rclone` or your provider's object storage.

Test a restore regularly. This loads a dump into a scratch database, counts
rows and drops it, without touching the live database:

```sh
deploy/scripts/pg-restore-check.sh /var/backups/spanlens/spanlens-<time>.dump
```

CI runs the same backup and restore check on every push.

Telemetry in ClickHouse is not backed up. It expires by TTL anyway, and after
losing it the system recovers by itself: new data keeps arriving. Treat a
ClickHouse volume loss as losing recent history, not as an outage.

## 8. Limits and monitoring

ClickHouse stops at 2.5 GiB (`deploy/compose/clickhouse/memory.xml`) inside a
3 GiB container limit, so a heavy query fails instead of the server being
killed. Redpanda runs with 1 GiB and Redis with 256 MiB (cache only, no
persistence).

Grafana at `https://grafana.example.com` (basic auth, then the Grafana admin
login) has the Spanlens dashboard. What to do when something on it looks wrong
is in [runbooks/](runbooks/).
