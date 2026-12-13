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
