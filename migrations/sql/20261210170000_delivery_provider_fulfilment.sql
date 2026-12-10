-- +goose Up
ALTER TABLE delivery_quote ADD COLUMN IF NOT EXISTS provider VARCHAR(40) NOT NULL DEFAULT '';
ALTER TABLE delivery_quote ADD COLUMN IF NOT EXISTS context_key VARCHAR(64) NOT NULL DEFAULT '';
ALTER TABLE order_deliveries ADD COLUMN IF NOT EXISTS provider VARCHAR(40) NOT NULL DEFAULT '';
ALTER TABLE order_deliveries ADD COLUMN IF NOT EXISTS provider_booking_ref VARCHAR(160) NOT NULL DEFAULT '';
ALTER TABLE order_deliveries ADD COLUMN IF NOT EXISTS provider_status VARCHAR(40) NOT NULL DEFAULT '';

CREATE TABLE IF NOT EXISTS delivery_provider_event (
    id             UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id    UUID         NOT NULL REFERENCES businesses (id) ON UPDATE CASCADE ON DELETE CASCADE,
    link_id        UUID         NOT NULL REFERENCES delivery_provider_link (id) ON UPDATE CASCADE ON DELETE CASCADE,
    provider       VARCHAR(40)  NOT NULL,
    event_type     VARCHAR(40)  NOT NULL,
    provider_ref   VARCHAR(160) NOT NULL,
    payload        JSONB        NOT NULL DEFAULT '{}',
    created_at     TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    CONSTRAINT uq_delivery_provider_event UNIQUE (link_id, provider_ref, event_type)
);

CREATE INDEX IF NOT EXISTS idx_delivery_provider_event_business ON delivery_provider_event (business_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_order_deliveries_provider_ref ON order_deliveries (provider_booking_ref);

-- +goose Down
DROP INDEX IF EXISTS idx_order_deliveries_provider_ref;
DROP INDEX IF EXISTS idx_delivery_provider_event_business;
DROP TABLE IF EXISTS delivery_provider_event;
ALTER TABLE order_deliveries DROP COLUMN IF EXISTS provider_status;
ALTER TABLE order_deliveries DROP COLUMN IF EXISTS provider_booking_ref;
ALTER TABLE order_deliveries DROP COLUMN IF EXISTS provider;
ALTER TABLE delivery_quote DROP COLUMN IF EXISTS context_key;
ALTER TABLE delivery_quote DROP COLUMN IF EXISTS provider;
