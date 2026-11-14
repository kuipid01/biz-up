-- +goose Up

-- One row per execution node notification. The unique key makes a retry
-- return the existing provider message id instead of sending twice.
CREATE TABLE IF NOT EXISTS automation_notification_deliveries (
    id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id         UUID         NOT NULL,
    execution_id        UUID         NOT NULL REFERENCES automation_executions (id) ON DELETE CASCADE,
    node_id             VARCHAR(120) NOT NULL,
    channel             VARCHAR(20)  NOT NULL,
    recipient           VARCHAR(255) NOT NULL DEFAULT '',
    idempotency_key     VARCHAR(180) NOT NULL UNIQUE,
    status              VARCHAR(20)  NOT NULL DEFAULT 'pending',
    provider_message_id VARCHAR(255) NOT NULL DEFAULT '',
    error               TEXT         NOT NULL DEFAULT '',
    created_at          TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at          TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_automation_notification_deliveries_business
    ON automation_notification_deliveries (business_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_automation_notification_deliveries_execution
    ON automation_notification_deliveries (execution_id);

-- +goose Down

DROP TABLE IF EXISTS automation_notification_deliveries;
