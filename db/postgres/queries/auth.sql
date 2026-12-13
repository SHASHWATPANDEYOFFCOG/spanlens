-- name: CreateTenant :one
INSERT INTO tenants (name, slug) VALUES ($1, $2)
RETURNING *;

-- name: CreateTenantDefaults :exec
-- Default quota, retention and sampling rows for a new tenant.
WITH q AS (INSERT INTO quotas (tenant_id) VALUES (@tenant_id)),
     r AS (INSERT INTO retention_policies (tenant_id) VALUES (@tenant_id))
INSERT INTO sampling_policies (tenant_id) VALUES (@tenant_id);

-- name: CreateUser :one
INSERT INTO users (email, password_hash) VALUES ($1, $2)
RETURNING *;

-- name: GetUserByEmail :one
SELECT * FROM users WHERE lower(email) = lower(@email);

-- name: CreateMembership :exec
INSERT INTO memberships (tenant_id, user_id, role) VALUES ($1, $2, $3);

-- name: GetMembership :one
SELECT m.role, t.id AS tenant_id, t.name AS tenant_name, t.slug AS tenant_slug
FROM memberships m JOIN tenants t ON t.id = m.tenant_id
WHERE m.user_id = $1 AND m.tenant_id = $2;

-- name: GetMembershipBySlug :one
SELECT m.role, t.id AS tenant_id, t.name AS tenant_name, t.slug AS tenant_slug
FROM memberships m JOIN tenants t ON t.id = m.tenant_id
WHERE m.user_id = $1 AND t.slug = $2;

-- name: GetFirstMembership :one
-- The tenant a user lands in when they do not choose one at login.
SELECT m.role, t.id AS tenant_id, t.name AS tenant_name, t.slug AS tenant_slug
FROM memberships m JOIN tenants t ON t.id = m.tenant_id
WHERE m.user_id = $1
ORDER BY m.created_at, t.id
LIMIT 1;

-- name: CreateRefreshToken :exec
INSERT INTO refresh_tokens (family_id, user_id, tenant_id, token_hash, expires_at)
VALUES ($1, $2, $3, $4, $5);

-- name: GetRefreshTokenForUpdate :one
-- Row lock so two concurrent refreshes with the same token cannot both win.
SELECT * FROM refresh_tokens WHERE token_hash = $1 FOR UPDATE;

-- name: MarkRefreshTokenUsed :exec
UPDATE refresh_tokens SET used_at = now() WHERE id = $1;

-- name: RevokeRefreshFamily :exec
UPDATE refresh_tokens SET revoked_at = now()
WHERE family_id = $1 AND revoked_at IS NULL;

-- name: DeleteExpiredRefreshTokens :execrows
DELETE FROM refresh_tokens WHERE expires_at < now() - interval '1 day';

-- name: InsertAudit :exec
INSERT INTO audit_log (tenant_id, actor_user_id, action, target, metadata)
VALUES ($1, $2, $3, $4, $5);

-- name: GetUserByID :one
SELECT * FROM users WHERE id = $1;
