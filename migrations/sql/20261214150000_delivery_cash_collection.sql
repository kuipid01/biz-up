-- +goose Up

-- The order keeps the payment method the customer chose, so the delivery can
-- tell a cash-on-delivery job from a transfer that is still pending.
ALTER TABLE orders
    ADD COLUMN IF NOT EXISTS payment_method VARCHAR(32) NOT NULL DEFAULT '';

-- Cash handed to the rider for a cash-on-delivery job. The row records who
-- marked it received, so the store can trace a missing payment.
ALTER TABLE order_deliveries
    ADD COLUMN IF NOT EXISTS cash_collected_at    TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS cash_collected_minor BIGINT      NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS cash_collected_by    VARCHAR(16) NOT NULL DEFAULT '';

-- +goose Down

ALTER TABLE order_deliveries
    DROP COLUMN IF EXISTS cash_collected_at,
    DROP COLUMN IF EXISTS cash_collected_minor,
    DROP COLUMN IF EXISTS cash_collected_by;

ALTER TABLE orders
    DROP COLUMN IF EXISTS payment_method;
