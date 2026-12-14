# Security

Threat model for a single-VM deployment as described in
[deploy.md](deploy.md). Assets, in order of value: tenants' telemetry (may
contain personal data despite redaction), account credentials and sessions,
API keys, webhook signing secrets, and service availability.

## STRIDE

| Threat | Where | Mitigation | Gaps |
| --- | --- | --- | --- |
| **Spoofing** a user | api | Passwords hashed with argon2id (19 MiB, t=2), minimum 12 characters. Access tokens are 15-minute HS256 JWTs kept in memory by the web app. Refresh tokens are opaque, rotated on every use, stored as SHA-256, and sent only as an HttpOnly, Secure, SameSite=Strict cookie scoped to `/api/v1/auth`. Reuse of a rotated token revokes the whole session family. | No login rate limit or lockout. No MFA. No email verification or password reset. Sign-up is open: anyone can create a workspace, each with the default ingest quota. |
| **Spoofing** a sender | ingest | Every OTLP request needs an ingest key; keys are random, stored as SHA-256, compared in constant time. Ingest keys cannot call the query API. | Revocation takes up to 30 s to reach ingest (key cache). |
| **Spoofing** Spanlens to a webhook receiver | alerts | Standard Webhooks signatures (HMAC-SHA256 over id, timestamp and body) with a per-rule secret shown once. Receivers can reject old timestamps. | Receivers have to verify; nothing forces them to. |
| **Tampering** with telemetry in transit | Caddy, ingest | TLS for every public endpoint (OTLP/HTTP and OTLP/gRPC share 443). Inside the VM, traffic stays on the Compose network. | Traffic inside the VM is not encrypted. |
| **Tampering** with stored data | PostgreSQL, ClickHouse | Stores are not published on the host in production. All PostgreSQL access goes through sqlc-generated, parameterized queries; ClickHouse queries use bound parameters. | Disk encryption depends on the VM provider. |
| **Repudiation** | api | The audit log records sign-ups, sign-ins, sign-outs, refresh-token reuse, API key creation and revocation, alert-rule changes and settings changes, with tenant, user and time. | No UI for the audit log yet; read it with SQL. |
| **Information disclosure** across tenants | api, ClickHouse | Tenant ID comes from the verified token, never from the request, and every query filters on it (it leads every ClickHouse sort key). Integration tests check isolation. | A missed filter in a new query would leak; reviews and tests are the defence. |
| **Information disclosure** in telemetry | ingest | Attribute redaction for configured keys (`REDACT_ATTRIBUTE_KEYS`) and card-number patterns before data reaches Redpanda. Logs never include headers, bodies, passwords, tokens or keys. | Redaction is pattern-based; free-text log bodies can still contain personal data. |
| **Information disclosure** of secrets | api | API keys and webhook secrets are shown once. Webhook secrets are stored with AES-256-GCM under `MASTER_ENCRYPTION_KEY`, with the tenant ID as associated data. Webhook URLs are masked in API responses. Prometheus `/metrics` is blocked at Caddy. | `MASTER_ENCRYPTION_KEY` and `JWT_SIGNING_KEY` live in `.env`; no rotation tooling. |
| **Information disclosure** via the browser | web | HSTS, `nosniff`, `X-Frame-Options: DENY` and a strict referrer policy set by Caddy. | No Content-Security-Policy yet. |
| **Denial of service** by a tenant | ingest | Per-tenant span and log rates (Redis token buckets) and payload size limits; 429 and 413 responses. Redpanda absorbs bursts and the processor applies backpressure. | If Redis is unreachable, quota checks fail open (counted in `spanlens_quota_redis_errors_total`) so ingest keeps accepting data. One busy tenant can still fill shared disk within its quota. |
| **Denial of service** by queries | api | Every query needs a time range (max 7 days by default) and runs with `max_execution_time`, `max_rows_to_read` and result limits; over-limit queries return 422. Live tail streams are capped per tenant. | No per-tenant query concurrency limit. |
| **Elevation of privilege** | api | Roles viewer < developer < admin < owner, checked on every route. Only owners change quotas; admins manage keys and settings; developers manage alert rules. | No invite flow: membership changes need SQL. |
| **SSRF** via webhooks | alerts | URLs must be https. The host is checked when a rule is saved and again at connection time (dial-time IP check), so DNS rebinding to private, loopback, link-local or metadata addresses is refused. Redirects and proxies are not followed. | `ALLOW_PRIVATE_WEBHOOKS` disables the check; it is meant for local testing only. |

## Supply chain

- Go and npm dependencies are pinned by lock files; `govulncheck` runs in CI.
- GitHub Actions are pinned to commit SHAs.
- gitleaks scans the history and Trivy scans the repository on every push;
  release images are scanned by Trivy before they are pushed.
- Service images are distroless and run as a non-root user.

## Reporting

Report security issues privately to the repository owner through GitHub, not
in a public issue.
