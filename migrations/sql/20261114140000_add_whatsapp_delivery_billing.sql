-- +goose Up

ALTER TABLE channel_message_deliveries
    ADD COLUMN IF NOT EXISTS message_category VARCHAR(24) NOT NULL DEFAULT 'service';

CREATE TABLE IF NOT EXISTS whatsapp_billing_settings (
    id                UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id       UUID NOT NULL REFERENCES businesses (id) ON DELETE CASCADE,
    connection_id     UUID NOT NULL UNIQUE REFERENCES channel_connections (id) ON DELETE CASCADE,
    billing_mode      VARCHAR(24) NOT NULL DEFAULT 'merchant_direct'
        CHECK (billing_mode IN ('merchant_direct', 'managed')),
    service_allowance BIGINT NOT NULL DEFAULT 1000 CHECK (service_allowance >= 0),
    country_code      VARCHAR(2) NOT NULL DEFAULT 'NG',
    created_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_whatsapp_billing_settings_business
    ON whatsapp_billing_settings (business_id);

-- +goose Down

DROP TABLE IF EXISTS whatsapp_billing_settings;
ALTER TABLE channel_message_deliveries DROP COLUMN IF EXISTS message_category;