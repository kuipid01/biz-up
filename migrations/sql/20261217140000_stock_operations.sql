-- +goose Up

-- Stock movement ledger and merchant stock alert settings.
CREATE TABLE IF NOT EXISTS stock_movements (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id uuid NOT NULL,
    product_id uuid NOT NULL,
    variant_id uuid NOT NULL,
    order_id uuid,
    delta integer NOT NULL,
    quantity_after integer NOT NULL,
    reason varchar(40) NOT NULL DEFAULT 'manual_edit',
    actor_user_id uuid,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS stock_movements_business_created_idx
    ON stock_movements (business_id, created_at DESC);

CREATE INDEX IF NOT EXISTS stock_movements_variant_created_idx
    ON stock_movements (business_id, variant_id, created_at DESC);

ALTER TABLE business_email_settings
    ADD COLUMN IF NOT EXISTS low_stock_alert_email varchar(255) NOT NULL DEFAULT '';

ALTER TABLE businesses
    ADD COLUMN IF NOT EXISTS default_low_stock_threshold integer NOT NULL DEFAULT 0;

-- +goose Down

ALTER TABLE businesses
    DROP COLUMN IF EXISTS default_low_stock_threshold;

ALTER TABLE business_email_settings
    DROP COLUMN IF EXISTS low_stock_alert_email;

DROP TABLE IF EXISTS stock_movements;
