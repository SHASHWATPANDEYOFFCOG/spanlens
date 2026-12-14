-- Control plane: tenants, users, memberships, sessions, API keys and the
-- per-tenant settings ingest needs (quotas, retention, sampling).
-- Alert tables are in 00002_alerts.sql.
--
-- uuidv7() is built into PostgreSQL 18. Time-ordered UUIDs keep B-tree
-- inserts append-only, unlike random v4 UUIDs.

-- +goose Up
CREATE TABLE tenants (
    id         uuid PRIMARY KEY DEFAULT uuidv7(),
    name       text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 100),
    slug       text NOT NULL UNIQUE CHECK (slug ~ '^[a-z0-9](?:[a-z0-9-]{0,46}[a-z0-9])?$'),
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE users (
    id            uuid PRIMARY KEY DEFAULT uuidv7(),
    email         text NOT NULL CHECK (char_length(email) BETWEEN 3 AND 254),
    password_hash text NOT NULL,
    created_at    timestamptz NOT NULL DEFAULT now(),
    disabled_at   timestamptz
);
-- Emails are compared case-insensitively.
CREATE UNIQUE INDEX users_email_lower_key ON users (lower(email));

CREATE TABLE memberships (
    tenant_id  uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    user_id    uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    role       text NOT NULL CHECK (role IN ('viewer', 'developer', 'admin', 'owner')),
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (tenant_id, user_id)
);
CREATE INDEX memberships_user_idx ON memberships (user_id);

-- Refresh tokens rotate on every use. All tokens from one login share a
-- family_id; presenting an already-used token revokes the whole family
-- (it means the token was copied).
CREATE TABLE refresh_tokens (
    id         uuid PRIMARY KEY DEFAULT uuidv7(),
    family_id  uuid NOT NULL,
    user_id    uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    tenant_id  uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    token_hash bytea NOT NULL UNIQUE CHECK (octet_length(token_hash) = 32),
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    used_at    timestamptz,
    revoked_at timestamptz,
    CHECK (expires_at > created_at)
);
CREATE INDEX refresh_tokens_family_idx ON refresh_tokens (family_id);
CREATE INDEX refresh_tokens_expires_idx ON refresh_tokens (expires_at);

CREATE TABLE api_keys (
    id           uuid PRIMARY KEY DEFAULT uuidv7(),
    tenant_id    uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    name         text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 100),
    kind         text NOT NULL CHECK (kind IN ('ingest', 'query')),
    prefix       text NOT NULL UNIQUE CHECK (prefix ~ '^[0-9a-f]{8}$'),
    key_hash     bytea NOT NULL CHECK (octet_length(key_hash) = 32),
    created_by   uuid REFERENCES users (id) ON DELETE SET NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    last_used_at timestamptz,
    revoked_at   timestamptz
);
CREATE INDEX api_keys_tenant_idx ON api_keys (tenant_id, created_at DESC);

CREATE TABLE quotas (
    tenant_id         uuid PRIMARY KEY REFERENCES tenants (id) ON DELETE CASCADE,
    spans_per_sec     integer NOT NULL DEFAULT 5000 CHECK (spans_per_sec > 0),
    logs_per_sec      integer NOT NULL DEFAULT 5000 CHECK (logs_per_sec > 0),
    max_payload_bytes integer NOT NULL DEFAULT 4194304 CHECK (max_payload_bytes BETWEEN 1024 AND 67108864),
    updated_at        timestamptz NOT NULL DEFAULT now()
);

-- Copied into ClickHouse's retention_days column at insert time.
CREATE TABLE retention_policies (
    tenant_id   uuid PRIMARY KEY REFERENCES tenants (id) ON DELETE CASCADE,
    traces_days smallint NOT NULL DEFAULT 7 CHECK (traces_days BETWEEN 1 AND 365),
    logs_days   smallint NOT NULL DEFAULT 7 CHECK (logs_days BETWEEN 1 AND 365),
    updated_at  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE sampling_policies (
    tenant_id         uuid PRIMARY KEY REFERENCES tenants (id) ON DELETE CASCADE,
    -- Always true in v1: error traces are never sampled out.
    keep_errors       boolean NOT NULL DEFAULT true CHECK (keep_errors),
    -- Per-service slow thresholds, e.g. {"checkout": 800}.
    slow_threshold_ms jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(slow_threshold_ms) = 'object'),
    base_rate         double precision NOT NULL DEFAULT 0.1 CHECK (base_rate BETWEEN 0 AND 1),
    decision_wait_ms  integer NOT NULL DEFAULT 10000 CHECK (decision_wait_ms BETWEEN 1000 AND 120000),
    updated_at        timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE audit_log (
    id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id     uuid REFERENCES tenants (id) ON DELETE SET NULL,
    actor_user_id uuid REFERENCES users (id) ON DELETE SET NULL,
    action        text NOT NULL,
    target        text,
    metadata      jsonb NOT NULL DEFAULT '{}',
    created_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX audit_log_tenant_idx ON audit_log (tenant_id, created_at DESC);

-- +goose Down
DROP TABLE audit_log;
DROP TABLE sampling_policies;
DROP TABLE retention_policies;
DROP TABLE quotas;
DROP TABLE api_keys;
DROP TABLE refresh_tokens;
DROP TABLE memberships;
DROP TABLE users;
DROP TABLE tenants;
