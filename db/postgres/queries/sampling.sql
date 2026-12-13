-- name: ListSamplingPolicies :many
-- The processor loads every tenant's policy every POLICY_REFRESH; the table
-- has one small row per tenant that changed its defaults.
SELECT tenant_id, slow_threshold_ms, base_rate, decision_wait_ms
FROM sampling_policies;

-- name: GetSamplingPolicy :one
SELECT tenant_id, keep_errors, slow_threshold_ms, base_rate, decision_wait_ms, updated_at
FROM sampling_policies
WHERE tenant_id = $1;

-- name: UpsertSamplingPolicy :one
INSERT INTO sampling_policies (tenant_id, slow_threshold_ms, base_rate, decision_wait_ms, updated_at)
VALUES ($1, $2, $3, $4, now())
ON CONFLICT (tenant_id) DO UPDATE
SET slow_threshold_ms = EXCLUDED.slow_threshold_ms,
    base_rate         = EXCLUDED.base_rate,
    decision_wait_ms  = EXCLUDED.decision_wait_ms,
    updated_at        = now()
RETURNING tenant_id, keep_errors, slow_threshold_ms, base_rate, decision_wait_ms, updated_at;
