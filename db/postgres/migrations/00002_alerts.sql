-- Alerting: rules, their current state, the history of state changes and a
-- durable queue of webhook deliveries.
--
-- Two columns go beyond the list in docs/PROMPT.md, because the evaluator
-- cannot work without them:
--   alert_rules.log_query     the words a log_match_count rule counts
--   alert_states.clear_since  when a firing rule's value last went back
--                             under the threshold; the rule resolves once
--                             it has stayed clear for one full window

-- +goose Up
CREATE TABLE alert_rules (
    id                uuid PRIMARY KEY DEFAULT uuidv7(),
    tenant_id         uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    name              text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 100),
    kind              text NOT NULL CHECK (kind IN ('error_rate', 'p95_latency', 'log_match_count')),
    -- Empty only for log_match_count, where it means every service.
    service           text NOT NULL DEFAULT '' CHECK (char_length(service) <= 256),
    span_name         text NOT NULL DEFAULT '' CHECK (char_length(span_name) <= 256),
    log_query         text NOT NULL DEFAULT '' CHECK (char_length(log_query) <= 200),
    comparator        text NOT NULL CHECK (comparator IN ('gt', 'gte', 'lt', 'lte')),
    -- error_rate: a fraction 0-1; p95_latency: milliseconds; log_match_count: lines.
    threshold         double precision NOT NULL CHECK (threshold >= 0),
    window_s          integer NOT NULL CHECK (window_s BETWEEN 60 AND 86400),
    for_s             integer NOT NULL DEFAULT 0 CHECK (for_s BETWEEN 0 AND 86400),
    severity          text NOT NULL CHECK (severity IN ('info', 'warning', 'critical')),
    webhook_url       text NOT NULL CHECK (char_length(webhook_url) BETWEEN 1 AND 2048),
    -- AES-256-GCM under MASTER_ENCRYPTION_KEY: nonce || ciphertext || tag.
    secret_ciphertext bytea NOT NULL,
    enabled           boolean NOT NULL DEFAULT true,
    created_by        uuid REFERENCES users (id) ON DELETE SET NULL,
    created_at        timestamptz NOT NULL DEFAULT now(),
    updated_at        timestamptz NOT NULL DEFAULT now(),
    CHECK (kind = 'log_match_count' OR service <> ''),
    CHECK (kind <> 'log_match_count' OR log_query <> ''),
    CHECK (kind <> 'error_rate' OR threshold <= 1)
);
CREATE INDEX alert_rules_tenant_idx ON alert_rules (tenant_id, created_at DESC);

CREATE TABLE alert_states (
    rule_id           uuid PRIMARY KEY REFERENCES alert_rules (id) ON DELETE CASCADE,
    state             text NOT NULL DEFAULT 'ok' CHECK (state IN ('ok', 'pending', 'firing')),
    since             timestamptz NOT NULL DEFAULT now(),
    clear_since       timestamptz,
    last_value        double precision,
    last_evaluated_at timestamptz
);

CREATE TABLE alert_events (
    id                uuid PRIMARY KEY DEFAULT uuidv7(),
    rule_id           uuid NOT NULL REFERENCES alert_rules (id) ON DELETE CASCADE,
    tenant_id         uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    from_state        text NOT NULL CHECK (from_state IN ('ok', 'pending', 'firing')),
    to_state          text NOT NULL CHECK (to_state IN ('ok', 'pending', 'firing')),
    value             double precision,
    example_trace_ids text[] NOT NULL DEFAULT '{}' CHECK (cardinality(example_trace_ids) <= 3),
    at                timestamptz NOT NULL DEFAULT now(),
    CHECK (from_state <> to_state)
);
-- History pages read newest first, per rule or per tenant; id breaks ties
-- for the cursor.
CREATE INDEX alert_events_rule_idx ON alert_events (rule_id, at DESC, id DESC);
CREATE INDEX alert_events_tenant_idx ON alert_events (tenant_id, at DESC, id DESC);

-- One row per webhook send. The payload is fixed when the event is written,
-- so every retry sends the same bytes under the same webhook-id (the
-- delivery id), which lets receivers deduplicate.
CREATE TABLE notification_deliveries (
    id               uuid PRIMARY KEY DEFAULT uuidv7(),
    event_id         uuid NOT NULL REFERENCES alert_events (id) ON DELETE CASCADE,
    rule_id          uuid NOT NULL REFERENCES alert_rules (id) ON DELETE CASCADE,
    payload          jsonb NOT NULL,
    status           text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'delivered', 'failed')),
    attempts         smallint NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    next_attempt_at  timestamptz NOT NULL DEFAULT now(),
    last_status_code integer,
    last_error       text CHECK (char_length(last_error) <= 500),
    delivered_at     timestamptz,
    created_at       timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX notification_deliveries_due_idx ON notification_deliveries (next_attempt_at) WHERE status = 'pending';
CREATE INDEX notification_deliveries_event_idx ON notification_deliveries (event_id);

-- +goose Down
DROP TABLE notification_deliveries;
DROP TABLE alert_events;
DROP TABLE alert_states;
DROP TABLE alert_rules;
