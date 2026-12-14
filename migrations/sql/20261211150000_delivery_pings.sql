-- +goose Up

-- Every message or call a store makes to a rider is one row. The row keeps the
-- provider id so WhatsApp delivery statuses can be matched back to the ping.
CREATE TABLE IF NOT EXISTS delivery_ping (
    id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id         UUID         NOT NULL REFERENCES businesses (id) ON UPDATE CASCADE ON DELETE CASCADE,
    delivery_id         UUID         NOT NULL REFERENCES order_deliveries (id) ON UPDATE CASCADE ON DELETE CASCADE,
    rider_id            UUID         REFERENCES automation_riders (id) ON UPDATE CASCADE ON DELETE SET NULL,
    channel             VARCHAR(12)  NOT NULL,
    reason              VARCHAR(24)  NOT NULL,
    message             TEXT         NOT NULL DEFAULT '',
    template            VARCHAR(64)  NOT NULL DEFAULT '',
    status              VARCHAR(16)  NOT NULL DEFAULT 'queued',
    provider            VARCHAR(24)  NOT NULL DEFAULT '',
    provider_message_id VARCHAR(160) NOT NULL DEFAULT '',
    provider_call_id    VARCHAR(160) NOT NULL DEFAULT '',
    error               TEXT         NOT NULL DEFAULT '',
    reply               VARCHAR(32)  NOT NULL DEFAULT '',
    replied_at          TIMESTAMPTZ,
    sent_at             TIMESTAMPTZ,
    delivered_at        TIMESTAMPTZ,
    read_at             TIMESTAMPTZ,
    failed_at           TIMESTAMPTZ,
    idempotency_key     VARCHAR(120) NOT NULL DEFAULT '',
    created_by          UUID         REFERENCES users (id) ON UPDATE CASCADE ON DELETE SET NULL,
    created_at          TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at          TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    CONSTRAINT chk_delivery_ping_channel CHECK (channel IN ('whatsapp', 'call')),
    CONSTRAINT chk_delivery_ping_reason CHECK (reason IN ('new_order', 'pickup_reminder', 'where_are_you', 'custom')),
    CONSTRAINT chk_delivery_ping_status CHECK (status IN ('queued', 'sent', 'delivered', 'read', 'failed'))
);

-- One ping per idempotency key, so a double tap cannot send two messages.
CREATE UNIQUE INDEX IF NOT EXISTS uq_delivery_ping_idempotency
    ON delivery_ping (business_id, idempotency_key)
    WHERE idempotency_key <> '';

CREATE INDEX IF NOT EXISTS idx_delivery_ping_delivery
    ON delivery_ping (business_id, delivery_id, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_delivery_ping_provider_message
    ON delivery_ping (provider_message_id)
    WHERE provider_message_id <> '';

-- +goose Down

DROP INDEX IF EXISTS idx_delivery_ping_provider_message;
DROP INDEX IF EXISTS idx_delivery_ping_delivery;
DROP INDEX IF EXISTS uq_delivery_ping_idempotency;
DROP TABLE IF EXISTS delivery_ping;
