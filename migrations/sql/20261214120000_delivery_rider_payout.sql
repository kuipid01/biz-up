-- +goose Up

-- The payout is what the store owes the rider for one delivery. It is computed
-- when the rider is assigned, from the rider's rule and the quoted distance,
-- and then kept: a later rule change must not move an agreed amount.
ALTER TABLE order_deliveries
    ADD COLUMN IF NOT EXISTS rider_payout_minor BIGINT      NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS rider_payout_rule  VARCHAR(16) NOT NULL DEFAULT '';

-- +goose Down

ALTER TABLE order_deliveries
    DROP COLUMN IF EXISTS rider_payout_minor,
    DROP COLUMN IF EXISTS rider_payout_rule;
