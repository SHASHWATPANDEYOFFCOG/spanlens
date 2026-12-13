-- name: GetRetentionPolicy :one
SELECT tenant_id, traces_days, logs_days, updated_at FROM retention_policies WHERE tenant_id = $1;

-- name: UpdateRetentionPolicy :one
-- Applies to data written from now on: retention_days is copied into each
-- ClickHouse row at insert, so rows already stored keep their old TTL.
UPDATE retention_policies SET traces_days = @traces_days, logs_days = @logs_days, updated_at = now()
WHERE tenant_id = @tenant_id
RETURNING tenant_id, traces_days, logs_days, updated_at;

-- name: GetQuota :one
SELECT tenant_id, spans_per_sec, logs_per_sec, max_payload_bytes, updated_at FROM quotas WHERE tenant_id = $1;

-- name: UpdateQuota :one
UPDATE quotas SET spans_per_sec = @spans_per_sec, logs_per_sec = @logs_per_sec, max_payload_bytes = @max_payload_bytes, updated_at = now()
WHERE tenant_id = @tenant_id
RETURNING tenant_id, spans_per_sec, logs_per_sec, max_payload_bytes, updated_at;

-- name: ListMembers :many
SELECT u.id, u.email, m.role, m.created_at
FROM memberships m
JOIN users u ON u.id = m.user_id
WHERE m.tenant_id = $1 AND u.disabled_at IS NULL
ORDER BY m.created_at;
