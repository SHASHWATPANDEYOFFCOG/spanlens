-- name: CreateAPIKey :one
INSERT INTO api_keys (tenant_id, name, kind, prefix, key_hash, created_by)
VALUES ($1, $2, $3, $4, $5, $6)
RETURNING id, tenant_id, name, kind, prefix, created_by, created_at, last_used_at, revoked_at;

-- name: ListAPIKeys :many
-- Never returns key_hash: the API has no reason to send it anywhere.
SELECT id, tenant_id, name, kind, prefix, created_by, created_at, last_used_at, revoked_at
FROM api_keys
WHERE tenant_id = $1
ORDER BY created_at DESC;

-- name: RevokeAPIKey :one
-- Scoped by tenant so one tenant can never revoke another tenant's key.
UPDATE api_keys SET revoked_at = now()
WHERE id = $1 AND tenant_id = $2 AND revoked_at IS NULL
RETURNING id, tenant_id, name, kind, prefix, created_by, created_at, last_used_at, revoked_at;

-- name: GetAPIKeyByPrefix :one
SELECT * FROM api_keys WHERE prefix = $1;

-- name: TouchAPIKey :exec
-- Updated at most once a minute per key to avoid a write on every request.
UPDATE api_keys SET last_used_at = now()
WHERE id = $1 AND (last_used_at IS NULL OR last_used_at < now() - interval '1 minute');

-- name: GetIngestKey :one
-- Everything ingest needs for one key in a single round trip: the hash to
-- compare, the tenant's limits and the retention copied into each row.
SELECT k.id, k.tenant_id, k.kind, k.key_hash, k.revoked_at,
       q.spans_per_sec, q.logs_per_sec, q.max_payload_bytes,
       r.traces_days, r.logs_days
FROM api_keys k
JOIN quotas q ON q.tenant_id = k.tenant_id
JOIN retention_policies r ON r.tenant_id = k.tenant_id
WHERE k.prefix = $1;
