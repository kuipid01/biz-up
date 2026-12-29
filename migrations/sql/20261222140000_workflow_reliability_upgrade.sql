-- +goose Up

ALTER TABLE automation_events
    ADD COLUMN IF NOT EXISTS locked_by VARCHAR(128) NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS locked_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS lease_expires_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS attempt_count INTEGER NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS max_attempts INTEGER NOT NULL DEFAULT 8,
    ADD COLUMN IF NOT EXISTS next_attempt_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS dead_lettered_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS fencing_token BIGINT NOT NULL DEFAULT 0;

CREATE INDEX IF NOT EXISTS idx_automation_events_claimable
    ON automation_events (status, available_at, next_attempt_at, created_at);
CREATE INDEX IF NOT EXISTS idx_automation_events_expired_lease
    ON automation_events (status, lease_expires_at);

ALTER TABLE automation_executions
    ADD COLUMN IF NOT EXISTS locked_by VARCHAR(128) NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS locked_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS lease_expires_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS fencing_token BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS attempt_count INTEGER NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS max_attempts INTEGER NOT NULL DEFAULT 5,
    ADD COLUMN IF NOT EXISTS next_attempt_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS wait_until TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS wait_node_id VARCHAR(120) NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS cancellation_requested_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS dead_lettered_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS last_error TEXT NOT NULL DEFAULT '';

CREATE INDEX IF NOT EXISTS idx_automation_executions_claimable
    ON automation_executions (status, next_attempt_at, wait_until, created_at);
CREATE INDEX IF NOT EXISTS idx_automation_executions_expired_lease
    ON automation_executions (status, lease_expires_at);
CREATE INDEX IF NOT EXISTS idx_automation_executions_waiting
    ON automation_executions (status, wait_until);

ALTER TABLE automation_node_executions
    ADD COLUMN IF NOT EXISTS next_attempt_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS max_attempts INTEGER NOT NULL DEFAULT 3,
    ADD COLUMN IF NOT EXISTS retryable BOOLEAN NOT NULL DEFAULT TRUE,
    ADD COLUMN IF NOT EXISTS last_error TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS operation_key VARCHAR(180) NOT NULL DEFAULT '';

CREATE UNIQUE INDEX IF NOT EXISTS uq_automation_node_execution_operation
    ON automation_node_executions (execution_id, node_id, operation_key)
    WHERE operation_key <> '';

CREATE TABLE IF NOT EXISTS automation_action_intents (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id UUID NOT NULL REFERENCES businesses(id) ON UPDATE CASCADE ON DELETE CASCADE,
    execution_id UUID NOT NULL REFERENCES automation_executions(id) ON UPDATE CASCADE ON DELETE CASCADE,
    node_id VARCHAR(120) NOT NULL,
    action_type VARCHAR(80) NOT NULL,
    operation_key VARCHAR(180) NOT NULL,
    status VARCHAR(20) NOT NULL DEFAULT 'pending',
    provider_reference VARCHAR(255) NOT NULL DEFAULT '',
    request_payload JSONB NOT NULL DEFAULT '{}',
    response_payload JSONB NOT NULL DEFAULT '{}',
    error TEXT NOT NULL DEFAULT '',
    attempt_count INTEGER NOT NULL DEFAULT 0,
    max_attempts INTEGER NOT NULL DEFAULT 5,
    next_attempt_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    locked_by VARCHAR(128) NOT NULL DEFAULT '',
    lease_expires_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    completed_at TIMESTAMPTZ,
    UNIQUE (execution_id, node_id, operation_key),
    CONSTRAINT automation_action_intents_status CHECK (
        status IN ('pending','claimed','succeeded','failed','unknown','dead')
    )
);

CREATE INDEX IF NOT EXISTS idx_automation_action_intents_ready
    ON automation_action_intents (status, next_attempt_at, created_at);
CREATE INDEX IF NOT EXISTS idx_automation_action_intents_lease
    ON automation_action_intents (status, lease_expires_at);

CREATE TABLE IF NOT EXISTS automation_webhook_deliveries (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id UUID NOT NULL REFERENCES businesses(id) ON UPDATE CASCADE ON DELETE CASCADE,
    execution_id UUID NOT NULL REFERENCES automation_executions(id) ON UPDATE CASCADE ON DELETE CASCADE,
    node_id VARCHAR(120) NOT NULL,
    operation_key VARCHAR(180) NOT NULL,
    url TEXT NOT NULL,
    payload JSONB NOT NULL DEFAULT '{}',
    status VARCHAR(20) NOT NULL DEFAULT 'pending',
    attempt_count INTEGER NOT NULL DEFAULT 0,
    max_attempts INTEGER NOT NULL DEFAULT 8,
    next_attempt_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    response_status INTEGER,
    response_body TEXT NOT NULL DEFAULT '',
    error TEXT NOT NULL DEFAULT '',
    locked_by VARCHAR(128) NOT NULL DEFAULT '',
    lease_expires_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    completed_at TIMESTAMPTZ,
    UNIQUE (execution_id, node_id, operation_key),
    CONSTRAINT automation_webhook_deliveries_status CHECK (
        status IN ('pending','sending','succeeded','failed','dead','unknown')
    )
);

CREATE INDEX IF NOT EXISTS idx_automation_webhook_ready
    ON automation_webhook_deliveries (status, next_attempt_at, created_at);
CREATE INDEX IF NOT EXISTS idx_automation_webhook_lease
    ON automation_webhook_deliveries (status, lease_expires_at);

-- +goose Down
DROP TABLE IF EXISTS automation_webhook_deliveries;
DROP TABLE IF EXISTS automation_action_intents;

ALTER TABLE automation_node_executions
    DROP COLUMN IF EXISTS operation_key,
    DROP COLUMN IF EXISTS last_error,
    DROP COLUMN IF EXISTS retryable,
    DROP COLUMN IF EXISTS max_attempts,
    DROP COLUMN IF EXISTS next_attempt_at;

DROP INDEX IF EXISTS idx_automation_executions_waiting;
DROP INDEX IF EXISTS idx_automation_executions_expired_lease;
DROP INDEX IF EXISTS idx_automation_executions_claimable;
ALTER TABLE automation_executions
    DROP COLUMN IF EXISTS last_error,
    DROP COLUMN IF EXISTS dead_lettered_at,
    DROP COLUMN IF EXISTS cancellation_requested_at,
    DROP COLUMN IF EXISTS wait_node_id,
    DROP COLUMN IF EXISTS wait_until,
    DROP COLUMN IF EXISTS next_attempt_at,
    DROP COLUMN IF EXISTS max_attempts,
    DROP COLUMN IF EXISTS attempt_count,
    DROP COLUMN IF EXISTS fencing_token,
    DROP COLUMN IF EXISTS lease_expires_at,
    DROP COLUMN IF EXISTS locked_at,
    DROP COLUMN IF EXISTS locked_by;

DROP INDEX IF EXISTS idx_automation_events_expired_lease;
DROP INDEX IF EXISTS idx_automation_events_claimable;
ALTER TABLE automation_events
    DROP COLUMN IF EXISTS fencing_token,
    DROP COLUMN IF EXISTS dead_lettered_at,
    DROP COLUMN IF EXISTS next_attempt_at,
    DROP COLUMN IF EXISTS max_attempts,
    DROP COLUMN IF EXISTS attempt_count,
    DROP COLUMN IF EXISTS lease_expires_at,
    DROP COLUMN IF EXISTS locked_at,
    DROP COLUMN IF EXISTS locked_by;
