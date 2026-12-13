-- name: CreateAlertRule :one
INSERT INTO alert_rules (tenant_id, name, kind, service, span_name, log_query, comparator, threshold,
                         window_s, for_s, severity, webhook_url, secret_ciphertext, enabled, created_by)
VALUES (@tenant_id, @name, @kind, @service, @span_name, @log_query, @comparator, @threshold,
        @window_s, @for_s, @severity, @webhook_url, @secret_ciphertext, @enabled, @created_by)
RETURNING *;

-- name: CreateAlertState :exec
INSERT INTO alert_states (rule_id) VALUES ($1);

-- name: ListAlertRules :many
-- Rules with their current state, for the rules table.
SELECT r.id, r.tenant_id, r.name, r.kind, r.service, r.span_name, r.log_query, r.comparator, r.threshold,
       r.window_s, r.for_s, r.severity, r.webhook_url, r.enabled, r.created_by, r.created_at, r.updated_at,
       s.state, s.since, s.last_value, s.last_evaluated_at
FROM alert_rules r
JOIN alert_states s ON s.rule_id = r.id
WHERE r.tenant_id = $1
ORDER BY r.created_at DESC
LIMIT 500;

-- name: GetAlertRule :one
SELECT r.id, r.tenant_id, r.name, r.kind, r.service, r.span_name, r.log_query, r.comparator, r.threshold,
       r.window_s, r.for_s, r.severity, r.webhook_url, r.enabled, r.created_by, r.created_at, r.updated_at,
       s.state, s.since, s.last_value, s.last_evaluated_at
FROM alert_rules r
JOIN alert_states s ON s.rule_id = r.id
WHERE r.id = $1 AND r.tenant_id = $2;

-- name: GetAlertRuleSecret :one
SELECT secret_ciphertext, webhook_url FROM alert_rules WHERE id = $1 AND tenant_id = $2;

-- name: UpdateAlertRule :one
UPDATE alert_rules
SET name = @name, kind = @kind, service = @service, span_name = @span_name, log_query = @log_query,
    comparator = @comparator, threshold = @threshold, window_s = @window_s, for_s = @for_s,
    severity = @severity, webhook_url = @webhook_url, enabled = @enabled, updated_at = now()
WHERE id = @id AND tenant_id = @tenant_id
RETURNING id;

-- name: RotateAlertRuleSecret :one
UPDATE alert_rules SET secret_ciphertext = @secret_ciphertext, updated_at = now()
WHERE id = @id AND tenant_id = @tenant_id
RETURNING id;

-- name: ResetAlertState :exec
-- After an edit the old state no longer describes the new condition.
UPDATE alert_states SET state = 'ok', since = now(), clear_since = NULL, last_value = NULL, last_evaluated_at = NULL
WHERE rule_id = $1;

-- name: DeleteAlertRule :one
DELETE FROM alert_rules WHERE id = $1 AND tenant_id = $2 RETURNING id, name;

-- name: ListEnabledAlertRules :many
-- Every tenant's enabled rules, for the evaluator (one instance holds the
-- leader lock).
SELECT r.id, r.tenant_id, r.name, r.kind, r.service, r.span_name, r.log_query, r.comparator, r.threshold,
       r.window_s, r.for_s, r.severity,
       s.state, s.since, s.clear_since
FROM alert_rules r
JOIN alert_states s ON s.rule_id = r.id
WHERE r.enabled
ORDER BY r.id;

-- name: RecordAlertEvaluation :exec
UPDATE alert_states
SET state = @state, since = @since, clear_since = @clear_since, last_value = @last_value, last_evaluated_at = @evaluated_at
WHERE rule_id = @rule_id;

-- name: InsertAlertEvent :one
INSERT INTO alert_events (rule_id, tenant_id, from_state, to_state, value, example_trace_ids, at)
VALUES (@rule_id, @tenant_id, @from_state, @to_state, @value, @example_trace_ids, @at)
RETURNING id;

-- name: InsertNotificationDelivery :exec
INSERT INTO notification_deliveries (id, event_id, rule_id, payload) VALUES (@id, @event_id, @rule_id, @payload);

-- name: ListAlertEvents :many
-- Newest first. The cursor is the last row's (at, id); rule_id is optional.
SELECT e.id, e.rule_id, r.name AS rule_name, e.from_state, e.to_state, e.value, e.example_trace_ids, e.at
FROM alert_events e
JOIN alert_rules r ON r.id = e.rule_id
WHERE e.tenant_id = @tenant_id
  AND (sqlc.narg(rule_id)::uuid IS NULL OR e.rule_id = sqlc.narg(rule_id)::uuid)
  AND (sqlc.narg(before_at)::timestamptz IS NULL OR (e.at, e.id) < (sqlc.narg(before_at)::timestamptz, sqlc.narg(before_id)::uuid))
ORDER BY e.at DESC, e.id DESC
LIMIT @row_limit;

-- name: ListDueDeliveries :many
-- Deliveries whose next attempt is due, with what is needed to send them.
-- Only the evaluator leader sends. If leadership briefly overlaps (the old
-- leader's connection dropped mid-send), a delivery can go out twice under
-- the same webhook-id, which receivers deduplicate on.
SELECT d.id, d.payload, d.attempts, r.webhook_url, r.secret_ciphertext, r.tenant_id
FROM notification_deliveries d
JOIN alert_rules r ON r.id = d.rule_id
WHERE d.status = 'pending' AND d.next_attempt_at <= now()
ORDER BY d.next_attempt_at
LIMIT @row_limit;

-- name: MarkDeliveryDelivered :exec
UPDATE notification_deliveries
SET status = 'delivered', attempts = attempts + 1, last_status_code = @status_code, last_error = NULL, delivered_at = now()
WHERE id = @id;

-- name: MarkDeliveryRetry :exec
UPDATE notification_deliveries
SET attempts = attempts + 1, last_status_code = @status_code, last_error = @last_error, next_attempt_at = @next_attempt_at
WHERE id = @id;

-- name: MarkDeliveryFailed :exec
UPDATE notification_deliveries
SET status = 'failed', attempts = attempts + 1, last_status_code = @status_code, last_error = @last_error
WHERE id = @id;

-- name: ListEventDeliveries :many
SELECT id, event_id, status, attempts, last_status_code, last_error, delivered_at, created_at
FROM notification_deliveries
WHERE event_id = ANY(@event_ids::uuid[])
ORDER BY created_at;
