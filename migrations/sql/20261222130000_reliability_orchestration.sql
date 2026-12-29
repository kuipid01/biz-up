-- +goose Up

ALTER TABLE conversation_turns
    ADD COLUMN IF NOT EXISTS priority_tier VARCHAR(20) NOT NULL DEFAULT 'free',
    ADD COLUMN IF NOT EXISTS priority_weight INTEGER NOT NULL DEFAULT 10,
    ADD COLUMN IF NOT EXISTS work_class VARCHAR(30) NOT NULL DEFAULT 'interactive',
    ADD COLUMN IF NOT EXISTS effective_priority BIGINT NOT NULL DEFAULT 10,
    ADD COLUMN IF NOT EXISTS estimated_input_tokens INTEGER NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS actual_input_tokens INTEGER NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS actual_output_tokens INTEGER NOT NULL DEFAULT 0;

CREATE INDEX IF NOT EXISTS idx_conversation_turns_scheduling
    ON conversation_turns (status, effective_priority DESC, created_at ASC);

CREATE TABLE IF NOT EXISTS inbound_work_items (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    webhook_event_id UUID NOT NULL,
    connection_id UUID NOT NULL,
    business_id UUID NOT NULL,
    provider_message_id VARCHAR(128) NOT NULL,
    status VARCHAR(20) NOT NULL DEFAULT 'pending',
    payload JSONB NOT NULL DEFAULT '{}',
    attempts INTEGER NOT NULL DEFAULT 0,
    max_attempts INTEGER NOT NULL DEFAULT 10,
    next_attempt_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    locked_by VARCHAR(128) NOT NULL DEFAULT '',
    lease_expires_at TIMESTAMPTZ,
    last_error TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    processed_at TIMESTAMPTZ,
    CONSTRAINT inbound_work_items_status CHECK (status IN ('pending', 'processing', 'retry_wait', 'completed', 'failed'))
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_inbound_work_provider_message
    ON inbound_work_items (connection_id, provider_message_id);
CREATE INDEX IF NOT EXISTS idx_inbound_work_ready
    ON inbound_work_items (status, next_attempt_at, created_at);
CREATE INDEX IF NOT EXISTS idx_inbound_work_lease
    ON inbound_work_items (status, lease_expires_at);

CREATE TABLE IF NOT EXISTS provider_gateway_state (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    provider VARCHAR(40) NOT NULL,
    model VARCHAR(160) NOT NULL,
    rpm_limit INTEGER NOT NULL DEFAULT 0,
    tpm_limit INTEGER NOT NULL DEFAULT 0,
    max_concurrent INTEGER NOT NULL DEFAULT 16,
    rpm_count INTEGER NOT NULL DEFAULT 0,
    tpm_reserved INTEGER NOT NULL DEFAULT 0,
    concurrent_count INTEGER NOT NULL DEFAULT 0,
    rpm_window_started_at TIMESTAMPTZ,
    tpm_window_started_at TIMESTAMPTZ,
    cooldown_until TIMESTAMPTZ,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT uq_provider_gateway_state UNIQUE (provider, model)
);

CREATE TABLE IF NOT EXISTS provider_gateway_reservations (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    provider VARCHAR(40) NOT NULL,
    model VARCHAR(160) NOT NULL,
    owner VARCHAR(128) NOT NULL,
    business_id UUID,
    estimated_input_tokens INTEGER NOT NULL DEFAULT 0,
    actual_input_tokens INTEGER NOT NULL DEFAULT 0,
    lease_expires_at TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_provider_gateway_reservation_owner
    ON provider_gateway_reservations (provider, model, owner);
CREATE INDEX IF NOT EXISTS idx_provider_gateway_reservation_expiry
    ON provider_gateway_reservations (lease_expires_at);

ALTER TABLE outbound_messages DROP CONSTRAINT IF EXISTS outbound_messages_status;
ALTER TABLE outbound_messages
    ADD CONSTRAINT outbound_messages_status
    CHECK (status IN ('pending', 'sending', 'unknown', 'retry_wait', 'sent', 'delivered', 'read', 'failed'));

-- +goose Down
ALTER TABLE outbound_messages DROP CONSTRAINT IF EXISTS outbound_messages_status;
ALTER TABLE outbound_messages
    ADD CONSTRAINT outbound_messages_status
    CHECK (status IN ('pending', 'sending', 'retry_wait', 'sent', 'delivered', 'read', 'failed'));

DROP TABLE IF EXISTS provider_gateway_reservations;
DROP TABLE IF EXISTS provider_gateway_state;
DROP TABLE IF EXISTS inbound_work_items;

DROP INDEX IF EXISTS idx_conversation_turns_scheduling;
ALTER TABLE conversation_turns
    DROP COLUMN IF EXISTS actual_output_tokens,
    DROP COLUMN IF EXISTS actual_input_tokens,
    DROP COLUMN IF EXISTS estimated_input_tokens,
    DROP COLUMN IF EXISTS effective_priority,
    DROP COLUMN IF EXISTS work_class,
    DROP COLUMN IF EXISTS priority_weight,
    DROP COLUMN IF EXISTS priority_tier;
